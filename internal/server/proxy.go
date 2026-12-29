package server

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

func (a *Application) trusted(ip netip.Addr) bool {
	for _, p := range a.TrustedProxies {
		if p.Contains(ip.Unmap()) {
			return true
		}
	}
	return false
}

// browserRequest derives the browser origin and sign-in address from the
// connection. Only a configured peer may supply a different origin. Require
// the complete tuple so a proxy IP never accidentally grants LAN setup.
func (a *Application) browserRequest(r *http.Request) (*http.Request, bool) {
	req := r.WithContext(r.Context())
	u := *r.URL
	req.URL = &u
	u.Scheme = "http"
	if r.TLS != nil {
		u.Scheme = "https"
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !a.trusted(peer.Addr()) {
		return req, true
	}
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host"} {
		if len(r.Header.Values(h)) != 1 {
			return nil, false
		}
	}
	scheme, host := r.Header.Get("X-Forwarded-Proto"), r.Header.Get("X-Forwarded-Host")
	if scheme != "https" && scheme != "http" || host == "" || strings.ContainsAny(host, ",/?#@%") {
		return nil, false
	}
	parsed, err := url.Parse(scheme + "://" + host)
	if err != nil || parsed.Host != host || parsed.Hostname() == "" {
		return nil, false
	}
	// Walk from the socket toward the browser. Anything earlier than the
	// first untrusted hop can have been supplied by the client itself.
	chain := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(chain) - 1; i >= 0; i-- {
		ip, err := netip.ParseAddr(strings.TrimSpace(chain[i]))
		if err != nil || ip.Zone() != "" {
			return nil, false
		}
		if !a.trusted(ip) {
			req.RemoteAddr = netip.AddrPortFrom(ip.Unmap(), 0).String()
			req.Host = host
			u.Scheme = scheme
			return req, true
		}
	}
	return nil, false
}
