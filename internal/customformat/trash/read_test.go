package trash

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
)

const aID = "00000000000000000000000000000001"
const bID = "00000000000000000000000000000002"
const pID = "00000000000000000000000000000003"
const gID = "00000000000000000000000000000004"
const qID = "00000000000000000000000000000005"

// Deliberately use nonstandard directories: the manifest, not filenames,
// drives the importer. IDs are also deliberately reused across apps.
func fixture(t *testing.T) fstest.MapFS {
	t.Helper()
	f := fstest.MapFS{}
	put := func(p, v string) { f[p] = &fstest.MapFile{Data: []byte(v)} }
	meta := map[string]map[string][]string{}
	for _, app := range []string{"sonarr", "radarr"} {
		dir := app + "/custom/"
		meta[app] = map[string][]string{"custom_formats": {dir + "formats"}, "qualities": {dir + "sizes.json"}, "quality_profiles": {dir + "profiles.json"}, "quality_profile_groups": {dir + "categories.json"}, "custom_format_groups": {dir + "groups.json"}, "conflicts": {dir + "conflicts.json"}}
		raw := `{"trash_id":"ID","name":"NAME","includeCustomFormatWhenRenaming":false,"trash_scores":SCORES,"specifications":[{"name":"Title","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"fields":{"value":"x"}}]}`
		replace := func(s, id, name, scores string) string {
			return strings.NewReplacer("ID", id, "NAME", name, "SCORES", scores).Replace(s)
		}
		put(dir+"formats/a.json", replace(raw, aID, "A", `{"default":10,"anime":0}`))
		put(dir+"formats/b.json", replace(raw, bID, "B", `{"default":20}`))
		remux := "Bluray-1080p Remux"
		if app == "radarr" {
			remux = "Remux-1080p"
		}
		put(dir+"profiles.json", strings.NewReplacer("PID", pID, "QID", qID, "AID", aID, "BID", bID, "REMUX", remux).Replace(`{"trash_id":"PID","name":"Anime","trash_score_set":"anime","trash_quality_definition":{"anime":"QID"},"upgradeAllowed":true,"cutoff":"REMUX","minFormatScore":0,"cutoffFormatScore":10000,"minUpgradeFormatScore":1,"items":[{"name":"REMUX","allowed":true},{"name":"WEB 1080p","allowed":true,"items":["WEBDL-1080p","WEBRip-1080p"]}],"formatItems":{"A":"AID","B":"BID"}}`))
		put(dir+"categories.json", `[{"name":"Anime","profiles":{"profile":"`+pID+`"}}]`)
		put(dir+"groups.json", `{"trash_id":"`+gID+`","name":"Extra formats","default":"true","custom_formats":[{"trash_id":"`+bID+`","required":true,"default":true}],"quality_profiles":{"include":{"Anime":"`+pID+`"}}}`)
		put(dir+"sizes.json", `{"trash_id":"`+qID+`","type":"anime","qualities":[{"quality":"`+remux+`","min":1,"preferred":2,"max":3}]}`)
		put(dir+"conflicts.json", `{"custom_formats":[{"`+aID+`":{"name":"A","desc":"Choose one"},"`+bID+`":{"name":"B"}}]}`)
	}
	b, e := json.Marshal(map[string]any{"json_paths": meta})
	if e != nil {
		t.Fatal(e)
	}
	put("metadata.json", string(b))
	return f
}

