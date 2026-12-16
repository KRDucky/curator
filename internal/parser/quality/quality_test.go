package quality

// Corpus: ../../../testdata/parser/quality*.json, an array of cases in the
// format of testdata/parser/README.md. Keys this test reads:
//
//	name                  release name or file name (required)
//	from                  "sonarr:<Fixture>", "radarr:<Fixture>" or "curator" (required)
//	app                   "sonarr" runs ParseSeries, "radarr" runs ParseMovie (required)
//	quality               expected Curator quality key ("webdl-1080p")
//	source                expected Quality.Source name ("television", "web")
//	resolution            expected resolution as the app records it:
//	                      Quality.Resolution for sonarr, Quality.RadarrResolution for radarr
//	modifier              expected Quality.Modifier name ("remux", "brdisk")
//	version, real, repack expected Revision.Version, Revision.Real, Revision.IsRepack
//	source_detection      expected SourceDetectionSource ("name", "extension", "unknown")
//	resolution_detection  expected ResolutionDetectionSource
//	upstream, why         for "curator" cases that differ from upstream: what the
//	                      app returns (from the oracle) and why Curator differs
//	skip                  reason; the case is kept but not run
//
// An absent key is not checked. Unknown keys fail the test.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type corpusCase struct {
	Name                string          `json:"name"`
	From                string          `json:"from"`
	App                 string          `json:"app"`
	Quality             *string         `json:"quality"`
	Source              *string         `json:"source"`
	Resolution          *int            `json:"resolution"`
	Modifier            *string         `json:"modifier"`
	Version             *int            `json:"version"`
	Real                *int            `json:"real"`
	Repack              *bool           `json:"repack"`
	SourceDetection     *string         `json:"source_detection"`
	ResolutionDetection *string         `json:"resolution_detection"`
	Upstream            json.RawMessage `json:"upstream"`
	Why                 string          `json:"why"`
	Skip                string          `json:"skip"`
}

func loadCorpus(t *testing.T) map[string][]corpusCase {
	t.Helper()
	files, err := filepath.Glob("../../../testdata/parser/quality*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus files: %v", err)
	}
	out := map[string][]corpusCase{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		var cases []corpusCase
		if err := dec.Decode(&cases); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out[filepath.Base(f)] = cases
	}
	return out
}

func TestCorpus(t *testing.T) {
	for file, cases := range loadCorpus(t) {
		t.Run(file, func(t *testing.T) {
			for i, c := range cases {
				t.Run(fmt.Sprintf("%d_%s", i, c.Name), func(t *testing.T) {
					checkCase(t, c)
				})
			}
		})
	}
}

func checkCase(t *testing.T, c corpusCase) {
	switch {
	case c.From == "curator":
		if (len(c.Upstream) > 0) != (c.Why != "") {
			t.Fatalf("curator case needs upstream and why together")
		}
	case strings.HasPrefix(c.From, "sonarr:"), strings.HasPrefix(c.From, "radarr:"):
		if len(c.Upstream) > 0 || c.Why != "" {
			t.Fatalf("ported case must not carry upstream/why")
		}
	default:
		t.Fatalf("bad from %q", c.From)
	}
	if c.Skip != "" {
		t.Skip(c.Skip)
	}

	var got Model
	var res int
	switch c.App {
	case "sonarr":
		got = ParseSeries(c.Name)
		res = got.Quality.Resolution
	case "radarr":
		got = ParseMovie(c.Name)
		res = got.Quality.RadarrResolution
	default:
		t.Fatalf("bad app %q", c.App)
	}

	if c.Quality != nil {
		if _, ok := ByKey(*c.Quality); !ok {
			t.Fatalf("corpus names unknown quality %q", *c.Quality)
		}
		if got.Quality.Key != *c.Quality {
			t.Errorf("quality = %s, want %s", got.Quality.Key, *c.Quality)
		}
	}
	if c.Source != nil && got.Quality.Source.String() != *c.Source {
		t.Errorf("source = %s, want %s (quality %s)", got.Quality.Source, *c.Source, got.Quality.Key)
	}
	if c.Resolution != nil && res != *c.Resolution {
		t.Errorf("resolution = %d, want %d (quality %s)", res, *c.Resolution, got.Quality.Key)
	}
	if c.Modifier != nil && got.Quality.Modifier.String() != *c.Modifier {
		t.Errorf("modifier = %s, want %s (quality %s)", got.Quality.Modifier, *c.Modifier, got.Quality.Key)
	}
	if c.Version != nil && got.Revision.Version != *c.Version {
		t.Errorf("version = %d, want %d", got.Revision.Version, *c.Version)
	}
	if c.Real != nil && got.Revision.Real != *c.Real {
		t.Errorf("real = %d, want %d", got.Revision.Real, *c.Real)
	}
	if c.Repack != nil && got.Revision.IsRepack != *c.Repack {
		t.Errorf("repack = %v, want %v", got.Revision.IsRepack, *c.Repack)
	}
	if c.SourceDetection != nil && got.SourceDetectionSource.String() != *c.SourceDetection {
		t.Errorf("source detection = %s, want %s", got.SourceDetectionSource, *c.SourceDetection)
	}
	if c.ResolutionDetection != nil && got.ResolutionDetectionSource.String() != *c.ResolutionDetection {
		t.Errorf("resolution detection = %s, want %s", got.ResolutionDetectionSource, *c.ResolutionDetection)
	}
}

