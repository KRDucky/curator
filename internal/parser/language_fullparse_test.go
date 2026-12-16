package parser

// Full-parse check for the language corpus (testdata/parser/language*.json).
// Cases with "full_parse": true come from upstream tests that ran the name
// through the whole parser (Sonarr Parser.ParseTitle, Radarr
// ParseMovieTitle), so besides the language package's own check on the raw
// name, they must hold for ParseEpisode ("app": "sonarr") or ParseMovie
// ("app": "radarr"). The language package can't import this one (it would be
// a cycle), so the check lives here. Key meanings are documented in
// internal/parser/language/language_test.go; that test also rejects unknown
// keys, so this one only reads what it needs.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/KRDucky/curator/internal/parser/language"
)

type languageFullParseCase struct {
	Name      string   `json:"name"`
	App       string   `json:"app"`
	Kind      string   `json:"kind"`
	Languages []string `json:"languages"`
	Contains  []string `json:"contains"`
	First     string   `json:"first"`
	FullParse bool     `json:"full_parse"`
	Skip      string   `json:"skip"`
}

func TestLanguageCorpusFullParse(t *testing.T) {
	files, err := filepath.Glob("../../testdata/parser/language*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus files: %v", err)
	}
	ran := 0
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var cases []languageFullParseCase
		if err := json.Unmarshal(data, &cases); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for i, c := range cases {
			if !c.FullParse {
				continue
			}
			ran++
			t.Run(fmt.Sprintf("%s/%d %s", filepath.Base(file), i, c.Name), func(t *testing.T) {
				if c.Skip != "" {
					t.Skip(c.Skip)
				}
				if c.Kind != "" {
					t.Fatalf("full_parse applies to release names, not kind %q", c.Kind)
				}
				var got []language.Language
				switch c.App {
				case "sonarr":
					info, ok := ParseEpisode(c.Name)
					if !ok {
						t.Fatal("ParseEpisode: no parse")
					}
					got = info.Languages
				case "radarr":
					info, ok := ParseMovie(c.Name)
					if !ok {
						t.Fatal("ParseMovie: no parse")
					}
					got = info.Languages
				default:
					t.Fatalf(`app must be "sonarr" or "radarr", got %q`, c.App)
				}
				g := make([]string, len(got))
				for i, l := range got {
					g[i] = l.Key
				}
				if c.Languages != nil {
					want, gs := slices.Clone(c.Languages), slices.Clone(g)
					slices.Sort(want)
					slices.Sort(gs)
					if !slices.Equal(gs, want) {
						t.Errorf("languages = %v, want %v", g, c.Languages)
					}
				}
				for _, k := range c.Contains {
					if !slices.Contains(g, k) {
						t.Errorf("languages = %v, want it to contain %q", g, k)
					}
				}
				if c.First != "" && (len(g) == 0 || g[0] != c.First) {
					t.Errorf("first language of %v, want %q", g, c.First)
				}
			})
		}
	}
	if ran == 0 {
		t.Fatal("no full_parse cases found")
	}
}