func TestReadManifest(t *testing.T) {
	f := fixture(t)
	s, e := Read(f, "revision")
	if e != nil {
		t.Fatal(e)
	}
	if len(s.Formats) != 4 || len(s.Profiles) != 2 || len(s.ScoreSets) != 4 || len(s.Groups) != 2 || len(s.QualitySizes) != 2 || len(s.Conflicts) != 2 {
		t.Fatalf("unexpected counts: %+v", s)
	}
	for _, p := range s.Profiles {
		if p.Category != "Anime" || p.Scores[aID] != 0 || p.Scores[bID] != 20 || p.Settings.Qualities[0].Name != "remux-1080p" || p.Settings.UpgradeUntil != "remux-1080p" || p.Settings.Language != "any" {
			t.Fatalf("profile: %+v", p)
		}
	}
	for _, g := range s.Groups {
		if !g.Default || !g.Formats[0].Required || !g.Formats[0].Default {
			t.Fatalf("group: %+v", g)
		}
	}
	for _, x := range s.Formats {
		b, e := x.Definition.ArrJSON(x.App)
		if e != nil {
			t.Fatal(e)
		}
		var a, c any
		_ = json.Unmarshal(b, &a)
		p := "a.json"
		if x.GuideID == bID {
			p = "b.json"
		}
		_ = json.Unmarshal(f[string(x.App)+"/custom/formats/"+p].Data, &c)
		if !equal(a, c) {
			t.Fatalf("roundtrip changed %s", x.GuideID)
		}
	}
	x, e := Read(f, "revision")
	if e != nil {
		t.Fatal(e)
	}
	a, _ := json.Marshal(s)
	b, _ := json.Marshal(x)
	if !bytes.Equal(a, b) {
		t.Fatal("nondeterministic snapshot")
	}
}
func equal(a, b any) bool { x, _ := json.Marshal(a); y, _ := json.Marshal(b); return bytes.Equal(x, y) }

func TestReadRejectsIncompleteOrUnsafe(t *testing.T) {
	for name, modify := range map[string]func(fstest.MapFS){
		"missing format": func(f fstest.MapFS) { delete(f, "sonarr/custom/formats/b.json") },
		"bad manifest path": func(f fstest.MapFS) {
			f["metadata.json"].Data = bytes.ReplaceAll(f["metadata.json"].Data, []byte("sonarr/custom/formats"), []byte("../formats"))
		},
		"symlink":  func(f fstest.MapFS) { f["sonarr/custom/formats/a.json"].Mode = fs.ModeSymlink },
		"oversize": func(f fstest.MapFS) { f["sonarr/custom/formats/a.json"].Data = make([]byte, maxFile+1) },
	} {
		t.Run(name, func(t *testing.T) {
			f := fixture(t)
			modify(f)
			if _, e := Read(f, "r"); e == nil {
				t.Fatal("accepted bad input")
			}
		})
	}
}

func TestReadZIP(t *testing.T) {
	for _, bad := range []string{"", "../escape", "repo/../escape", "other/extra.json", "repo/meta\\data.json", "repo/metadata.json"} {
		t.Run(bad, func(t *testing.T) {
			var buf bytes.Buffer
			w := zip.NewWriter(&buf)
			for p, b := range fixture(t) {
				f, e := w.Create("repo/" + p)
				if e != nil {
					t.Fatal(e)
				}
				if _, e = f.Write(b.Data); e != nil {
					t.Fatal(e)
				}
			}
			if bad != "" {
				f, e := w.Create(bad)
				if e != nil {
					t.Fatal(e)
				}
				_, _ = f.Write([]byte("{}"))
			}
			if e := w.Close(); e != nil {
				t.Fatal(e)
			}
			_, e := ReadZIP(bytes.NewReader(buf.Bytes()), int64(buf.Len()), "revision")
			if (e != nil) != (bad != "") {
				t.Fatalf("bad=%q: %v", bad, e)
			}
		})
	}
}