func TestQualityList(t *testing.T) {
	seenKey := map[string]bool{}
	for _, q := range All() {
		if seenKey[q.Key] {
			t.Errorf("duplicate key %s", q.Key)
		}
		seenKey[q.Key] = true
		if q.Key != strings.ToLower(q.Key) {
			t.Errorf("key %s not lower-case", q.Key)
		}
		if !q.InSonarr() && !q.InRadarr() {
			t.Errorf("%s in neither app", q.Key)
		}
		if q.InSonarr() {
			if got, ok := BySonarrID(q.SonarrID); !ok || got.Key != q.Key {
				t.Errorf("BySonarrID(%d) = %s", q.SonarrID, got.Key)
			}
			if _, ok := q.SonarrSource(); !ok {
				t.Errorf("%s: Sonarr quality without Sonarr source", q.Key)
			}
		}
		if q.InRadarr() {
			if got, ok := ByRadarrID(q.RadarrID); !ok || got.Key != q.Key {
				t.Errorf("ByRadarrID(%d) = %s", q.RadarrID, got.Key)
			}
		}
	}
	// The clash that motivates Curator keys.
	if q, _ := BySonarrID(20); q.Key != KeyRemux1080p {
		t.Errorf("Sonarr 20 = %s", q.Key)
	}
	if q, _ := ByRadarrID(20); q.Key != KeyBluray480p {
		t.Errorf("Radarr 20 = %s", q.Key)
	}
	if len(bySonarrID) != 22 || len(byRadarrID) != 30 {
		t.Errorf("Sonarr has 22 qualities, Radarr 30; got %d, %d", len(bySonarrID), len(byRadarrID))
	}
	for _, k := range append(append([]string{}, sonarrOrder...), radarrOrder...) {
		if _, ok := ByKey(k); !ok {
			t.Errorf("order lists unknown key %s", k)
		}
	}
	if _, ok := ByKey("nope"); ok {
		t.Error("ByKey(nope) found something")
	}
}

