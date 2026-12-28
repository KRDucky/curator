package parity

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	cf "github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/customformat/dictionarry"
	"github.com/KRDucky/curator/internal/customformat/trash"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/parser"
)

type result struct {
	Parsed  bool
	Matches []string
}

type batch struct {
	Formats map[string]json.RawMessage
	Cases   map[string]result
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func encode(t *testing.T, v any) []byte {
	t.Helper()
	b, e := json.Marshal(v)
	check(t, e)
	return b
}
func read(t *testing.T, path string, v any) {
	t.Helper()
	b, e := os.ReadFile(path)
	check(t, e)
	check(t, json.Unmarshal(b, v))
}

func TestParity(t *testing.T) {
	root := os.Getenv("CURATOR_PARITY_DIR")
	if root == "" {
		t.Skip("run python3 -I refresh.py check with a scratch directory for pinned guides")
	}
	a, e := trash.Read(os.DirFS(os.Getenv("CURATOR_TRASH_FIXTURE")), "b839273")
	check(t, e)
	b, e := dictionarry.Read(os.DirFS(os.Getenv("CURATOR_DICTIONARRY_SCHEMA")), os.DirFS(os.Getenv("CURATOR_DICTIONARRY_DATABASE")), "7f8638a")
	check(t, e)
	paths, e := filepath.Glob("../../../testdata/parser/*.json")
	check(t, e)
	names := map[string]bool{}
	for _, path := range paths {
		var cases []struct{ Name string }
		read(t, path, &cases)
		for _, c := range cases {
			names[c.Name] = true
		}
	}
	hashes := map[string]string{}
	for _, app := range []cf.App{cf.Sonarr, cf.Radarr} {
		work := batch{map[string]json.RawMessage{}, map[string]result{}}
		matchers := map[string]*cf.Matcher{}
		for _, s := range []guide.Snapshot{a, b} {
			hashes[string(s.Guide)] = fmt.Sprintf("%x", sha256.Sum256(encode(t, s)))
			for _, f := range s.Formats {
				if f.App != app {
					continue
				}
				id := string(s.Guide) + "/" + f.GuideID
				data, err := f.Definition.ArrJSON(app)
				check(t, err)
				work.Formats[id] = data
				matchers[id] = cf.NewMatcher(cf.Format{App: app, Origin: s.Guide, GuideID: f.GuideID, Definition: f.Definition}, nil)
			}
		}
		kind := parser.TV
		if app == cf.Radarr {
			kind = parser.Movies
		}
		for name := range names {
			p, err := parser.ParseAt(name, kind, time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC))
			r := result{Parsed: err == nil, Matches: []string{}}
			if err == nil {
				rel := cf.NewRelease(p)
				for id, m := range matchers {
					if m.Evaluate(rel).Outcome == cf.Met {
						r.Matches = append(r.Matches, id)
					}
				}
				slices.Sort(r.Matches)
			}
			work.Cases[name] = r
		}
		t.Log(app, len(work.Formats), len(work.Cases))
		compare(t, string(app), work.Cases)
		check(t, os.WriteFile(filepath.Join(root, string(app)+".json"), encode(t, work), 0600))
	}
	var want map[string]string
	read(t, "testdata/hashes.json", &want)
	if !maps.Equal(hashes, want) {
		t.Errorf("guide import changed: got %v, expected %v", hashes, want)
	}
}

type difference struct {
	Why      string
	Expected result
}

func same(a, b result) bool {
	return a.Parsed == b.Parsed && slices.Equal(a.Matches, b.Matches)
}

func compare(t *testing.T, app string, got map[string]result) {
	t.Helper()
	var refs map[string]result
	var diffs map[string]difference
	read(t, "testdata/"+app+"-reference.json", &refs)
	read(t, "testdata/"+app+"-differences.json", &diffs)
	if len(refs) == 0 || len(refs) != len(got) {
		t.Fatalf("%s corpus size changed: %d vs %d", app, len(got), len(refs))
	}
	for name, d := range diffs {
		ref, ok := refs[name]
		if !ok || strings.TrimSpace(d.Why) == "" || same(ref, d.Expected) {
			t.Errorf("%s %q: stale or unexplained exception", app, name)
		}
	}
	for name, want := range refs {
		if d, ok := diffs[name]; ok {
			want = d.Expected
		}
		if actual, ok := got[name]; !ok || !same(actual, want) {
			t.Errorf("%s %q: got %v, expected %v", app, name, actual, want)
		}
	}
}