// The pinned complete upstream checkout is supplied externally (M5.8 will
// vendor the fixture). No network is used inside the unit test.
func TestPinnedTRaSH(t *testing.T) {
	root := os.Getenv("CURATOR_TRASH_FIXTURE")
	if root == "" {
		t.Skip("set CURATOR_TRASH_FIXTURE to a checkout of TRaSH revision b839273")
	}
	s, e := Read(os.DirFS(root), "b839273")
	if e != nil {
		t.Fatal(e)
	}
	if len(s.Formats) != 477 || len(s.Profiles) != 62 || len(s.Groups) != 78 || len(s.QualitySizes) != 6 || len(s.Conflicts) != 4 {
		t.Fatalf("unexpected pinned counts: formats=%d profiles=%d groups=%d sizes=%d conflicts=%d", len(s.Formats), len(s.Profiles), len(s.Groups), len(s.QualitySizes), len(s.Conflicts))
	}
	r := reader{fs: os.DirFS(root)}
	var m manifest
	if e = r.decode("metadata.json", &m); e != nil {
		t.Fatal(e)
	}
	for _, app := range customformat.Apps {
		byID := map[string]customformat.Definition{}
		for _, f := range s.Formats {
			if f.App == app {
				byID[f.GuideID] = f.Definition
				for _, c := range f.Definition.Conditions {
					if c.Type == customformat.TypeUnsupported {
						t.Fatalf("%s: unsupported condition %s: %s", f.GuideID, c.Name, c.Problem)
					}
				}
			}
		}
		paths, e := r.paths(m.Paths[app]["custom_formats"])
		if e != nil {
			t.Fatal(e)
		}
		if len(paths) != len(byID) {
			t.Fatalf("%s formats not one to one", app)
		}
		for _, p := range paths {
			b, e := r.read(p)
			if e != nil {
				t.Fatal(e)
			}
			var meta formatMeta
			if e = json.Unmarshal(b, &meta); e != nil {
				t.Fatal(e)
			}
			d, ok := byID[meta.ID]
			if !ok {
				t.Fatalf("missing format %s", meta.ID)
			}
			out, e := d.ArrJSON(app)
			if e != nil {
				t.Fatal(e)
			}
			var a, c any
			if e = json.Unmarshal(b, &a); e != nil {
				t.Fatal(e)
			}
			if e = json.Unmarshal(out, &c); e != nil {
				t.Fatal(e)
			}
			if !equal(a, c) {
				t.Fatalf("upstream format %s changed on roundtrip", p)
			}
		}
	}
	t.Logf("pinned: %d formats, %d profiles, %d score sets, %d groups, %d size sets, %d conflicts", len(s.Formats), len(s.Profiles), len(s.ScoreSets), len(s.Groups), len(s.QualitySizes), len(s.Conflicts))
}

func TestReadOmitsIdentifiedInvalidItems(t *testing.T) {
	for name, modify := range map[string]func(fstest.MapFS){
		"bad regex": func(f fstest.MapFS) {
			p := "sonarr/custom/formats/a.json"
			f[p].Data = bytes.ReplaceAll(f[p].Data, []byte(`"value":"x"`), []byte(`"value":"("`))
		},
		"unknown quality": func(f fstest.MapFS) {
			p := "sonarr/custom/profiles.json"
			f[p].Data = bytes.ReplaceAll(f[p].Data, []byte("WEBRip-1080p"), []byte("New-Quality"))
		},
		"malformed size": func(f fstest.MapFS) {
			p := "sonarr/custom/sizes.json"
			f[p].Data = bytes.ReplaceAll(f[p].Data, []byte(`"min":1`), []byte(`"min":"bad"`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := fixture(t)
			modify(f)
			s, e := Read(f, "r")
			if e != nil {
				t.Fatal(e)
			}
			if len(s.Problems) < 2 || len(s.Profiles) != 1 || len(s.Groups) != 1 {
				t.Fatalf("unexpected problems or dependent items: %+v", s)
			}
			for _, p := range s.Problems {
				if p.App != customformat.Sonarr || p.ItemID == "" || p.Kind == "" {
					t.Fatalf("unscoped problem: %+v", p)
				}
			}
			if name == "bad regex" {
				if len(s.Formats) != 3 || len(s.Conflicts) != 1 {
					t.Fatal("unusable format or conflict was imported")
				}
				for _, set := range s.ScoreSets {
					if set.App == customformat.Sonarr && set.Name == "default" && set.Scores[aID] != 10 {
						t.Fatal("score metadata lost")
					}
				}
				if s.Problems[0].Kind != guide.ItemFormat || s.Problems[0].ItemID != aID {
					t.Fatalf("wrong identity: %+v", s.Problems[0])
				}
			}
		})
	}
}
