package indexer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RegisterProwlarr uses the administrator's Prowlarr key only for this call.
// Only update our named applications at the exact callback addresses. In
// particular, never repurpose an existing Sonarr or Radarr installation.
func (s *Store) RegisterProwlarr(ctx context.Context, token, apiKey, callback string) error {
	base, err := s.AuthorizeProwlarr(ctx, token)
	if err != nil {
		return err
	}
	u, err := parseURL(callback)
	if err != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || strings.Trim(u.Path, "/") != "" || u.RawPath != "" {
		return refuse("enter the Curator server address without a path")
	}
	if strings.TrimSpace(apiKey) == "" {
		return refuse("enter the Prowlarr API key")
	}
	client := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	type app struct {
		ID             int         `json:"id,omitempty"`
		Name           string      `json:"name"`
		Implementation string      `json:"implementation"`
		ConfigContract string      `json:"configContract"`
		SyncLevel      string      `json:"syncLevel"`
		Fields         []PushField `json:"fields"`
		Tags           []int       `json:"tags"`
	}
	call := func(method, path string, payload *app, out *[]app) bool {
		var data []byte
		if payload != nil {
			data, err = json.Marshal(payload)
			if err != nil {
				return false
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, base+"/api/v1/applications"+path, bytes.NewReader(data))
		if err != nil {
			return false
		}
		req.Header.Set("X-Api-Key", apiKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return false
		}
		return out == nil || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out) == nil
	}
	var schema, existing []app
	if !call("GET", "/schema", nil, &schema) || !call("GET", "", nil, &existing) {
		return refuse("could not read Prowlarr applications. Check the server address and Prowlarr API key")
	}
	var plans []app
	for _, kind := range []string{"Sonarr", "Radarr"} {
		target := u.Scheme + "://" + u.Host + "/" + strings.ToLower(kind)
		var entry app
		for _, v := range schema {
			if v.Implementation == kind {
				entry = v
				break
			}
		}
		entry.Name = "Curator " + kind
		entry.SyncLevel = "fullSync"
		for _, v := range existing {
			addr, _ := PushResource{Fields: v.Fields}.value("baseUrl").(string)
			if v.Name != entry.Name && strings.TrimRight(addr, "/") != target {
				continue
			}
			if v.Name != entry.Name || addr != target || v.Implementation != kind || v.ID <= 0 || entry.ID != 0 {
				return refuse("an application already uses the Curator name or address. Check Prowlarr before registering")
			}
			entry = v
		}
		seen := map[string]bool{}
		for i, f := range entry.Fields {
			switch f.Name {
			case "apiKey":
				entry.Fields[i].Value = token
			case "baseUrl":
				entry.Fields[i].Value = target
			case "prowlarrUrl":
				entry.Fields[i].Value = base
			default:
				continue
			}
			seen[f.Name] = true
		}
		if len(seen) != 3 {
			return refuse("Prowlarr did not return the expected application settings")
		}
		if !call("POST", "/test", &entry, nil) {
			return refuse("Prowlarr could not test the %s connection. Check that it can reach Curator", kind)
		}
		plans = append(plans, entry)
	}
	for i, v := range plans {
		method, path := "POST", ""
		if v.ID > 0 {
			method, path = "PUT", "/"+strconv.Itoa(v.ID)
		}
		if !call(method, path, &v, nil) {
			return refuse("could not save %s in Prowlarr. %d of 2 applications saved. Check Apps and retry", v.Name, i)
		}
	}
	return nil
}
