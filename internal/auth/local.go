package auth

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/config"
)

// Access says who may use Curator without a password, and which reverse
// proxies are believed about where a visitor comes from.
type Access struct {
	NoPassword bool     `json:"noPassword"` // for local addresses
	Proxies    []string `json:"proxies"`    // IPs or networks
	Hosts      []string `json:"hosts"`      // the names Curator is opened at through them
	// NoProxy is the user's word that no reverse proxy leads to Curator. One
	// that isn't listed can look like a local visitor, so without a list
	// nobody gets in without a password until the user says so.
	NoProxy bool `json:"noProxy"`
}

// Visit is where a request comes from.
type Visit struct {
	Client  netip.Addr // the browser's, as the proxy tells it
	Host    string     // the name in the address bar, maybe with a port
	Proxied bool       // by a trusted proxy
	Hint    bool       // it has a proxy's headers, but no trusted proxy sent it
}

// ErrAccess is settings that can't be saved.
type ErrAccess struct{ Reason string }

func (e *ErrAccess) Error() string { return e.Reason }

const accessKey = "access"

// Access returns the settings. Until some are saved, everybody signs in.
func (s *Store) Access(ctx context.Context) (Access, error) {
	var raw []byte
	err := s.db.NewRaw("SELECT value FROM settings WHERE key = ?", accessKey).Scan(ctx, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Access{}, nil
	}
	var a Access
	if err == nil {
		err = json.Unmarshal(raw, &a)
	}
	return a, err
}

// SetAccess tidies the settings up and saves them. An *ErrAccess says what is
// wrong with them.
func (s *Store) SetAccess(ctx context.Context, a *Access) error {
	if err := a.Tidy(); err != nil {
		return err
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?::jsonb, now())
 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, accessKey, string(raw))
	return err
}

// Tidy puts the settings in the form they are kept in. An *ErrAccess says why
// they have none.
func (a *Access) Tidy() error {
	if len(a.Proxies) > 64 || len(a.Hosts) > 64 {
		return &ErrAccess{"List at most 64 proxies and 64 names"}
	}
	proxies, hosts := []string{}, []string{}
	for _, raw := range a.Proxies {
		p, ok := config.ParseProxy(raw)
		if !ok {
			return &ErrAccess{"Enter each proxy as an IP address or a network such as 172.18.0.0/16"}
		}
		proxies = append(proxies, p.String())
	}
	for _, raw := range a.Hosts {
		h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
		if h == "" || len(h) > 253 || strings.Trim(h, "abcdefghijklmnopqrstuvwxyz0123456789.-") != "" || strings.ContainsAny(h, ":/*@ ") {
			return &ErrAccess{"Enter each name without https:// or a port, such as curator.example.com"}
		}
		hosts = append(hosts, h)
	}
	a.Proxies, a.Hosts = proxies, hosts
	a.NoProxy = a.NoProxy && len(proxies) == 0
	return nil
}

// Trusts reports whether an address is one of the proxies.
func (a Access) Trusts(ip netip.Addr) bool {
	for _, raw := range a.Proxies {
		if p, err := netip.ParsePrefix(raw); err == nil && p.Contains(ip.Unmap().WithZone("")) {
			return true
		}
	}
	return false
}

// tailscale is the IPv6 range of every tailnet. Its IPv4 range isn't private.
var tailscale = netip.MustParsePrefix("fd7a:115c:a1e0::/48")

// PasswordNeeded says why a visitor has to sign in, or "". Wherever a visitor
// from the internet can look like a local one, the answer is a reason.
func (a Access) PasswordNeeded(v Visit) string {
	ip := v.Client.Unmap().WithZone("")
	switch {
	case !a.NoPassword:
		return "Everybody signs in with a password"
	case v.Hint:
		return "This came through a reverse proxy that isn't in the list, so Curator can't tell from where"
	case len(a.Proxies) == 0 && !a.NoProxy:
		return "Curator hasn't been told whether a reverse proxy leads to it"
	case !ip.IsValid():
		return "Curator can't tell where this comes from"
	case ip.IsLoopback():
		return "This comes from Curator's own machine, where a proxy or tunnel may stand for anybody"
	case !ip.IsPrivate() && !ip.IsLinkLocalUnicast():
		return ip.String() + " is an internet address"
	case tailscale.Contains(ip):
		return ip.String() + " is a Tailscale address, which can come from anywhere"
	case gateway(ip):
		return ip.String() + " looks like a router or a Docker network's gateway, which may stand for anybody"
	}
	if h := hostname(v.Host); h == "" {
		return "The address that Curator was opened at has no name"
	} else if slices.Contains(a.Hosts, h) {
		// Only a listed proxy says who really asks for that name.
		if !v.Proxied && !localName(h) {
			return "Curator was opened as " + h + ", but this didn't come through a proxy in the list"
		}
	} else if !localName(h) {
		return "Curator was opened as " + h + ", which isn't in the list of its names"
	}
	return ""
}

// localName reports whether a name can only be one in the local network. A
// website can have its own name lead to a local address, and so use a
// visitor's browser to get in.
func localName(h string) bool {
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Unmap().IsPrivate() || ip.Unmap().IsLinkLocalUnicast()
	}
	if !strings.Contains(h, ".") {
		return true
	}
	for _, local := range []string{".local", ".lan", ".home", ".internal", ".home.arpa", ".localdomain"} {
		if strings.HasSuffix(h, local) {
			return true
		}
	}
	return false
}

func hostname(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
}

// gateway reports whether an address is one that hides others behind it:
// Curator's own gateway, or by custom the first address of a network.
func gateway(ip netip.Addr) bool {
	for _, g := range gateways() {
		if g == ip {
			return true
		}
	}
	if ip.Is4() {
		return ip.As4()[3] == 1
	}
	b := ip.As16()
	return binary.BigEndian.Uint64(b[8:]) == 1
}

var gateways = func() []netip.Addr {
	raw, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return nil
	}
	return defaultGateways(string(raw))
}

// defaultGateways reads Linux's /proc/net/route, where addresses are
// little-endian hexadecimal.
func defaultGateways(table string) []netip.Addr {
	var out []netip.Addr
	for line := range strings.Lines(table) {
		f := strings.Fields(line)
		if len(f) < 3 || f[1] != "00000000" {
			continue
		}
		if b, err := hex.DecodeString(f[2]); err == nil && len(b) == 4 && f[2] != "00000000" {
			out = append(out, netip.AddrFrom4([4]byte{b[3], b[2], b[1], b[0]}))
		}
	}
	return out
}

// Admin returns the administrator that a visitor without a password acts as,
// or "" before setup.
func (s *Store) Admin(ctx context.Context) (string, error) {
	var name string
	err := s.db.NewRaw("SELECT username FROM local_accounts WHERE role='admin' ORDER BY id LIMIT 1").Scan(ctx, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// Confirm checks an administrator's password again, with the limits of a
// sign-in, but starts no session.
func (s *Store) Confirm(ctx context.Context, ip netip.Addr, name, password string) error {
	token, err := s.Login(ctx, ip, name, password, false)
	if err != nil {
		return err
	}
	return s.Logout(ctx, token)
}
