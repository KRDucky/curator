package indexer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/profile"
)

const (
	testPass   = "p4sskey0123456789abcdef"
	testMagnet = "magnet:?xt=urn:btih:abababababababababababababababababababab&dn=x"
)

func TestDownload(t *testing.T) {
	var asked *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file":
			asked = r
			_, _ = w.Write([]byte("d4:infod6:piecesee"))
		case "/moved":
			http.Redirect(w, r, "/file", http.StatusFound)
		case "/magnet":
			http.Redirect(w, r, testMagnet, http.StatusMovedPermanently)
		case "/ftp":
			http.Redirect(w, r, "ftp://127.0.0.1/x", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop?k="+testPass, http.StatusFound)
		}
	}))
	defer srv.Close()
	c := NewClient("Curator/test")
	feed := func(p profile.Protocol) Feed {
		return Feed{Name: "Ix", Protocol: p, URL: srv.URL + "/api", Key: testKey}
	}
	for name, x := range map[string]struct {
		link    string
		proto   profile.Protocol
		data    bool
		magnet  string
		failure string
	}{
		"file":                {link: srv.URL + "/file?passkey=" + testPass, proto: profile.Torrent, data: true},
		"moved":               {link: srv.URL + "/moved?passkey=" + testPass, proto: profile.Usenet, data: true},
		"magnet link":         {link: testMagnet, proto: profile.Torrent, magnet: testMagnet},
		"redirect to magnet":  {link: srv.URL + "/magnet", proto: profile.Torrent, magnet: testMagnet},
		"magnet for usenet":   {link: testMagnet, proto: profile.Usenet, failure: "can't be used"},
		"usenet to a magnet":  {link: srv.URL + "/magnet", proto: profile.Usenet, failure: "no usable answer"},
		"redirect to a file":  {link: srv.URL + "/ftp", proto: profile.Torrent, failure: "no usable answer"},
		"loop":                {link: srv.URL + "/loop", proto: profile.Torrent, failure: "keeps redirecting"},
		"another kind of URL": {link: "file:///etc/passwd", proto: profile.Torrent, failure: "can't be used"},
	} {
		t.Run(name, func(t *testing.T) {
			asked = nil
			got, err := c.Download(t.Context(), feed(x.proto), x.link)
			if x.failure != "" {
				if err == nil || !strings.Contains(err.Error(), x.failure) || strings.Contains(err.Error(), testPass) {
					t.Fatal(got, err)
				}
				return
			}
			if err != nil || got.Magnet != x.magnet || (len(got.Data) > 0) != x.data {
				t.Fatalf("%+v %v", got, err)
			}
			if asked != nil && (asked.Referer() != "" || strings.Contains(asked.URL.String(), testKey) || asked.UserAgent() != "Curator/test") {
				t.Errorf("asked %s with %v", asked.URL, asked.Header)
			}
		})
	}
}

// What the indexer says is wrong decides who is at fault: a release that is
// gone says nothing about the indexer.
func TestDownloadFailures(t *testing.T) {
	for name, x := range map[string]struct {
		status int
		body   string
		kind   Kind
		reason string
	}{
		"gone":              {404, "", Refused, "no longer has"},
		"forbidden":         {403, "", Refused, "HTTP 403"},
		"too many":          {429, "", LimitReached, "429"},
		"server error":      {502, "", Unavailable, "HTTP 502"},
		"limit as XML":      {200, `<?xml version="1.0"?><error code="501" description="Download limit reached for ` + testPass + `"/>`, LimitReached, "Download limit"},
		"no such item, XML": {200, `<error code="300" description="No such item"/>`, Refused, "No such item"},
		"empty":             {200, "", Refused, "empty"},
	} {
		t.Run(name, func(t *testing.T) {
			f := serveFeed(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(x.status)
				_, _ = w.Write([]byte(x.body))
			})
			u, _ := url.Parse(f.URL)
			_, err := NewClient("").Download(context.Background(), f, "http://"+u.Host+"/dl/"+testPass+"/x.nzb?r="+testKey)
			var e *Error
			if !errors.As(err, &e) || e.Kind != x.kind || !strings.Contains(e.Reason, x.reason) {
				t.Fatalf("%+v", err)
			}
			if strings.Contains(e.Error(), testPass) || strings.Contains(e.Error(), testKey) {
				t.Errorf("a key is in %q", e)
			}
		})
	}
	c := NewClient("")
	c.maxFile = 5
	if _, err := c.Download(t.Context(), Feed{Name: "Ix", Protocol: profile.Usenet}, serveFeed(t, answer("123456")).URL); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Error(err)
	}
}

func TestDownloadKeepsToTheLimits(t *testing.T) {
	f := newFixture(t)
	status, asked := 200, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.WriteHeader(status)
		_, _ = w.Write([]byte("<nzb>"))
	}))
	defer srv.Close()
	ix := f.add(t, "Ix", srv.URL, func(n *New) { n.Settings.GrabLimit = 2 })
	get := func() error { _, err := f.Download(t.Context(), ix.ID, srv.URL+"/x.nzb"); return err }
	if err := get(); err != nil || f.listed(t, ix.ID).Grabs != 1 {
		t.Fatal(err)
	}
	// Told to wait: searching goes on, downloading doesn't.
	status = 429
	var e *Error
	if err := get(); !errors.As(err, &e) || e.Kind != LimitReached {
		t.Fatal(err)
	}
	l := f.listed(t, ix.ID)
	if l.GrabsAt == nil || !l.GrabsAt.Equal(f.now.Add(limitWait)) || l.RetryAt != nil {
		t.Fatalf("%+v", l.Indexer)
	}
	var later *NotNow
	if err := get(); !errors.As(err, &later) || asked != 2 {
		t.Fatal(err, asked)
	}
	// The user's own limit of 2 is used, even when the indexer's is over.
	f.now, status = f.now.Add(2*time.Hour), 200
	if err := get(); !errors.As(err, &later) || asked != 2 {
		t.Fatal(err, asked)
	}
	f.now = f.now.Add(23 * time.Hour)
	if err := get(); err != nil {
		t.Fatal(err)
	}
	// A server error is the indexer's; a missing release isn't.
	status = 404
	if err := get(); err == nil || f.listed(t, ix.ID).Failures != 0 {
		t.Fatal(err)
	}
	f.now, status = f.now.Add(25*time.Hour), 500
	if err := get(); err == nil || f.listed(t, ix.ID).Failures != 1 {
		t.Fatal(err)
	}
}
