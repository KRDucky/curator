// Package connections delivers targeted library changes and notifications.
// No fallback ever scans a whole library.
package connections

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/google/uuid"
)

type Destination struct {
	Name, Kind, Library, URL, Credential, Username, Local, Remote, Section string
	Enabled                                                                bool
}
type Event struct {
	Connection, Title           uuid.UUID
	Change, Name, Path, OldPath string
	Payload                     json.RawMessage
}

func (d Destination) media() bool {
	switch d.Kind {
	case "plex", "jellyfin", "emby", "kodi":
		return true
	}
	return false
}
func (d Destination) validate() error {
	if strings.TrimSpace(d.Name) == "" || len(d.Name) > 100 {
		return errors.New("enter a connection name")
	}
	switch d.Library {
	case "tv", "anime", "movies", "anime_movies":
	default:
		return errors.New("choose a library")
	}
	u, err := url.Parse(d.URL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return errors.New("use an HTTP or HTTPS URL without credentials, query or fragment")
	}
	if d.media() {
		if !path.IsAbs(d.Local) || d.Local == "/" || path.Clean(d.Local) != d.Local || !path.IsAbs(d.Remote) || path.Clean(d.Remote) != d.Remote {
			return errors.New("enter absolute local and server folders without trailing slashes")
		}
		if d.Credential == "" {
			return errors.New("enter the server token or password")
		}
		if d.Kind == "plex" {
			if n, err := strconv.Atoi(d.Section); err != nil || n < 1 || strconv.Itoa(n) != d.Section {
				return errors.New("enter the numeric Plex section ID")
			}
		}
		if d.Kind == "kodi" && d.Username == "" {
			return errors.New("enter the Kodi username")
		}
	} else {
		switch d.Kind {
		case "discord":
			if u.Scheme != "https" || u.Host != "discord.com" || !strings.HasPrefix(u.Path, "/api/webhooks/") {
				return errors.New("enter a Discord HTTPS webhook URL")
			}
		case "ntfy":
			if strings.Trim(u.Path, "/") == "" {
				return errors.New("include the ntfy topic in the URL")
			}
		case "webhook":
		default:
			return errors.New("choose a supported connection")
		}
	}
	return nil
}
func (d Destination) mapped(folder string) (string, bool) {
	if !strings.HasPrefix(folder, d.Local+"/") || path.Clean(folder) != folder {
		return "", false
	}
	return path.Join(d.Remote, strings.TrimPrefix(folder, d.Local+"/")), true
}

var client = &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (d Destination) send(ctx context.Context, e Event, test bool) error {
	if err := d.validate(); err != nil {
		return err
	}
	endpoint := strings.TrimRight(d.URL, "/")
	method := "POST"
	var body any
	var folder string
	if !test && d.media() {
		var ok bool
		folder, ok = d.mapped(e.Path)
		if !ok {
			return errors.New("title folder outside the configured mapping")
		}
	}
	text := "Curator · " + e.Change + " · " + e.Name
	if test {
		text = "Curator connection test"
	}
	switch d.Kind {
	case "jellyfin", "emby":
		if test {
			method = "GET"
			endpoint += "/System/Info"
		} else {
			endpoint += "/Library/Media/Updated"
			body = map[string]any{"Updates": []map[string]string{{"Path": folder, "UpdateType": "Modified"}}}
		}
	case "plex":
		method = "GET"
		if test {
			endpoint += "/library/sections"
		} else {
			endpoint += "/library/sections/" + d.Section + "/refresh?path=" + url.QueryEscape(folder)
		}
	case "kodi":
		call := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "JSONRPC.Ping"}
		if !test {
			call["method"] = "VideoLibrary.Scan"
			call["params"] = map[string]any{"directory": folder + "/", "showdialogs": false}
		}
		body = call
		endpoint += "/jsonrpc"
	case "discord":
		body = map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}}
	case "ntfy":
		body = text
	case "webhook":
		// A nil RawMessage round-trips through the job queue as JSON null.
		if !test && len(e.Payload) > 0 && !bytes.Equal(bytes.TrimSpace(e.Payload), []byte("null")) {
			body = e.Payload
			break
		}
		eventType := "Download"
		if e.Change == "Renamed" {
			eventType = "Rename"
		}
		if test {
			eventType = "Test"
		}
		field := "series"
		if metadata.Library(d.Library).Kind() == metadata.Movie {
			field = "movie"
		}
		payload := map[string]any{"eventType": eventType, "instanceName": "Curator", "change": e.Change, field: map[string]string{"title": e.Name, "path": e.Path}}
		if e.OldPath != "" {
			payload["previousPath"] = e.OldPath
		}
		body = payload
	}
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	if d.Kind == "ntfy" {
		data = []byte(text)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return errors.New("check the connection URL")
	}
	req.Header.Set("Accept", "application/json")
	if d.Kind == "ntfy" {
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	} else if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch d.Kind {
	case "jellyfin", "emby":
		req.Header.Set("X-Emby-Token", d.Credential)
	case "plex":
		req.Header.Set("X-Plex-Token", d.Credential)
	case "kodi":
		req.SetBasicAuth(d.Username, d.Credential)
	case "ntfy", "webhook":
		if d.Credential != "" {
			req.Header.Set("Authorization", "Bearer "+d.Credential)
		}
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("cannot reach the server. Check the address, TLS and network")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("server returned HTTP %d. Check address and credentials", res.StatusCode)
	}
	if d.Kind == "kodi" || test && d.media() {
		var reply struct {
			Result         string
			Error          any
			ServerName     string
			ID             json.RawMessage
			MediaContainer *struct{ Directory []struct{ Key string } }
		}
		if json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&reply) != nil {
			return errors.New("unexpected server response. Check the base URL")
		}
		switch d.Kind {
		case "kodi":
			if string(reply.ID) != "1" || reply.Error != nil || reply.Result == "" {
				return errors.New("request refused by Kodi")
			}
		case "plex":
			if reply.MediaContainer != nil {
				for _, lib := range reply.MediaContainer.Directory {
					if lib.Key == d.Section {
						return nil
					}
				}
			}
			return errors.New("section unavailable to this Plex token")
		default:
			var id string
			if (json.Unmarshal(reply.ID, &id) != nil || id == "") && reply.ServerName == "" {
				return errors.New("missing server identity")
			}
		}
	}
	return nil
}
