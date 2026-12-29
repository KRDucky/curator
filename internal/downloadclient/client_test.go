package downloadclient

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testPassword = "s3cret-password"
	testNZB      = `<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"><file><segments><segment bytes="1" number="1">a@b</segment></segments></file></nzb>`
)

func testTorrent(name string) (data []byte, hash string) {
	info := fmt.Sprintf("d6:lengthi5e4:name%d:%s12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaae", len(name), name)
	sum := sha1.Sum([]byte(info))
	return []byte("d8:announce10:http://x/a4:info" + info + "e"), hex.EncodeToString(sum[:])
}

// fakeQbit answers as qBittorrent 5.3 was seen to.
type fakeQbit struct {
	mu sync.Mutex
	*httptest.Server
	portRefused, banned, old, breakAdd bool
	breakFind                          bool
	logins, posts                      int
	categories                         map[string]bool
	torrents                           map[string]map[string]any
	fields                             map[string]string
	hash                               string // of the torrent uploaded next
}

func newQbit(t *testing.T) *fakeQbit {
	f := &fakeQbit{categories: map[string]bool{}, torrents: map[string]map[string]any{}, fields: map[string]string{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeQbit) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	answer := func(status int, body string) { w.WriteHeader(status); _, _ = io.WriteString(w, body) }
	path := strings.TrimPrefix(r.URL.Path, "/api/v2/")
	if f.portRefused {
		answer(401, "Unauthorized")
		return
	}
	if path == "auth/login" {
		f.logins++
		switch {
		case f.banned:
			answer(403, "Your IP address has been banned after too many failed authentication attempts.")
		case r.PostFormValue("password") != testPassword && f.old:
			answer(200, "Fails.")
		case r.PostFormValue("password") != testPassword:
			answer(401, "Unauthorized")
		default:
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: fmt.Sprint(f.logins), Path: "/"})
			answer(200, "Ok.")
		}
		return
	}
	if r.URL.Path == "/" {
		answer(200, "<html>")
		return
	}
	if c, err := r.Cookie("SID"); err != nil || c.Value != fmt.Sprint(f.logins) {
		answer(403, "Forbidden")
		return
	}
	switch path {
	case "app/version":
		answer(200, "v5.3.2")
	case "app/defaultSavePath":
		answer(200, "/downloads")
	case "torrents/categories":
		_ = json.NewEncoder(w).Encode(f.categories)
	case "torrents/createCategory":
		f.categories[r.PostFormValue("category")] = true
	case "torrents/setShareLimits":
		if r.PostFormValue("shareLimitAction") == "" || r.PostFormValue("shareLimitsMode") == "" {
			answer(400, "Missing required parameters: shareLimitAction, shareLimitsMode") // since 5.3
			return
		}
		for _, k := range []string{"hashes", "ratioLimit", "seedingTimeLimit", "inactiveSeedingTimeLimit"} {
			f.fields["held "+k] = r.PostFormValue(k)
		}
	case "torrents/info":
		if f.breakFind {
			answer(500, "")
			return
		}
		out := []map[string]any{}
		for _, h := range strings.Split(r.FormValue("hashes"), "|") {
			if x, ok := f.torrents[h]; ok {
				out = append(out, x)
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	case "torrents/delete":
		f.fields["deleteFiles"] = r.PostFormValue("deleteFiles")
		delete(f.torrents, r.PostFormValue("hashes"))
	case "torrents/add":
		f.posts++
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			answer(400, "")
			return
		}
		for k, v := range r.MultipartForm.Value {
			f.fields[k] = v[0]
		}
		if f.hash == "" {
			answer(415, "Error: 'x.torrent' is not a valid torrent file.")
			return
		}
		f.torrents[f.hash] = map[string]any{"hash": f.hash, "name": "X", "category": f.fields["category"], "state": "downloading", "size": 100, "amount_left": 40}
		if f.breakAdd {
			panic(http.ErrAbortHandler)
		}
		answer(200, "Ok.")
	default:
		answer(404, "")
	}
}

// fakeSab answers as SABnzbd 5.2 was seen to.
type fakeSab struct {
	mu sync.Mutex
	*httptest.Server
	categories     []string
	queue, history string // slots
	paused         bool
	refuse, hang   bool
	host           bool
	asked          func() // runs at the next call
	urls           []string
	fields         map[string]string
	deleted        []string
	oddID          bool // it takes an NZB and gives no ID
}

