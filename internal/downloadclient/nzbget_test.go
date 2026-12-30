package downloadclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

// fakeNzb answers as NZBGet 26.3 and Weaver 0.18.1 were seen to.
type fakeNzb struct {
	mu sync.Mutex
	*httptest.Server
	weaver          bool
	version         string
	readOnly        bool // a key that may not add
	paused          bool
	queue, history  []map[string]any
	next            int
	calls           []string
	appended        []any
	status          int           // of the next append's answer; the NZB is taken all the same
	lose, never     bool          // the answer to append is lost; and the NZB never arrived
	refuse          bool          // the NZB is no good
	problem         string        // append answers with this error
	finishes        bool          // the job ends just before it would be removed
	stuck, listless bool          // removals do nothing; nothing can be listed after an append
	reached, goOn   chan struct{} // the first append tells of itself, then waits
}

func newNzb(t *testing.T, weaver bool) *fakeNzb {
	f := &fakeNzb{weaver: weaver, version: "26.3", next: 7}
	if weaver {
		f.version, f.next = "16.0-weaver", 10000
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeNzb) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var in struct {
		Method string
		Params []any
	}
	user, pass, _ := r.BasicAuth()
	if r.URL.Path != "/base/jsonrpc" || r.Method != "POST" {
		w.WriteHeader(404)
		return
	}
	if pass != testPassword || !f.weaver && user != "admin" {
		w.WriteHeader(401)
		return
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		w.WriteHeader(400)
		return
	}
	f.calls = append(f.calls, in.Method)
	answer := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"version": "1.1", "result": v}) }
	refuse := func(status, code int, message string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "1.1", "error": map[string]any{"name": "JSONRPCError", "code": code, "message": message}})
	}
	switch in.Method {
	case "version":
		answer(f.version)
	case "status":
		answer(map[string]any{"DownloadPaused": f.paused, "PostPaused": f.paused})
	case "config":
		answer([]map[string]string{{"Name": "ControlPassword", "Value": testPassword}, {"Name": "DestDir", "Value": "/downloads/completed"},
			{"Name": "Category1.Name", "Value": "Movies"}, {"Name": "Category1.DestDir", "Value": ""}, {"Name": "Category2.Name", "Value": "curator-tv"}})
	case "listgroups", "history":
		if f.listless && f.appended != nil {
			w.WriteHeader(500)
			return
		}
		if in.Method == "listgroups" {
			answer(append([]map[string]any{}, f.queue...))
		} else {
			answer(append([]map[string]any{}, f.history...))
		}
	case "append":
		if f.readOnly {
			refuse(403, 401, "Access denied")
			return
		}
		if f.problem != "" {
			refuse(200, 2, f.problem)
			return
		}
		if reached := f.reached; reached != nil {
			f.reached = nil
			f.mu.Unlock()
			close(reached)
			<-f.goOn
			f.mu.Lock()
		}
		f.appended = in.Params
		if f.refuse {
			answer(map[bool]int{true: 0, false: -1}[f.weaver])
			return
		}
		if !f.never {
			f.queue = append(f.queue, map[string]any{"NZBID": f.next, "NZBName": strings.TrimSuffix(in.Params[0].(string), ".nzb"), "Kind": "NZB",
				"Category": in.Params[2], "DupeKey": in.Params[6], "Status": "QUEUED"})
			f.next++
		}
		if f.lose {
			panic(http.ErrAbortHandler)
		}
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		answer(f.next - 1)
	case "editqueue":
		command, id := in.Params[0].(string), int(in.Params[2].([]any)[0].(float64))
		f.calls[len(f.calls)-1] = fmt.Sprint(command, " ", id)
		if f.finishes {
			f.finishes, f.queue[0]["Status"] = false, "SUCCESS/ALL"
			f.history, f.queue = f.queue, nil
		}
		from := &f.queue
		if strings.HasPrefix(command, "History") {
			from = &f.history
		}
		i := slices.IndexFunc(*from, func(x map[string]any) bool { return x["NZBID"] == id })
		if i >= 0 && !f.stuck {
			*from = slices.Delete(*from, i, i+1)
		}
		answer(i >= 0 || f.weaver) // Weaver says yes to an ID it doesn't have
	default:
		refuse(200, 1, "Invalid procedure")
	}
}

