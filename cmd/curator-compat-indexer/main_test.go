package main

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFixtureNewznabCapsAndEmptyFeed(t *testing.T) {
	h := handler(filepath.Join(t.TempDir(), "feed.json"), "http://127.0.0.1:18080")
	for _, query := range []string{"caps", "search", "tvsearch", "movie"} {
		t.Run(query, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api?t="+query, nil))
			if w.Code != 200 {
				t.Fatal(w.Code)
			}
			dec := xml.NewDecoder(w.Body)
			for {
				_, err := dec.Token()
				if err != nil {
					if err.Error() != "EOF" {
						t.Fatal(err)
					}
					break
				}
			}
			if strings.Contains(w.Body.String(), "<item>") {
				t.Fatal("unexpected result")
			}
		})
	}
}

func TestFixtureNewznabPreservesWrongTitleIdentityAndAttributes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	v := feed{App: "sonarr", GUID: "fixture-1", Release: "Wrong & Different.S01E01.1080p.WEB-DL",
		Size: 123456789, Published: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC),
		TVDB: "9900001", IMDb: "tt9900003", Languages: []string{"fr"}, Scene: true}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	h := handler(path, "http://127.0.0.1:18080")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api?t=tvsearch&tvdbid=9900001", nil))
	for _, expected := range []string{"Wrong &amp; Different", "fixture-1", `name="tvdbid" value="9900001"`,
		`name="imdb" value="9900003"`, `name="language" value="fr"`, `name="prematch" value="1"`,
		`name="category" value="5040"`, `total="1"`, `http://127.0.0.1:18080/never-download/fixture-1`} {
		if !strings.Contains(w.Body.String(), expected) {
			t.Errorf("missing %s: %s", expected, w.Body.String())
		}
	}
}

func TestFixtureNewznabNeverServesDownloadsOrAcceptsWrites(t *testing.T) {
	h := handler("unused", "http://127.0.0.1:18080")
	for _, c := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/never-download/fixture-1", 410}, {"POST", "/api?t=search", 405},
		{"GET", "/api?t=get", 400}, {"GET", "/other", 404},
	} {
		t.Run(c.method+"-"+c.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
			if w.Code != c.status {
				t.Fatalf("got %d want %d", w.Code, c.status)
			}
		})
	}
}
