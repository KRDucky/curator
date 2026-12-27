package dictionarry

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/jobs"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func zipped(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for path, data := range files {
		f, e := w.Create(path)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = io.WriteString(f, data); e != nil {
			t.Fatal(e)
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}
func TestArchiveFS(t *testing.T) {
	b := zipped(t, map[string]string{"repo/pcd.json": "{}", "repo/ops/0.example.sql": "SELECT 1;"})
	f, e := archiveFS(b)
	if e != nil {
		t.Fatal(e)
	}
	if data, e := fs.ReadFile(f, "ops/0.example.sql"); e != nil || string(data) != "SELECT 1;" {
		t.Fatalf("%q %v", data, e)
	}
	for _, bad := range []string{"repo/../evil", "outside/ops.sql", "repo/ops\\evil.sql", "repo/pcd.json/other"} {
		b := zipped(t, map[string]string{"repo/pcd.json": "{}", bad: "bad"})
		if _, e := archiveFS(b); e == nil {
			t.Fatalf("unsafe archive accepted: %s", bad)
		}
	}
}
func TestFetchRejectsUnsupportedSchema(t *testing.T) {
	sha := strings.Repeat("a", 40)
	b := zipped(t, map[string]string{"repo/pcd.json": `{"dependencies":{"https://github.com/Dictionarry-Hub/schema":"99.0.0"}}`})
	n := 0
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		n++
		var body io.Reader
		switch r.URL.String() {
		case databaseRef:
			body = strings.NewReader(`{"object":{"type":"commit","sha":"` + sha + `"}}`)
		case databaseZIP + sha:
			body = bytes.NewReader(b)
		default:
			t.Fatalf("unexpected fetch %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body), Request: r}, nil
	})}
	if _, e := NewFetcher("Curator/test", client).Fetch(context.Background(), guide.Source{}); e == nil || !jobs.IsPermanent(e) || !strings.Contains(e.Error(), "unsupported Dictionarry schema") {
		t.Fatalf("got %v", e)
	}
	if n != 2 {
		t.Fatalf("unexpected download count %d", n)
	}
}
func zipFixture(t *testing.T, root string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, dir := range []string{"ops", "tweaks"} {
		entries, e := os.ReadDir(root + "/" + dir)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".sql") {
				continue
			}
			p := dir + "/" + entry.Name()
			b, e := os.ReadFile(root + "/" + p)
			if e != nil {
				t.Fatal(e)
			}
			f, e := w.Create("repo/" + p)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = f.Write(b); e != nil {
				t.Fatal(e)
			}
		}
	}
	b, e := os.ReadFile(root + "/pcd.json")
	if e != nil {
		t.Fatal(e)
	}
	f, e := w.Create("repo/pcd.json")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write(b); e != nil {
		t.Fatal(e)
	}
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}
func TestFetchPinnedCorpus(t *testing.T) {
	schema, db := os.Getenv("CURATOR_DICTIONARRY_SCHEMA"), os.Getenv("CURATOR_DICTIONARRY_DATABASE")
	if schema == "" || db == "" {
		t.Skip("set pinned schema and database paths")
	}
	sz, dz := zipFixture(t, schema), zipFixture(t, db)
	sha := "7f8638abd4fc34e7b97f5269d939d7702011e154"
	n := 0
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		n++
		var body io.Reader
		switch r.URL.String() {
		case databaseRef:
			body = strings.NewReader(`{"object":{"type":"commit","sha":"` + sha + `"}}`)
		case databaseZIP + sha:
			body = bytes.NewReader(dz)
		case schemaZIP + schemaCommit:
			body = bytes.NewReader(sz)
		default:
			t.Fatalf("unexpected fetch %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body), Request: r}, nil
	})}
	s, e := NewFetcher("Curator/test", client).Fetch(context.Background(), guide.Source{})
	if e != nil {
		t.Fatal(e)
	}
	if n != 3 || s.Revision != sha || len(s.Formats) != 491 || len(s.Profiles) != 22 {
		t.Fatalf("download result: requests %d rev %s formats %d profiles %d", n, s.Revision, len(s.Formats), len(s.Profiles))
	}
}

func TestSameRevisionIntentionalOmissionCache(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name          string
		version       int
		notApplicable bool
		wantRequests  int
	}{
		{"known intentional absence", readerVersion, true, 1},
		{"older reader", readerVersion - 1, true, 2},
		{"unreadable item", readerVersion, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				n++
				if r.URL.String() == databaseRef {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"object":{"type":"commit","sha":"` + sha + `"}}`))}, nil
				}
				return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(""))}, nil
			})}
			s := guide.Snapshot{Guide: customformat.Dictionarry, Revision: sha, ReaderVersion: tc.version, Problems: []guide.Problem{{App: customformat.Sonarr, Kind: guide.ItemFormat, ItemID: "movie", Item: "movie", Reason: "omitted", NotApplicable: tc.notApplicable}}}
			got, e := NewFetcher("Curator/test", client).Fetch(context.Background(), guide.Source{Guide: s.Guide, Revision: sha, Snapshot: &s})
			if n != tc.wantRequests {
				t.Fatalf("requests %d want %d", n, tc.wantRequests)
			}
			if tc.wantRequests == 1 && (e != nil || got.Revision != sha) {
				t.Fatalf("didn't reuse valid snapshot: %+v %v", got, e)
			}
			if tc.wantRequests == 2 && (e == nil || jobs.IsPermanent(e)) {
				t.Fatalf("transient HTTP failure misclassified: %v", e)
			}
		})
	}
}

func TestRefusedOperationPermanent(t *testing.T) {
	sha := strings.Repeat("a", 40)
	db := zipped(t, map[string]string{"repo/pcd.json": `{"dependencies":{"https://github.com/Dictionarry-Hub/schema":"1.1.0"}}`, "repo/ops/1.refused.sql": "ATTACH ':memory:' AS bad;"})
	schema := zipped(t, map[string]string{"schema/pcd.json": `{"version":"1.1.0"}`, "schema/ops/0.schema.sql": "CREATE TABLE test(id INTEGER);"})
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		var b io.Reader
		switch r.URL.String() {
		case databaseRef:
			b = strings.NewReader(`{"object":{"type":"commit","sha":"` + sha + `"}}`)
		case databaseZIP + sha:
			b = bytes.NewReader(db)
		case schemaZIP + schemaCommit:
			b = bytes.NewReader(schema)
		default:
			t.Fatalf("unexpected fetch %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(b)}, nil
	})}
	s, e := NewFetcher("Curator/test", client).Fetch(context.Background(), guide.Source{})
	if e == nil || !jobs.IsPermanent(e) || s.Revision != "" || !strings.Contains(e.Error(), "1.refused.sql") {
		t.Fatalf("refused operation not permanently failed: %+v %v", s, e)
	}
}