func openNzb(t *testing.T, f *fakeNzb) api {
	t.Helper()
	a := open(t, NZBGet, f.URL+"/base", testPassword)
	a.(*nzbget).settle = time.Millisecond
	return a
}

// both runs a test as NZBGet and as Weaver.
func both(t *testing.T, test func(t *testing.T, f *fakeNzb, a api)) {
	for _, weaver := range []bool{false, true} {
		t.Run(map[bool]string{false: "NZBGet", true: "Weaver"}[weaver], func(t *testing.T) {
			f := newNzb(t, weaver)
			test(t, f, openNzb(t, f))
		})
	}
}

func TestNzbgetTellsWhichProgramAnswers(t *testing.T) {
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		want := "NZBGet 26.3"
		if f.weaver {
			want = "Weaver (NZBGet API 16.0)"
		}
		if v, err := a.version(t.Context()); err != nil || v != want {
			t.Errorf("%q %v, want %q", v, err, want)
		}
		if c, err := a.categories(t.Context()); err != nil || strings.Join(c, ",") != "Movies,curator-tv" {
			t.Error(c, err)
		}
		if p, err := a.folder(t.Context()); err != nil || p != "/downloads/completed" {
			t.Error(p, err)
		}
		if err := a.ready(t.Context(), "a category it doesn't have yet"); err != nil {
			t.Error(err)
		}
	})
	for v, ok := range map[string]bool{"17.1": false, "18.0": true, "21.2-testing": true, "24.3": true, "": false, "hello": false} {
		f := newNzb(t, false)
		f.version = v
		if err := openNzb(t, f).ready(t.Context(), "c"); (err == nil) != ok {
			t.Errorf("version %q: %v", v, err)
		}
	}
}

func TestNzbgetFailures(t *testing.T) {
	both(t, func(t *testing.T, f *fakeNzb, _ api) {
		a := open(t, NZBGet, f.URL+"/base", "wrong")
		for name, call := range map[string]func() error{
			"ready":      func() error { return a.ready(t.Context(), "c") },
			"categories": func() error { _, err := a.categories(t.Context()); return err },
		} {
			err := call()
			wantError(t, err, LoginRefused, "API key")
			if t.Failed() {
				t.Fatal(name)
			}
		}
		_, err := open(t, NZBGet, f.URL, testPassword).version(t.Context())
		wantError(t, err, BadAnswer, "check the URL")
	})
	down := httptest.NewServer(nil)
	down.Close()
	_, err := open(t, NZBGet, down.URL, testPassword).version(t.Context())
	wantError(t, err, Unavailable, "can't connect")
	for _, body := range []string{"<html>router</html>", `{}`, `{"result":null}`, `[]`, `{"result":7}`} {
		page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
		a := open(t, NZBGet, page.URL, testPassword)
		_, err = a.version(t.Context())
		wantError(t, err, BadAnswer, "NZBGet or Weaver")
		_, err = a.items(t.Context(), []string{"1:x"})
		wantError(t, err, BadAnswer, "NZBGet or Weaver")
		page.Close()
	}
}

func TestNzbgetAdd(t *testing.T) {
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		r := Release{Name: "../Näme: S01\n", Data: []byte(testNZB)}
		got, err := a.add(t.Context(), r, "curator-tv", true)
		if err != nil || got.Existed || got.ID == "" {
			t.Fatal(got, err)
		}
		p := f.appended
		data, _ := base64.StdEncoding.DecodeString(p[1].(string))
		if len(p) != 10 || string(data) != testNZB || p[2] != "curator-tv" || p[5] != false || p[8] != "FORCE" {
			t.Errorf("sent %v", p)
		}
		if name := p[0].(string); strings.ContainsAny(name, "/\\\n") || !strings.HasSuffix(name, "Näme_ S01.nzb") {
			t.Errorf("name %q", name)
		}
		items, err := a.items(t.Context(), []string{got.ID})
		if err != nil || items[got.ID].State != Queued || items[got.ID].ID != got.ID {
			t.Fatal(items, err)
		}
	})
}

// A client that was set up anew counts from the start again.
func TestNzbgetReusedNumberIsNotTheDownload(t *testing.T) {
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		got, err := a.add(t.Context(), Release{Name: "Show", Data: []byte(testNZB)}, "curator-tv", true)
		if err != nil {
			t.Fatal(err)
		}
		f.queue[0]["DupeKey"] = "someone else's"
		if items, err := a.items(t.Context(), []string{got.ID}); err != nil || len(items) != 0 {
			t.Error("took another download for it:", items, err)
		}
		if err := a.remove(t.Context(), got.ID, true); err != nil || len(f.queue) != 1 {
			t.Error("removed another download:", err, f.queue)
		}
	})
}