func newSab(t *testing.T) *fakeSab {
	f := &fakeSab{categories: []string{"*", "movies", "curator-tv", "curator-anime", "curator-movies", "curator-animemovies"}, fields: map[string]string{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeSab) set(hang, refuse bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hang, f.refuse = hang, refuse
}

func (f *fakeSab) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.urls = append(f.urls, r.URL.String())
	if f.asked != nil {
		f.asked()
		f.asked = nil
	}
	if f.host {
		w.WriteHeader(403)
		fmt.Fprint(w, "Access denied - Hostname verification failed: https://sabnzbd.org/hostname-check")
		return
	}
	mode := r.FormValue("mode")
	if mode == "version" {
		fmt.Fprint(w, `{"version":"5.2.0"}`)
		return
	}
	if r.FormValue("apikey") != testPassword {
		w.WriteHeader(403)
		fmt.Fprint(w, "API Key Incorrect")
		return
	}
	switch mode {
	case "get_cats":
		_ = json.NewEncoder(w).Encode(map[string]any{"categories": f.categories})
	case "fullstatus":
		fmt.Fprint(w, `{"status":{"completedir":"/config/Downloads/complete"}}`)
	case "addfile":
		for k, v := range r.MultipartForm.Value {
			f.fields[k] = v[0]
		}
		f.fields["filename"] = r.MultipartForm.File["name"][0].Filename
		if f.hang {
			panic(http.ErrAbortHandler)
		}
		if f.oddID {
			fmt.Fprint(w, `{"status":true,"nzo_ids":[]}`)
			return
		}
		if f.refuse {
			fmt.Fprint(w, `{"status":false,"nzo_ids":[]}`)
			return
		}
		fmt.Fprint(w, `{"status":true,"nzo_ids":["nzo-1"]}`)
	case "queue", "history":
		if r.FormValue("name") == "delete" {
			f.deleted = append(f.deleted, mode+" "+r.FormValue("value")+" "+r.FormValue("del_files"))
			f.queue, f.history = "", ""
			fmt.Fprint(w, `{"status":true,"nzo_ids":[]}`)
			return
		}
		if mode == "queue" {
			fmt.Fprintf(w, `{"queue":{"paused":%v,"slots":[%s]}}`, f.paused, f.queue)
			return
		}
		fmt.Fprintf(w, `{"history":{"slots":[%s]}}`, f.history)
	}
}

func open(t *testing.T, k Kind, url, password string) api {
	t.Helper()
	a, err := connect(Connection{Kind: k, Name: k.Name(), URL: url, Username: "admin", Password: password}, "Curator/test")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func wantError(t *testing.T, err error, k ErrorKind, text string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Kind != k || !strings.Contains(e.Reason, text) {
		t.Errorf("got %v, want %s with %q", err, k, text)
	}
	if err != nil && strings.Contains(err.Error(), testPassword) {
		t.Errorf("the error holds the password: %v", err)
	}
}

func TestQbitSignInFailures(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*fakeQbit)
		kind ErrorKind
		text string
	}{
		"wrong password":            {func(*fakeQbit) {}, LoginRefused, "username or password"},
		"wrong password, version 4": {func(f *fakeQbit) { f.old = true }, LoginRefused, "username or password"},
		"banned":                    {func(f *fakeQbit) { f.banned = true }, LoginRefused, "blocked"},
		"port mapped to another":    {func(f *fakeQbit) { f.portRefused = true }, BadAnswer, "same port"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newQbit(t)
			c.set(f)
			_, err := open(t, QBittorrent, f.URL, "wrong").version(t.Context())
			wantError(t, err, c.kind, c.text)
		})
	}
}

