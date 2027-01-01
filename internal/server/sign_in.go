package server

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"

	"github.com/KRDucky/curator/internal/auth"
)

type visitKey struct{}

// visit is a request's origin, with the settings that it was judged by.
type visit struct {
	auth.Visit
	peer   netip.Addr // the socket's other end
	access auth.Access
}

func visitOf(r *http.Request) visit {
	if v, ok := r.Context().Value(visitKey{}).(*visit); ok {
		return *v
	}
	return visit{}
}

// accessSettings returns the settings in force: the environment's list of proxies
// replaces the saved one.
func (a *Application) accessSettings(ctx context.Context) (auth.Access, error) {
	s, err := a.auth.Access(ctx)
	if err != nil {
		s = auth.Access{} // everybody signs in
	}
	if len(a.TrustedProxies) > 0 {
		s.Proxies = nil
		for _, p := range a.TrustedProxies {
			s.Proxies = append(s.Proxies, p.String())
		}
	}
	return s, err
}

// user returns who is signed in, or the administrator for a visitor that
// needs no password; local tells which. auth.ErrDenied means neither.
func (a *Application) user(r *http.Request) (name string, local bool, err error) {
	name, err = a.auth.User(r.Context(), token(r))
	if !errors.Is(err, auth.ErrDenied) {
		return name, false, err
	}
	if v := visitOf(r); v.access.PasswordNeeded(v.Visit) != "" {
		return "", false, err
	}
	name, e := a.auth.Admin(r.Context())
	if e != nil || name == "" {
		return "", false, errors.Join(err, e)
	}
	return name, true, nil
}

// signIn shows and changes who needs a password. Changing it always does.
func (a *Application) signIn(w http.ResponseWriter, r *http.Request) error {
	ctx, v := r.Context(), visitOf(r)
	if r.Method == "POST" {
		var in struct {
			auth.Access
			Password string `json:"password"`
		}
		if !input(w, r, &in) {
			return nil
		}
		name, _, err := a.user(r)
		if err != nil {
			return err
		}
		switch err := a.auth.Confirm(ctx, v.Client, name, in.Password); {
		case errors.Is(err, auth.ErrLimited):
			problem(w, 429, "Wait a minute before trying again.")
			return nil
		case errors.Is(err, auth.ErrDenied):
			problem(w, 401, "Enter your password to change this.")
			return nil
		case err != nil:
			return err
		}
		if len(a.TrustedProxies) > 0 {
			if !slices.Equal(in.Proxies, v.access.Proxies) {
				problem(w, 422, "CURATOR_TRUSTED_PROXIES sets the proxies. Remove it from the compose file to change them here.")
				return nil
			}
			saved, err := a.auth.Access(ctx)
			if err != nil {
				return err
			}
			in.Proxies, in.NoProxy = saved.Proxies, false
		} else {
			// Saving either of these would shut the user out at once.
			check := in.Access
			if err := check.Tidy(); err == nil {
				if v.Proxied && !check.Trusts(v.peer) {
					problem(w, 422, "You are using Curator through "+v.peer.String()+". Keep that proxy in the list, or open Curator at its direct address first.")
					return nil
				}
				if check.Trusts(v.Client) {
					problem(w, 422, v.Client.Unmap().String()+" is the address you are using now, not a proxy. List only the reverse proxy.")
					return nil
				}
				if check.NoPassword && len(check.Proxies) == 0 && !check.NoProxy {
					problem(w, 422, "List your reverse proxy, or confirm that no reverse proxy leads to Curator. Through one that isn't listed, visitors from the internet may get in without a password.")
					return nil
				}
			}
		}
		if err := a.auth.SetAccess(ctx, &in.Access); err != nil {
			var bad *auth.ErrAccess
			if errors.As(err, &bad) {
				problem(w, 422, bad.Reason+".")
				return nil
			}
			return err
		}
	}
	s, err := a.accessSettings(ctx)
	if err != nil {
		return err
	}
	from := "settings"
	if len(a.TrustedProxies) > 0 {
		from = "environment"
	}
	// What the setting does for this visitor, also while it's off.
	on := s
	if !s.NoPassword {
		on.NoPassword, on.NoProxy = true, true // it can't be on without one of them
	}
	why := on.PasswordNeeded(v.Visit)
	writeJSON(w, 200, map[string]any{
		"noPassword": s.NoPassword, "proxies": some(s.Proxies), "proxiesFrom": from, "hosts": some(s.Hosts), "noProxy": s.NoProxy,
		"you": map[string]any{"address": v.Client.Unmap().String(), "proxied": v.Proxied, "local": why == "", "reason": why},
	})
	return nil
}

func some(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