func TestNzbgetLostAnswer(t *testing.T) {
	for name, set := range map[string]func(*fakeNzb){"cut off": func(f *fakeNzb) { f.lose = true }, "server error": func(f *fakeNzb) { f.status = 502 }} {
		t.Run(name, func(t *testing.T) {
			both(t, func(t *testing.T, f *fakeNzb, a api) {
				set(f)
				r := Release{Name: "Show", Data: []byte(testNZB)}
				got, err := a.add(t.Context(), r, "curator-tv", true)
				if err != nil || got.ID == "" || len(f.queue) != 1 {
					t.Fatal("didn't find what it added:", got, err)
				}
				// Curator may have stopped before it could note that. A new
				// connection knows nothing of it.
				again, err := openNzb(t, f).add(t.Context(), r, "curator-tv", true)
				if err != nil || !again.Existed || again.ID != got.ID || len(f.queue) != 1 {
					t.Error("sent twice:", again, err, f.queue)
				}
			})
		})
	}
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		f.lose, f.never = true, true
		_, err := a.add(t.Context(), Release{Name: "Show", Data: []byte(testNZB)}, "curator-tv", true)
		wantError(t, err, Unclear, "may have")
	})
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		f.lose, f.listless = true, true
		_, err := a.add(t.Context(), Release{Name: "Show", Data: []byte(testNZB)}, "curator-tv", true)
		wantError(t, err, Unclear, "may have")
	})
}

func TestNzbgetAddsAgainOnlyWhatIsOver(t *testing.T) {
	for status, existed := range map[string]bool{"SUCCESS/ALL": true, "WARNING/SPACE": true, "FAILURE/PAR": false, "DELETED/HEALTH": false, "DELETED/MANUAL": false} {
		both(t, func(t *testing.T, f *fakeNzb, a api) {
			r := Release{Name: "Show", Data: []byte(testNZB)}
			got, err := a.add(t.Context(), r, "curator-tv", true)
			if err != nil {
				t.Fatal(err)
			}
			f.queue[0]["Status"], f.queue[0]["DestDir"] = status, "/downloads/completed/Show"
			f.history, f.queue = f.queue, nil
			again, err := a.add(t.Context(), r, "curator-tv", true)
			if err != nil || again.Existed != existed || (again.ID == got.ID) != existed {
				t.Errorf("%s: %+v %v", status, again, err)
			}
		})
	}
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		r := Release{Name: "Show", Data: []byte(testNZB)}
		if _, err := a.add(t.Context(), r, "curator-tv", true); err != nil {
			t.Fatal(err)
		}
		if got, err := a.add(t.Context(), r, "other", true); err != nil || got.Existed {
			t.Error("took one of another category:", got, err)
		}
	})
}

func TestNzbgetRefusals(t *testing.T) {
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		add := func() error {
			_, err := a.add(t.Context(), Release{Name: "Show", Data: []byte(testNZB)}, "curator-tv", true)
			return err
		}
		f.refuse = true
		wantError(t, add(), Rejected, "refused the NZB")
		f.refuse, f.status, f.never = false, 413, true
		wantError(t, add(), Rejected, "too large")
		// It said no, so another client may have the release.
		f.status, f.problem = 0, "invalid category "+testPassword
		var e *Error
		if err := add(); !errors.As(err, &e) || e.Kind != Misconfigured || !e.before || strings.Contains(e.Reason, testPassword) {
			t.Errorf("%+v", e)
		}
		f.problem, f.readOnly = "", true
		if err := add(); !errors.As(err, &e) || e.Kind != LoginRefused || !e.before || !strings.Contains(e.Reason, "Control the queue") {
			t.Errorf("%+v", e)
		}
	})
}

