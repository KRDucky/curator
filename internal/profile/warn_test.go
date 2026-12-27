package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
)

// CURATOR_UPDATE_CORPUS=1 writes corpus.tsv again after testdata/parser changed.
func TestCorpusIsUpToDate(t *testing.T) {
	telling := regexp.MustCompile(`(?i)\d{3,4}[pi]\b|[xh][. ]?26[456]|hevc|\bav1\b|xvid|web|blu-?ray|\bbd|dvd|hdtv|remux`)
	files, err := filepath.Glob("../../testdata/parser/*-*.json")
	if err != nil || len(files) < 10 {
		t.Fatal(files, err)
	}
	var lines []string
	for _, f := range files {
		lib := "tv"
		switch base := filepath.Base(f); {
		case strings.HasPrefix(base, "episode-anime"):
			lib = "anime"
		case strings.HasPrefix(base, "movie-"):
			lib = "movies"
		case !strings.HasPrefix(base, "episode-"):
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var cases []struct{ Name, Func string }
		if err := json.Unmarshal(b, &cases); err != nil {
			t.Fatal(f, err)
		}
		for _, c := range cases {
			if telling.MatchString(c.Name) && !strings.ContainsAny(c.Name, "\t\r\n") {
				lines = append(lines, lib+"\t"+strings.TrimSpace(c.Name)+"\n")
			}
		}
	}
	slices.Sort(lines)
	want := strings.Join(slices.Compact(lines), "")
	if os.Getenv("CURATOR_UPDATE_CORPUS") != "" {
		if err := os.WriteFile("corpus.tsv", []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if corpusNames != want {
		t.Error("corpus.tsv is out of date; run this test with CURATOR_UPDATE_CORPUS=1")
	}
	for _, app := range customformat.Apps {
		if n := len(corpus()[app]); n < 200 {
			t.Errorf("only %d %s names parse", n, app)
		}
	}
}

func TestWarnings(t *testing.T) {
	x265 := titleFormat(customformat.TRaSH, "t", `[xh][ ._-]?265`)
	hevc := titleFormat(customformat.Dictionarry, "d", `\b[xh][ ._-]?265\b`)
	web := titleFormat(customformat.Dictionarry, "w", `web`)
	twin := titleFormat(customformat.TRaSH, "t2", `[xh][ ._-]?265\b`)
	p := profileWith(customformat.TRaSH, x265, hevc, web, twin)
	p.Scores[1].Guide, p.Scores[1].User = nil, ptr(800000)
	fs := byFormatID(x265, hevc, web, twin)
	similar := similarFormats(p, fs, nil)
	pairs := map[[2]uuid.UUID]bool{}
	for _, w := range similar {
		if w.Reason == "" || w.Kind != WarnSimilar {
			t.Errorf("%+v", w)
		}
		pairs[[2]uuid.UUID{w.Formats[0], w.Formats[1]}] = true
		pairs[[2]uuid.UUID{w.Formats[1], w.Formats[0]}] = true
	}
	if !pairs[[2]uuid.UUID{x265.ID, hevc.ID}] || pairs[[2]uuid.UUID{x265.ID, twin.ID}] || pairs[[2]uuid.UUID{x265.ID, web.ID}] {
		t.Errorf("wrong pairs: %+v", similar)
	}
	before := p.Clone()
	scale := scaleWarnings(p, fs)
	if len(scale) != 2 || !slices.ContainsFunc(scale, func(w Warning) bool {
		return w.Formats[0] == hevc.ID && strings.Contains(w.Reason, "800000") && strings.Contains(w.Reason, "10000")
	}) {
		t.Errorf("scale warnings: %+v", scale)
	}
	if !same(before, p) {
		t.Error("a warning changed the profile")
	}
	// Formats already in one overlap need no warning.
	p.Overlaps = []Overlap{{Formats: []uuid.UUID{x265.ID, hevc.ID}, Scoring: []uuid.UUID{x265.ID}, Basis: BasisSameConditions, Reason: "x"}}
	for _, w := range similarFormats(p, fs, nil) {
		if slices.Contains(w.Formats, x265.ID) && slices.Contains(w.Formats, hevc.ID) {
			t.Error("warned about a known overlap")
		}
	}
}
