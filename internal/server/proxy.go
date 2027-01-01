package server

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// browserRequest derives the browser origin and sign-in address from the
// connection. Only a configured peer may supply a different origin. Require
// the complete tuple so a proxy IP never accidentally grants LAN setup.
//
// The visit goes along in the context, to judge whether a password is needed.
func (a *Application) browserRequest(r *http.Request) (*http.Request, bool) {
	access, err := a.accessSettings(r.Context())
	if err != nil {
		slog.Error("the sign-in settings can't be read, so everybody signs in", "error", err)
	}
	v := visit{access: access}
	req := r.WithContext(context.WithValue(r.Context(), visitKey{}, &v))
	u := *r.URL
	req.URL = &u
	u.Scheme = "http"
	if r.TLS != nil {
		u.Scheme = "https"
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return req, true
	}
	v.peer = peer.Addr().Unmap()
	if !access.Trusts(v.peer) {
		v.Client, v.Host, v.Hint = v.peer, r.Host, proxyHeaders(r)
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
		if !access.Trusts(ip) {
			v.Client, v.Host, v.Proxied = ip.Unmap(), host, true
			req.RemoteAddr = netip.AddrPortFrom(ip.Unmap(), 0).String()
			req.Host = host
			u.Scheme = scheme
			return req, true
		}
	}
	return nil, false
}

// proxyHeaders reports whether something on the way says that it's a proxy.
// Browsers don't use HTTP/1.0, but nginx before 1.29.7 does unless told
// otherwise.
func proxyHeaders(r *http.Request) bool {
	if !r.ProtoAtLeast(1, 1) {
		return true
	}
	for _, h := range []string{"Forwarded", "Via", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Server", "X-Real-Ip", "X-Client-Ip", "True-Client-Ip", "Cf-Connecting-Ip", "Cf-Ray", "Tailscale-User-Login"} {
		if len(r.Header.Values(h)) > 0 {
			return true
		}
	}
	return false
}