func TestNzbgetQueueStates(t *testing.T) {
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		get := func(x map[string]any) Item {
			t.Helper()
			x["NZBID"], x["NZBName"], x["DupeKey"] = 5, "N", "curator:m"
			f.queue = []map[string]any{x}
			items, err := a.items(t.Context(), []string{"5:m"})
			if err != nil || len(items) != 1 {
				t.Fatal(items, err)
			}
			return items["5:m"]
		}
		for status, want := range map[string]State{"QUEUED": Queued, "PAUSED": Paused, "DOWNLOADING": Downloading, "FETCHING": Downloading,
			"PP_QUEUED": Processing, "LOADING_PARS": Processing, "VERIFYING_SOURCES": Processing, "REPAIRING": Processing, "VERIFYING_REPAIRED": Processing,
			"RENAMING": Processing, "UNPACKING": Processing, "MOVING": Processing, "POST_UNPACK_RENAMING": Processing, "EXECUTING_SCRIPT": Processing, "PP_FINISHED": Processing, "NEW_ONE": Processing} {
			it := get(map[string]any{"Status": status, "FileSizeHi": 1, "FileSizeLo": 3, "RemainingSizeLo": 2, "DestDir": "/downloads/intermediate/N"})
			if it.State != want || it.Size != 1<<32+3 || it.Left != 2 || it.Path != "" || it.Name != "N" {
				t.Errorf("%s: %+v, want %s", status, it, want)
			}
			if want == Processing != (it.Reason != "") && want != Paused {
				t.Errorf("%s: reason %q", status, it.Reason)
			}
		}
		f.paused = true
		for status, want := range map[string]State{"QUEUED": Paused, "DOWNLOADING": Paused, "PP_QUEUED": Paused, "UNPACKING": Processing} {
			if it := get(map[string]any{"Status": status}); it.State != want || it.Reason == "" {
				t.Errorf("all paused, %s: %+v", status, it)
			}
		}
		if it := get(map[string]any{"Status": "DOWNLOADING", "MaxPriority": 900}); it.State != Downloading {
			t.Errorf("forced: %+v", it)
		}
	})
}

