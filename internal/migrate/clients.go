package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// ClientDraft is deliberately separate from the source response. Passwords,
// tokens, imported categories and source-specific operations stay out of it.
type ClientDraft struct {
	Kind, Name, URL, Username, Library, Category string
	Enabled                                      bool
}

func (s Source) ClientDrafts(ctx context.Context, key string) ([]ClientDraft, error) {
	if s.App != "sonarr" && s.App != "radarr" {
		return nil, errors.New("choose Sonarr or Radarr")
	}
	var clients []struct {
		Implementation, Name string
		Enable               bool
		Fields               []struct {
			Name  string
			Value json.RawMessage
		}
	}
	if err := s.fetch(ctx, key, "api/v3/downloadclient", nil, &clients); err != nil {
		return nil, err
	}
	var drafts []ClientDraft
	for _, c := range clients {
		kind := strings.ToLower(c.Implementation)
		if kind != "sabnzbd" && kind != "nzbget" && kind != "qbittorrent" {
			continue
		}
		fields := map[string]json.RawMessage{}
		for _, f := range c.Fields {
			fields[f.Name] = f.Value
		}
		str := func(name string) string {
			var v string
			_ = json.Unmarshal(fields[name], &v)
			return strings.TrimSpace(v)
		}
		host := str("host")
		var port int
		if json.Unmarshal(fields["port"], &port) != nil {
			port, _ = strconv.Atoi(str("port"))
		}
		if host == "" || strings.ContainsAny(host, "/@?#%\\ \r\n\t") || port < 1 || port > 65535 {
			continue
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
			host = ip.String()
		} else if strings.ContainsAny(host, ":[]") {
			continue
		}
		var ssl bool
		if raw, ok := fields["useSsl"]; ok && json.Unmarshal(raw, &ssl) != nil {
			continue
		}
		scheme := "http"
		if ssl {
			scheme = "https"
		}
		base := strings.Trim(str("urlBase"), "/")
		if strings.ContainsAny(base, "?#\\") || strings.Contains(base, "..") {
			continue
		}
		if base != "" {
			base = "/" + base
		}
		u := url.URL{Scheme: scheme, Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: base}
		d := ClientDraft{Kind: kind, Name: c.Name, Enabled: c.Enable, URL: u.String(), Library: "tv", Category: str("tvCategory")}
		if kind != "sabnzbd" {
			d.Username = str("username")
		}
		if s.App == "radarr" {
			d.Library = "movies"
			d.Category = str("movieCategory")
		}
		drafts = append(drafts, d)
	}
	return drafts, nil
}