func TestQbitSignsInAgainWhenTheSessionEnds(t *testing.T) {
	f := newQbit(t)
	a := open(t, QBittorrent, f.URL, testPassword)
	for range 2 {
		if v, err := a.version(t.Context()); err != nil || v != "5.3.2" {
			t.Fatal(v, err)
		}
	}
	if f.logins != 1 {
		t.Errorf("signed in %d times, want once", f.logins)
	}
	f.logins++ // the session is no longer known
	if _, err := a.version(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestQbitAdd(t *testing.T) {
	f := newQbit(t)
	a := open(t, QBittorrent, f.URL, testPassword)
	data, hash := testTorrent("Show.S01E01")
	f.hash = hash
	if err := a.ready(t.Context(), "curator-tv"); err != nil || !f.categories["curator-tv"] {
		t.Fatal("category not made:", err)
	}
	got, err := a.add(t.Context(), Release{Name: "Show", Data: data}, "curator-tv", true)
	if err != nil || got != (Added{ID: hash}) {
		t.Fatal(got, err)
	}
	// Curator decides when seeding is over, so no limit of qBittorrent's may
	// remove the files first.
	for k, want := range map[string]string{"category": "curator-tv", "ratioLimit": "-1", "seedingTimeLimit": "-1", "inactiveSeedingTimeLimit": "-1", "stopped": "false", "paused": "false",
		"contentLayout": "Subfolder"} { // its files never lie among another's
		if f.fields[k] != want {
			t.Errorf("%s = %q, want %q", k, f.fields[k], want)
		}
	}
	// Asked again, as after a restart, it isn't sent twice.
	got, err = a.add(t.Context(), Release{Name: "Show", Data: data}, "curator-tv", true)
	if err != nil || got != (Added{ID: hash, Existed: true}) || f.posts != 1 {
		t.Fatal(got, err, f.posts)
	}
	// It may be there from another program that used the category.
	for k, want := range map[string]string{"hashes": hash, "ratioLimit": "-1", "seedingTimeLimit": "-1", "inactiveSeedingTimeLimit": "-1"} {
		if got := f.fields["held "+k]; got != want {
			t.Errorf("existing torrent: %s = %q, want %q", k, got, want)
		}
	}
	// The user's own torrent is never taken over.
	f.torrents[hash]["category"] = "linux"
	_, err = a.add(t.Context(), Release{Name: "Show", Data: data}, "curator-tv", true)
	wantError(t, err, Rejected, `"linux"`)
}

func TestQbitAddMagnet(t *testing.T) {
	f := newQbit(t)
	f.hash = strings.Repeat("ab", 20)
	got, err := open(t, QBittorrent, f.URL, testPassword).add(t.Context(), Release{Name: "Show", Magnet: "magnet:?xt=urn:btih:" + strings.ToUpper(f.hash)}, "curator-tv", false)
	if err != nil || got.ID != f.hash || !strings.HasPrefix(f.fields["urls"], "magnet:") {
		t.Fatal(got, err, f.fields)
	}
	if _, set := f.fields["ratioLimit"]; set {
		t.Error("the client's own seed limits were replaced")
	}
}

func TestQbitAddFindsWhatALostAnswerAdded(t *testing.T) {
	f := newQbit(t)
	data, hash := testTorrent("Show.S01E01")
	f.hash, f.breakAdd = hash, true
	got, err := open(t, QBittorrent, f.URL, testPassword).add(t.Context(), Release{Name: "Show", Data: data}, "curator-tv", true)
	if err != nil || got.ID != hash {
		t.Fatal(got, err)
	}
}

func TestQbitRefusesABrokenTorrent(t *testing.T) {
	f := newQbit(t)
	data, _ := testTorrent("Show.S01E01")
	_, err := open(t, QBittorrent, f.URL, testPassword).add(t.Context(), Release{Name: "Show", Data: data}, "curator-tv", true)
	wantError(t, err, Rejected, "torrent")
}

func TestQbitStates(t *testing.T) {
	f := newQbit(t)
	a := open(t, QBittorrent, f.URL, testPassword)
	for state, want := range map[string]State{
		"queuedDL": Queued, "checkingResumeData": Queued, "metaDL": Downloading, "forcedMetaDL": Downloading, "downloading": Downloading, "forcedDL": Downloading,
		"stalledDL": Downloading, "checkingDL": Downloading, "allocating": Downloading, "pausedDL": Paused, "stoppedDL": Paused, "moving": Processing,
		"uploading": Seeding, "stalledUP": Seeding, "forcedUP": Seeding, "queuedUP": Seeding, "checkingUP": Seeding, "pausedUP": Completed, "stoppedUP": Completed,
		"error": Blocked, "missingFiles": Blocked, "unknown": Blocked, "somethingNew": Blocked,
	} {
		f.torrents["h"] = map[string]any{"hash": "h", "name": "N", "state": state, "size": 100, "amount_left": 40, "ratio": 1.5, "seeding_time": 60, "content_path": "/downloads/N"}
		items, err := a.items(t.Context(), []string{"h", "gone"})
		it := items["h"]
		if err != nil || len(items) != 1 || it.State != want {
			t.Errorf("%s: %+v %v, want %s", state, it, err, want)
		}
		if (want == Blocked || state == "stalledDL" || state == "metaDL") && it.Reason == "" {
			t.Errorf("%s has no reason", state)
		}
		if it.Size != 100 || it.Left != 40 || it.Ratio != 1.5 || it.Seeded != time.Minute || it.Path != "/downloads/N" {
			t.Errorf("%s: %+v", state, it)
		}
	}
}

// Some torrents have no folder of their own. qBittorrent then gives the save
// folder, with the files of all the others.
func TestQbitSharedFolder(t *testing.T) {
	f := newQbit(t)
	f.torrents["h"] = map[string]any{"hash": "h", "name": "N", "state": "uploading", "size": 100, "content_path": "/downloads/tv", "save_path": "/downloads/tv/"}
	items, err := open(t, QBittorrent, f.URL, testPassword).items(t.Context(), []string{"h"})
	if it := items["h"]; err != nil || it.Path != "" || !strings.Contains(it.Reason, "/downloads/tv") {
		t.Errorf("%+v %v", it, err)
	}
}

func TestRemove(t *testing.T) {
	q := newQbit(t)
	q.torrents["h"] = map[string]any{"hash": "h", "state": "stoppedUP"}
	if err := open(t, QBittorrent, q.URL, testPassword).remove(t.Context(), "h", false); err != nil || len(q.torrents) != 0 || q.fields["deleteFiles"] != "false" {
		t.Error(err, q.torrents, q.fields)
	}
	if err := open(t, QBittorrent, q.URL, testPassword).remove(t.Context(), "all", true); err == nil {
		t.Error(`"all" would remove every torrent`)
	}
	s := newSab(t)
	s.history = `{"nzo_id":"nzo-1","status":"Completed"}`
	a := open(t, SABnzbd, s.URL, testPassword)
	if err := a.remove(t.Context(), "nzo-1", false); err != nil || strings.Join(s.deleted, ",") != "queue nzo-1 0,history nzo-1 0" {
		t.Error(err, s.deleted)
	}
	for _, id := range []string{"", "all", "failed", "completed", "a,b"} {
		if err := a.remove(t.Context(), id, true); err == nil {
			t.Errorf("%q would remove more than one download", id)
		}
	}
}

func TestSabFailures(t *testing.T) {
	f := newSab(t)
	_, err := open(t, SABnzbd, f.URL, "wrong").categories(t.Context())
	wantError(t, err, LoginRefused, "not the NZB key")
	f.host = true
	_, err = open(t, SABnzbd, f.URL, testPassword).categories(t.Context())
	wantError(t, err, BadAnswer, "host_whitelist")

	down := httptest.NewServer(nil)
	down.Close()
	for _, k := range []Kind{SABnzbd, QBittorrent} {
		_, err = open(t, k, down.URL, testPassword).version(t.Context())
		wantError(t, err, Unavailable, "can't connect")
		page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>router</html>") }))
		_, err = open(t, k, page.URL, testPassword).categories(t.Context())
		wantError(t, err, BadAnswer, "check the URL")
		page.Close()
		moved := httptest.NewServer(http.RedirectHandler("http://other.test/", http.StatusFound))
		_, err = open(t, k, moved.URL, testPassword).categories(t.Context())
		wantError(t, err, BadAnswer, "redirect")
		moved.Close()
	}
}

func TestSabAdd(t *testing.T) {
	f := newSab(t)
	a := open(t, SABnzbd, f.URL, testPassword)
	// SABnzbd files an unknown category under its default without a word.
	wantError(t, a.ready(t.Context(), "nope"), Misconfigured, `"nope"`)
	if err := a.ready(t.Context(), "curator-tv"); err != nil {
		t.Fatal(err)
	}
	got, err := a.add(t.Context(), Release{Name: "../Show/S01\n", Data: []byte(testNZB)}, "curator-tv", true)
	if err != nil || got.ID != "nzo-1" || f.fields["cat"] != "curator-tv" || strings.ContainsAny(f.fields["filename"], "/\\\n") {
		t.Fatal(got, err, f.fields)
	}
	for _, u := range f.urls {
		if strings.Contains(u, testPassword) {
			t.Error("the key is in the URL:", u)
		}
	}
	f.set(false, true)
	_, err = a.add(t.Context(), Release{Name: "Show", Data: []byte(testNZB)}, "curator-tv", true)
	wantError(t, err, Rejected, "SABnzbd refused")
	f.set(true, false)
	_, err = a.add(t.Context(), Release{Name: "Show", Data: []byte(testNZB)}, "curator-tv", true)
	wantError(t, err, Unclear, "may have")
}

func TestSabStates(t *testing.T) {
	f := newSab(t)
	a := open(t, SABnzbd, f.URL, testPassword)
	get := func() Item {
		t.Helper()
		items, err := a.items(t.Context(), []string{"n"})
		if err != nil {
			t.Fatal(err)
		}
		return items["n"]
	}
	for status, want := range map[string]State{"Downloading": Downloading, "Queued": Queued, "Propagating": Queued, "Grabbing": Queued, "Paused": Paused, "Checking": Processing} {
		f.queue = `{"nzo_id":"n","filename":"N","status":"` + status + `","mb":"2.00","mbleft":"0.50","priority":"Normal","labels":[]}`
		if it := get(); it.State != want || it.Size != 2<<20 || it.Left != 1<<19 {
			t.Errorf("%s: %+v, want %s", status, it, want)
		}
	}
	f.paused = true
	f.queue = `{"nzo_id":"n","status":"Queued","mb":"1","mbleft":"1","priority":"Normal"}`
	if it := get(); it.State != Paused || it.Reason == "" {
		t.Errorf("all paused: %+v", it)
	}
	f.queue = `{"nzo_id":"n","status":"Downloading","mb":"1","mbleft":"1","priority":"Force"}`
	if it := get(); it.State != Downloading {
		t.Errorf("forced: %+v", it)
	}
	f.queue = `{"nzo_id":"n","status":"Paused","mb":"1","mbleft":"1","labels":["ENCRYPTED"]}`
	if it := get(); it.State != Blocked || !strings.Contains(it.Reason, "password") {
		t.Errorf("encrypted: %+v", it)
	}
	f.queue = ""
	for status, want := range map[string]State{"Completed": Completed, "Failed": Failed, "Verifying": Processing, "Repairing": Processing, "Extracting": Processing, "Moving": Processing, "Running": Processing, "Queued": Processing} {
		f.history = `{"nzo_id":"n","name":"N","status":"` + status + `","bytes":10,"storage":"/complete/N","fail_message":"Unpacking failed,\nkey ` + testPassword + `"}`
		it := get()
		if it.State != want || it.Size != 10 {
			t.Errorf("%s: %+v, want %s", status, it, want)
		}
		if (it.Path != "") != (want == Completed) {
			t.Errorf("%s: path %q", status, it.Path)
		}
		if want == Failed && (!strings.Contains(it.Reason, "Unpacking failed") || strings.Contains(it.Reason, testPassword) || strings.Contains(it.Reason, "\n")) {
			t.Errorf("reason %q", it.Reason)
		}
	}
}

func TestInfoHash(t *testing.T) {
	data, hash := testTorrent("A")
	if got, err := torrentHashes(data); err != nil || len(got) != 1 || got[0] != hash {
		t.Error(got, err)
	}
	for _, bad := range []string{"", "x", "<html>", "d", "de", "d4:infode", "d4:infoi1ee", "d4:infod4:name", "d4:info999999999999999999:a", "d4:info-1:ae", string(data) + "x", strings.Repeat("l", 1<<20), "d4:info" + strings.Repeat("d1:a", 5000)} {
		if got, err := torrentHashes([]byte(bad)); err == nil {
			t.Errorf("%.20q gave %v", bad, got)
		}
	}
	for magnet, want := range map[string]string{
		"magnet:?xt=urn:btih:" + strings.ToUpper(hash) + "&dn=x":    hash,
		"magnet:?dn=x&xt=urn:btih:VOV2XK5LVOV2XK5LVOV2XK5LVOV2XK5L": "ababababab" + "ababababab" + "ababababab" + "ababababab",
		"magnet:?xt=urn:btmh:1220" + strings.Repeat("cd", 32):       strings.Repeat("cd", 20),
		"magnet:?xt=urn:btih:zz":                                    "", "http://x/": "", "magnet:?dn=x": "",
	} {
		got, err := magnetHashes(magnet)
		if want == "" && err == nil || want != "" && (err != nil || len(got) != 1 || got[0] != want) {
			t.Errorf("%s: %v %v", magnet, got, err)
		}
	}
}

func FuzzTorrentHashes(f *testing.F) {
	data, _ := testTorrent("A")
	f.Add(data)
	f.Add([]byte("d4:infod12:meta versioni2eee"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if got, err := torrentHashes(b); (err == nil) != (len(got) > 0) {
			t.Fatal(got, err)
		}
	})
}

func TestCancelledCallIsNoFailure(t *testing.T) {
	f := newQbit(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := open(t, QBittorrent, f.URL, testPassword).version(ctx); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

func TestSabTookItWithoutAnID(t *testing.T) {
	f := newSab(t)
	f.oddID = true
	_, err := open(t, SABnzbd, f.URL, testPassword).add(t.Context(), Release{Name: "Show", Data: []byte(testNZB)}, "curator-tv", true)
	wantError(t, err, Unclear, "look there")
}