func TestNzbgetHistoryStates(t *testing.T) {
	for _, c := range []struct {
		status, unpack string
		want           State // "" is gone
		reason         string
	}{
		{"SUCCESS/ALL", "SUCCESS", Completed, ""}, {"SUCCESS/UNPACK", "SUCCESS", Completed, ""}, {"SUCCESS/HEALTH", "NONE", Completed, ""},
		{"SUCCESS/PAR", "NONE", Completed, ""}, {"SUCCESS/GOOD", "NONE", Completed, ""}, {"WARNING/SCRIPT", "SUCCESS", Completed, ""},
		{"WARNING/PASSWORD", "PASSWORD", Failed, "password"}, {"FAILURE/UNPACK", "PASSWORD", Failed, "password"},
		{"WARNING/SPACE", "SPACE", Blocked, "disk"}, {"FAILURE/UNPACK", "SPACE", Blocked, "disk"}, {"FAILURE/MOVE", "SUCCESS", Blocked, "move"},
		{"WARNING/DAMAGED", "NONE", Blocked, "damaged"}, {"WARNING/REPAIRABLE", "NONE", Blocked, "damaged"}, {"WARNING/SKIPPED", "NONE", Blocked, "skipped"},
		{"WARNING/HEALTH", "NONE", Failed, "missing"}, {"DELETED/HEALTH", "NONE", Failed, "missing"}, {"FAILURE/HEALTH", "NONE", Failed, "missing"},
		{"FAILURE/PAR", "NONE", Failed, "repair"}, {"FAILURE/UNPACK", "FAILURE", Failed, "unpack"}, {"FAILURE/SCAN", "NONE", Failed, "read"},
		{"FAILURE/BAD", "NONE", Failed, "marked"}, {"FAILURE/FETCH", "NONE", Blocked, "fetch"}, {"FAILURE/XYZ", "NONE", Blocked, "FAILURE/XYZ"},
		{"DELETED/COPY", "NONE", Blocked, "duplicate"}, {"DELETED/DUPE", "NONE", Blocked, "duplicate"},
		{"DELETED/MANUAL", "NONE", "", ""}, {"DELETED/GOOD", "NONE", "", ""}, {"STRANGE", "NONE", Blocked, "STRANGE"},
	} {
		both(t, func(t *testing.T, f *fakeNzb, a api) {
			f.history = []map[string]any{{"NZBID": 5, "NZBName": "N", "Kind": "NZB", "DupeKey": "curator:m", "Status": c.status, "UnpackStatus": c.unpack,
				"FileSizeLo": 10, "DestDir": "/downloads/completed/N", "FinalDir": ""}}
			items, err := a.items(t.Context(), []string{"5:m"})
			it, ok := items["5:m"]
			if err != nil || ok != (c.want != "") || it.State != c.want || !strings.Contains(it.Reason, c.reason) || (it.Reason == "") != (c.reason == "") {
				t.Errorf("%s: %+v %v, want %q with %q", c.status, it, err, c.want, c.reason)
			}
			if (it.Path != "") != (c.want == Completed) {
				t.Errorf("%s: path %q", c.status, it.Path)
			}
		})
	}
	w := newNzb(t, false) // on Windows
	w.history = []map[string]any{{"NZBID": 5, "DupeKey": "curator:m", "Status": "SUCCESS/ALL", "DestDir": `C:\Down\N`}, {"NZBID": 6, "Status": "SUCCESS/ALL", "DestDir": `c:\down\n\sub\`}}
	if items, _ := openNzb(t, w).items(t.Context(), []string{"5:m"}); !items["5:m"].Shared {
		t.Errorf("shared on Windows: %+v", items)
	}
	f := newNzb(t, false)
	f.history = []map[string]any{{"NZBID": 5, "DupeKey": "curator:m", "Kind": "NZB", "Status": "SUCCESS/ALL", "DestDir": "/downloads/completed/N", "FinalDir": "/moved/N"}}
	if items, _ := openNzb(t, f).items(t.Context(), []string{"5:m"}); items["5:m"].Path != "/moved/N" {
		t.Errorf("a script moved it: %+v", items)
	}
}

// NZBGet puts jobs with the same name into the same folder.
func TestNzbgetSharedFolder(t *testing.T) {
	job := func(id int, name, status, dir string) map[string]any {
		return map[string]any{"NZBID": id, "NZBName": name, "Kind": "NZB", "Category": "tv", "DupeKey": fmt.Sprint("curator:", id), "Status": status, "DestDir": dir}
	}
	for name, c := range map[string]struct {
		queue, history []map[string]any
		want           bool
	}{
		"alone":             {nil, nil, false},
		"finished":          {nil, []map[string]any{job(6, "N", "SUCCESS/ALL", "/c/tv/N")}, true},
		"other folder":      {nil, []map[string]any{job(6, "N", "SUCCESS/ALL", "/c/tv/N.#6")}, false},
		"on its way":        {[]map[string]any{job(6, "N", "UNPACKING", "/i/N.#6")}, nil, true},
		"inside it":         {nil, []map[string]any{job(6, "M", "SUCCESS/ALL", "/c/tv/N/sub")}, true},
		"around it":         {nil, []map[string]any{job(6, "M", "SUCCESS/ALL", "/c/tv/")}, true},
		"with a slash":      {nil, []map[string]any{job(6, "M", "SUCCESS/ALL", "/c//tv/N/")}, true},
		"longer name":       {nil, []map[string]any{job(6, "M", "SUCCESS/ALL", "/c/tv/NB")}, false},
		"other category":    {[]map[string]any{{"NZBID": 6, "NZBName": "n", "Category": "movies", "Status": "UNPACKING", "DestDir": "/i/n.#6"}}, nil, true},
		"queue inside it":   {[]map[string]any{job(6, "M", "MOVING", "/c/tv/N/M")}, nil, true},
		"folder unknown":    {nil, []map[string]any{job(6, "M", "SUCCESS/ALL", "")}, false},
		"another on it way": {[]map[string]any{job(6, "M", "UNPACKING", "/i/M.#6")}, nil, false},
	} {
		f := newNzb(t, false)
		f.queue, f.history = c.queue, append(c.history, job(5, "N", "SUCCESS/ALL", "/c/tv/N"))
		items, err := openNzb(t, f).items(t.Context(), []string{"5:5"})
		if err != nil || items["5:5"].Shared != c.want {
			t.Errorf("%s: %+v %v", name, items, err)
		}
	}
}

func TestNzbgetRemove(t *testing.T) {
	for _, c := range []struct {
		name, status string
		queued       bool
		files        bool
		want         string // the command; "" is refused
	}{
		{"finished", "SUCCESS/ALL", false, true, "HistoryFinalDelete 5"},
		{"finished, keep files", "SUCCESS/ALL", false, false, "HistoryFinalDelete 5"},
		{"needs the user", "WARNING/SPACE", false, true, "HistoryFinalDelete 5"},
		{"needs the user, keep files", "WARNING/SPACE", false, false, ""},
		{"marked good, keep files", "SUCCESS/GOOD", false, false, ""},
		{"failed, keep files", "FAILURE/PAR", false, false, ""},
		{"on its way", "DOWNLOADING", true, true, "GroupFinalDelete 5"},
		{"on its way, keep files", "DOWNLOADING", true, false, "GroupParkDelete 5"},
	} {
		both(t, func(t *testing.T, f *fakeNzb, a api) {
			x := map[string]any{"NZBID": 5, "NZBName": "N", "DupeKey": "curator:m", "Kind": "NZB", "Status": c.status, "DestDir": "/d/N"}
			if c.queued {
				f.queue = append(f.queue, x)
			} else {
				f.history = append(f.history, x)
			}
			err := a.remove(t.Context(), "5:m", c.files)
			edits := slices.DeleteFunc(slices.Clone(f.calls), func(s string) bool { return !strings.Contains(s, "Delete") })
			if strings.Join(edits, ",") != c.want {
				t.Errorf("%s: %v %v, want %q", c.name, edits, err, c.want)
			}
			if c.want == "" {
				wantError(t, err, Rejected, "deletes the files")
			} else if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		})
	}
	// It finishes while it's being removed.
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		f.queue = []map[string]any{{"NZBID": 5, "DupeKey": "curator:m", "Kind": "NZB", "Status": "PP_FINISHED"}}
		f.finishes = true
		if err := a.remove(t.Context(), "5:m", true); err != nil || len(f.queue)+len(f.history) != 0 {
			t.Error(err, f.queue, f.history)
		}
	})
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		if err := a.remove(t.Context(), "5:m", true); err != nil {
			t.Error("already gone:", err)
		}
		f.stuck = true
		f.history = []map[string]any{{"NZBID": 5, "DupeKey": "curator:m", "Kind": "NZB", "Status": "SUCCESS/ALL"}}
		wantError(t, a.remove(t.Context(), "5:m", true), Unavailable, "still has")
		for _, id := range []string{"", "5", "all", "x:m", "5:", "-1:m", "5:m,6:m"} {
			if err := a.remove(t.Context(), id, true); err == nil {
				t.Errorf("%q isn't one download", id)
			}
		}
	})
}

func TestNzbgetNextClientOnlyIfNothingWasSent(t *testing.T) {
	f := newFixture(t)
	first, second := newNzb(t, true), newSab(t)
	f.add(t, NZBGet, "Weaver", first.URL+"/base", 1)
	f.add(t, SABnzbd, "Sab", second.URL, 2)
	add := func() (Sent, error) {
		return f.Add(t.Context(), metadata.LibraryTV, profile.Usenet, nzb("Show"))
	}
	first.lose, first.never, first.listless = true, true, true
	_, err := add()
	wantError(t, err, Unclear, "may have")
	if len(second.fields) != 0 {
		t.Fatal("sent to a second client, though the first may have it")
	}
	first.lose, first.listless, first.appended, first.readOnly = false, false, nil, true
	sent, err := add()
	if err != nil || sent.Name != "Sab" || len(sent.Skipped) != 1 {
		t.Error("the first said no, so the next should have it:", sent, err)
	}
}

// Two titles can want the same NZB at once, and two Curators can run.
func TestNzbgetSameReleaseAtOnceIsSentOnce(t *testing.T) {
	f := newFixture(t)
	n := newNzb(t, false)
	c := f.add(t, NZBGet, "NZBGet", n.URL+"/base", 1)
	n.reached, n.goOn = make(chan struct{}), make(chan struct{})
	reached := n.reached
	other := NewService(NewStore(f.db, f.keys), "Curator/test", nil)
	other.store.now = f.store.now
	type result struct {
		Sent
		err error
	}
	add := func(s *Service) chan result {
		out := make(chan result, 1)
		go func() {
			sent, err := s.Add(t.Context(), metadata.LibraryTV, profile.Usenet, nzb("Show"))
			out <- result{sent, err}
		}()
		return out
	}
	first := add(f.Service)
	select {
	case <-reached:
	case r := <-first:
		t.Fatal(r)
	}
	second := add(other)
	// The second has to wait for the first. If it sends the NZB, it's done.
	var early *result
	for waits := false; !waits && early == nil; {
		select {
		case r := <-second:
			early = &r
		case <-time.After(5 * time.Millisecond):
			if err := f.db.Bun.NewRaw(`SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
				AND (classid::bigint << 32) | objid::bigint = hashtextextended(?, 0))`, sending(c.ID, nzb("Show"))).Scan(t.Context(), &waits); err != nil {
				t.Error(err)
				waits = true
			}
		}
	}
	close(n.goOn)
	a := <-first
	if early == nil {
		r := <-second
		early = &r
	}
	if a.err != nil || early.err != nil || a.ID != early.ID || a.Existed || !early.Existed || len(n.queue) != 1 {
		t.Errorf("%+v and %+v, with %d jobs", a, *early, len(n.queue))
	}
}

func TestNzbgetReport(t *testing.T) {
	both(t, func(t *testing.T, n *fakeNzb, _ api) {
		f := newFixture(t)
		r, err := f.Test(t.Context(), Connection{Kind: NZBGet, Name: "N", URL: n.URL + "/base/", Username: "admin", Password: testPassword}, DefaultSettings(NZBGet))
		if err != nil || r.Categories != 2 || len(r.Missing) != 0 || r.Folder != "/downloads/completed" || r.Version == "" {
			t.Errorf("%+v %v", r, err)
		}
		f.add(t, NZBGet, "N", n.URL+"/base", 1) // the database takes it
	})
}

// After a restart Curator follows downloads before it has any reason to ask
// which program it is.
func TestWeaverIsKnownWhenFollowing(t *testing.T) {
	both(t, func(t *testing.T, f *fakeNzb, a api) {
		f.history = []map[string]any{{"NZBID": 5, "NZBName": "Same", "Kind": "NZB", "DupeKey": "curator:m", "Status": "SUCCESS/ALL", "DestDir": "/downloads/completed/Same"}}
		f.queue = []map[string]any{{"NZBID": 6, "NZBName": "Same", "Kind": "NZB", "Status": "DOWNLOADING", "DestDir": "/downloads/completed/Same.#6"}}
		for range 2 {
			its, err := a.items(t.Context(), []string{"5:m"})
			if err != nil || its["5:m"].State != Completed || its["5:m"].Shared == f.weaver {
				t.Errorf("weaver %v: %+v %v", f.weaver, its, err)
			}
		}
		asked := 0
		for _, c := range f.calls {
			if c == "version" {
				asked++
			}
		}
		if asked != 1 {
			t.Errorf("asked for the version %d times", asked)
		}
	})
}

// Curator refuses this one to keep the files; the client is well.
func TestNzbgetRefusedRemovalLeavesTheClientUp(t *testing.T) {
	both(t, func(t *testing.T, f *fakeNzb, _ api) {
		s := newFixture(t)
		id := s.add(t, NZBGet, "N", f.URL+"/base", 1).ID
		f.history = []map[string]any{{"NZBID": 5, "NZBName": "N", "Kind": "NZB", "DupeKey": "curator:m", "Status": "FAILURE/PAR", "DestDir": "/downloads/completed/N"}}
		wantError(t, s.Remove(t.Context(), id, "5:m", false), Rejected, "deletes the files")
		if its, err := s.Items(t.Context(), id, []string{"5:m"}); err != nil || its["5:m"].State != Failed {
			t.Errorf("the client isn't followed any more: %+v %v", its, err)
		}
	})
}

// endsAfter is a context whose time runs out once it was asked that often.
type endsAfter struct {
	context.Context
	asked atomic.Int32
	times int32
}

func (c *endsAfter) Err() error {
	if c.asked.Add(1) > c.times {
		return context.DeadlineExceeded
	}
	return nil
}

func TestNzbgetFoundDownloadIsKeptWhenTimeRunsOut(t *testing.T) {
	f := newNzb(t, false)
	a := openNzb(t, f).(*nzbget)
	f.queue = []map[string]any{{"NZBID": 5, "NZBName": "N", "Kind": "NZB", "DupeKey": "curator:m", "Category": "tv", "Status": "QUEUED"}}
	got, err := a.look(&endsAfter{Context: t.Context(), times: 2}, "m", "tv", "lost") // both lists were read
	if err != nil || got.ID != "5:m" {
		t.Errorf("%+v %v", got, err)
	}
}