func TestAppValues(t *testing.T) {
	// Sonarr QualitySource: Unknown, Television, TelevisionRaw, Web, WebRip, DVD, Bluray, BlurayRaw.
	sonarr := map[string]int{
		KeyUnknown: 0, KeySDTV: 1, KeyHDTV1080p: 1, KeyRawHD: 2, KeyWEBDL720p: 3,
		KeyWEBRip1080p: 4, KeyDVD: 5, KeyBluray1080p: 6, KeyRemux2160p: 7,
	}
	for k, want := range sonarr {
		q, _ := ByKey(k)
		if got, ok := q.SonarrSource(); !ok || got != want {
			t.Errorf("%s SonarrSource = %d %v, want %d", k, got, ok, want)
		}
		s, m, ok := SourceFromSonarr(want)
		if !ok || s != q.Source || (m != q.Modifier && (want == 2 || want == 7)) {
			t.Errorf("SourceFromSonarr(%d) = %s %s", want, s, m)
		}
	}
	if _, ok := mustKey(KeyCam).SonarrSource(); ok {
		t.Error("cam has a Sonarr source")
	}
	// Radarr QualitySource: UNKNOWN, CAM, TELESYNC, TELECINE, WORKPRINT, DVD, TV, WEBDL, WEBRIP, BLURAY.
	radarr := map[string]int{
		KeyUnknown: 0, KeyCam: 1, KeyTelesync: 2, KeyTelecine: 3, KeyWorkprint: 4, KeyDVDR: 5,
		KeyRawHD: 6, KeyWEBDL480p: 7, KeyWEBRip720p: 8, KeyBRDisk: 9,
	}
	for k, want := range radarr {
		q, _ := ByKey(k)
		if got := q.RadarrSource(); got != want {
			t.Errorf("%s RadarrSource = %d, want %d", k, got, want)
		}
		if s, ok := SourceFromRadarr(want); !ok || s != q.Source {
			t.Errorf("SourceFromRadarr(%d) = %s", want, s)
		}
	}
	// Radarr Modifier: NONE, REGIONAL, SCREENER, RAWHD, BRDISK, REMUX.
	mods := map[string]int{KeySDTV: 0, KeyRegional: 1, KeyDVDSCR: 2, KeyRawHD: 3, KeyBRDisk: 4, KeyRemux1080p: 5, KeyDVDR: 5}
	for k, want := range mods {
		q, _ := ByKey(k)
		if got := q.RadarrModifier(); got != want {
			t.Errorf("%s RadarrModifier = %d, want %d", k, got, want)
		}
		if m, ok := ModifierFromRadarr(want); !ok || m != q.Modifier {
			t.Errorf("ModifierFromRadarr(%d) = %s", want, m)
		}
	}
	for _, n := range sourceNames {
		if s, ok := ParseSource(n); !ok || s.String() != n {
			t.Errorf("ParseSource(%s)", n)
		}
	}
	for _, n := range modifierNames {
		if m, ok := ParseModifier(n); !ok || m.String() != n {
			t.Errorf("ParseModifier(%s)", n)
		}
	}
}

func TestEmptyAndHostile(t *testing.T) {
	for _, name := range []string{"", "   ", "\x00", "a\x00.mkv", strings.Repeat("BluRay.", 2000) + "1080p", "٣v٣ x"} {
		for _, f := range []func(string) Model{ParseSeries, ParseMovie} {
			m := f(name)
			if m.Revision.Version < 1 {
				t.Errorf("%q: version %d", name, m.Revision.Version)
			}
		}
	}
	if m := ParseSeries(""); m.Quality.Key != KeyUnknown || m.Revision.Version != 1 {
		t.Errorf("empty = %v", m)
	}
}

func TestRevision(t *testing.T) {
	a, b := Revision{Version: 2}, Revision{Version: 1, Real: 1}
	if a.Compare(b) != -1 || b.Compare(a) != 1 || a.Compare(a) != 0 {
		t.Error("Compare")
	}
	if b.String() != "v1 Real:1" || a.String() != "v2" {
		t.Error("String")
	}
	if !a.Equal(Revision{Version: 2, IsRepack: true}) {
		t.Error("Equal ignores IsRepack")
	}
}

// Names over rx.MaxNameLength are Unknown without being read (some patterns
// slow down on long crafted names: "2010." repeated took over 50 ms at 4000
// characters).
func TestLongNamesAreUnknown(t *testing.T) {
	name := "Movie.Title.2010.1080p.BluRay.x264-GRP"
	long := strings.Repeat("2010.", 800) + name
	for fn, parse := range map[string]func(string) Model{
		"ParseSeries": ParseSeries, "ParseSeriesName": ParseSeriesName,
		"ParseMovie": ParseMovie, "ParseMovieName": ParseMovieName,
	} {
		if q := parse(name).Quality.Key; q == KeyUnknown {
			t.Errorf("%s control: unknown", fn)
		}
		if q := parse(long).Quality.Key; q != KeyUnknown {
			t.Errorf("%s on a long name = %q, want unknown", fn, q)
		}
	}
}
