package animelists

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/KRDucky/curator/internal/metadata/provider"
)

func newTestClient(t *testing.T, h http.HandlerFunc, maxBody int64) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL, UserAgent: "Curator/test", maxBody: maxBody, rate: rate.Inf,
		sleep: func(ctx context.Context, d time.Duration) error { return ctx.Err() }})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestFetch(t *testing.T) {
	body, err := os.ReadFile("testdata/anime-list-master.xml")
	if err != nil {
		t.Fatal(err)
	}
	const etag = `"abc123"`
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+AnimeListsPath {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("User-Agent") != "Curator/test" {
			t.Errorf("User-Agent %q", r.Header.Get("User-Agent"))
		}
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		_, _ = w.Write(body)
	}, 0)

	d, err := c.Fetch(context.Background(), AnimeListsPath, "")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if d.NotModified || d.ETag != etag || string(d.Body) != string(body) || d.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("first fetch: etag %q, %d bytes, sum %s", d.ETag, len(d.Body), d.SHA256)
	}
	if es, err := ParseAnimeLists(strings.NewReader(string(d.Body))); err != nil || len(es) != 31 {
		t.Errorf("parse fetched body: %d %v", len(es), err)
	}

	d, err = c.Fetch(context.Background(), AnimeListsPath, etag)
	if err != nil || !d.NotModified || d.ETag != etag || d.Body != nil {
		t.Errorf("conditional fetch: %+v %v", d, err)
	}

	_, err = c.Fetch(context.Background(), FribbPath, "")
	if !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("missing file: %v", err)
	}
}

func TestFetchRefuses(t *testing.T) {
	cases := []struct {
		name string
		h    http.HandlerFunc
		etag string
		test func(t *testing.T, d Download, err error)
	}{
		{"too big", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("x", 101)))
		}, "", func(t *testing.T, d Download, err error) {
			var pe *provider.Error
			if !errors.As(err, &pe) || pe.Kind != provider.BadResponse {
				t.Errorf("got %v", err)
			}
		}},
		{"empty body", func(w http.ResponseWriter, r *http.Request) {}, "", func(t *testing.T, d Download, err error) {
			if err == nil || !strings.Contains(err.Error(), "empty") {
				t.Errorf("got %v", err)
			}
		}},
		{"server error after retries", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}, "", func(t *testing.T, d Download, err error) {
			if !errors.Is(err, provider.ErrUnavailable) {
				t.Errorf("got %v", err)
			}
		}},
		{"304 without an ETag sent", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotModified)
		}, "", func(t *testing.T, d Download, err error) {
			if err == nil || d.NotModified {
				t.Errorf("an unasked 304 must not count as not modified: %+v %v", d, err)
			}
		}},
		{"junk ETag dropped", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", strings.Repeat("e", 300))
			_, _ = w.Write([]byte("<anime-list/>"))
		}, "", func(t *testing.T, d Download, err error) {
			if err != nil || d.ETag != "" {
				t.Errorf("got %q %v", d.ETag, err)
			}
		}},
		{"junk ETag not sent", func(w http.ResponseWriter, r *http.Request) {
			if _, ok := r.Header["If-None-Match"]; ok {
				t.Errorf("sent If-None-Match %q", r.Header.Get("If-None-Match"))
			}
			_, _ = w.Write([]byte("[]"))
		}, "\"a\x01b\"", func(t *testing.T, d Download, err error) {
			if err != nil {
				t.Error(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cl := newTestClient(t, c.h, 100)
			d, err := cl.Fetch(context.Background(), FribbPath, c.etag)
			c.test(t, d, err)
		})
	}
}
