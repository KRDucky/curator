package trash

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetchPinnedRevisionAndReuse(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for p, b := range fixture(t) {
		w, e := z.Create("repo/" + p)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write(b.Data); e != nil {
			t.Fatal(e)
		}
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	sha := strings.Repeat("a", 40)
	var urls []string
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		urls = append(urls, r.URL.String())
		if r.Header.Get("User-Agent") != "Curator/test" {
			t.Error("missing user agent")
		}
		var body io.Reader
		switch r.URL.String() {
		case upstreamCommit:
			body = strings.NewReader(`{"object":{"type":"commit","sha":"` + sha + `"}}`)
		case upstreamZIP + sha:
			body = bytes.NewReader(buf.Bytes())
		default:
			t.Fatalf("unexpected URL %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body), Request: r}, nil
	})}
	f := NewFetcher("Curator/test", client)
	s, e := f.Fetch(context.Background(), guide.Source{Guide: customformat.TRaSH})
	if e != nil {
		t.Fatal(e)
	}
	if s.Revision != sha || len(urls) != 2 || len(s.Formats) != 4 {
		t.Fatalf("fetch %+v %v", s, urls)
	}
	if _, e = f.Fetch(context.Background(), guide.Source{Guide: customformat.TRaSH, Revision: sha, Snapshot: &s}); e != nil {
		t.Fatal(e)
	}
	if len(urls) != 3 || urls[2] != upstreamCommit {
		t.Fatalf("unchanged revision redownloaded: %v", urls)
	}
	incomplete := s
	incomplete.Problems = []guide.Problem{{App: customformat.Radarr, Kind: guide.ItemFormat, ItemID: "old", Item: "old.json", Reason: "unreadable by old parser"}}
	repaired, e := f.Fetch(context.Background(), guide.Source{Guide: customformat.TRaSH, Revision: sha, Snapshot: &incomplete})
	if e != nil || len(repaired.Problems) != 0 || repaired.Revision != sha {
		t.Fatalf("same-SHA problem recovery: %+v %v", repaired, e)
	}
	if len(urls) != 5 || urls[4] != upstreamZIP+sha {
		t.Fatalf("incomplete revision was not re-read: %v", urls)
	}
}

func TestFetchRejectsInvalidCommit(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{{500, "upstream error"}, {200, `{"object":{"type":"commit","sha":"../bad"}}`}, {200, `broken json`}} {
		client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != upstreamCommit {
				t.Fatalf("invalid SHA used for archive: %s", r.URL)
			}
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Request: r}, nil
		})}
		if _, e := NewFetcher("Curator/test", client).Fetch(context.Background(), guide.Source{}); e == nil {
			t.Fatal("accepted invalid commit response")
		}
	}
}
