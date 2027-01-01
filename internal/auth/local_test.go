package auth

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
)

func TestLocal(t *testing.T) {
	was := gateways
	gateways = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("192.168.1.254")} }
	defer func() { gateways = was }()
	on := Access{NoPassword: true, Proxies: []string{"172.18.0.5/32"}, Hosts: []string{"curator.example.com"}}
	for _, c := range []struct {
		name, client, host string
		proxied, hint      bool
		why                string // part of the reason; empty: no password
	}{
		{"LAN", "192.168.1.20", "192.168.1.5:5500", false, false, ""},
		{"LAN by name", "10.0.0.7", "nas:5500", false, false, ""},
		{"LAN by local name", "172.20.3.4", "curator.home.arpa", false, false, ""},
		{"LAN IPv6", "fd00::20", "[fd00::5]:5500", false, false, ""},
		{"mapped", "::ffff:192.168.1.20", "nas", false, false, ""},
		{"LAN through the proxy", "192.168.1.20", "curator.example.com", true, false, ""},
		{"listed name, other case", "192.168.1.20", "Curator.Example.com.:443", true, false, ""},
		{"internet", "203.0.113.9", "curator.example.com", false, false, "internet"},
		{"internet through the proxy", "203.0.113.9", "curator.example.com", true, false, "internet"},
		{"internet IPv6", "2001:db8::5", "nas", false, false, "internet"},
		{"provider's shared range", "100.64.3.2", "nas", false, false, "internet"},
		{"Tailscale", "100.101.102.103", "nas", false, false, "internet"},
		{"Tailscale IPv6", "fd7a:115c:a1e0::ab12:4843", "[fd7a:115c:a1e0::1:2]:5500", false, false, "Tailscale"},
		{"Tailscale IPv6 through the proxy", "fd7a:115c:a1e0:ab12::7", "curator.example.com", true, false, "Tailscale"},
		{"unknown proxy", "192.168.1.20", "nas", false, true, "isn't in the list"},
		{"same machine", "127.0.0.1", "localhost:5500", false, false, "own machine"},
		{"Docker gateway", "172.18.0.1", "nas", false, false, "router"},
		{"Docker gateway seen by the proxy", "172.18.0.1", "curator.example.com", true, false, "router"},
		{"Docker gateway IPv6", "fd00:dead::1", "nas", false, false, "router"},
		{"own gateway", "192.168.1.254", "nas", false, false, "router"},
		{"name not listed", "192.168.1.20", "evil.example.net", false, false, "evil.example.net"},
		{"name not listed, through the proxy", "192.168.1.20", "evil.example.net", true, false, "evil.example.net"},
		{"public address", "192.168.1.20", "203.0.113.1:5500", false, false, "203.0.113.1"},
		{"listed name without the proxy", "192.168.1.20", "curator.example.com", false, false, "didn't come through"},
		{"no name", "192.168.1.20", "", false, false, "name"},
	} {
		v := Visit{Client: netip.MustParseAddr(c.client), Host: c.host, Proxied: c.proxied, Hint: c.hint}
		if got := on.PasswordNeeded(v); (got == "") != (c.why == "") || !strings.Contains(got, c.why) {
			t.Errorf("%s: %q, want %q", c.name, got, c.why)
		}
	}
	if (Access{}).PasswordNeeded(Visit{Client: netip.MustParseAddr("192.168.1.20"), Host: "nas"}) == "" {
		t.Error("no password without the setting")
	}
	lan := Visit{Client: netip.MustParseAddr("192.168.1.20"), Host: "nas"}
	if why := (Access{NoPassword: true}).PasswordNeeded(lan); !strings.Contains(why, "reverse proxy") {
		t.Errorf("neither a proxy nor word that there is none: %q", why)
	}
	if why := (Access{NoPassword: true, NoProxy: true}).PasswordNeeded(lan); why != "" {
		t.Errorf("the user said there is no proxy: %q", why)
	}
	if on.PasswordNeeded(Visit{Host: "nas"}) == "" {
		t.Error("no password for no address")
	}
}

func TestAccessSettings(t *testing.T) {
	s := New(dbtest.Migrated(t))
	ctx := t.Context()
	if a, err := s.Access(ctx); err != nil || a.NoPassword || len(a.Proxies) != 0 || len(a.Hosts) != 0 {
		t.Fatal(a, err)
	}
	in := Access{NoPassword: true, Proxies: []string{" 172.18.0.5", "10.1.0.0/24", "::ffff:10.2.0.1"}, Hosts: []string{" Curator.Example.COM. "}}
	if err := s.SetAccess(ctx, &in); err != nil {
		t.Fatal(err)
	}
	a, err := s.Access(ctx)
	if err != nil || !a.NoPassword || !slices.Equal(a.Proxies, []string{"172.18.0.5/32", "10.1.0.0/24", "10.2.0.1/32"}) || !slices.Equal(a.Hosts, []string{"curator.example.com"}) {
		t.Fatal(a, err)
	}
	if !a.Trusts(netip.MustParseAddr("::ffff:172.18.0.5")) || a.Trusts(netip.MustParseAddr("172.18.0.6")) {
		t.Error("trust")
	}
	for _, bad := range []Access{{Proxies: []string{"0.0.0.0/0"}}, {Proxies: []string{"nginx"}}, {Proxies: []string{"10.1.0.7/24"}}, {Proxies: []string{""}}, {Proxies: []string{"fe80::1%eth0"}},
		{Hosts: []string{"https://curator.example.com"}}, {Hosts: []string{"curator.example.com:443"}}, {Hosts: []string{""}}, {Hosts: []string{"*.example.com"}},
		{Proxies: slices.Repeat([]string{"10.0.0.1"}, 65)}} {
		if err := s.SetAccess(ctx, &bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if b, _ := s.Access(ctx); !b.NoPassword {
		t.Error("a refused change was kept")
	}
}

func TestDefaultGateways(t *testing.T) {
	const table = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\neth0\t00000000\t010012AC\t0003\t0\t0\t0\t00000000\neth0\t000012AC\t00000000\t0001\t0\t0\t0\t0000FFFF\nbad\n"
	if got := defaultGateways(table); !slices.Equal(got, []netip.Addr{netip.MustParseAddr("172.18.0.1")}) {
		t.Error(got)
	}
}
