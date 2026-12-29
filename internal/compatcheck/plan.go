package compatcheck

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/parser"
)

type Case struct {
	ID      string           `json:"id"`
	App     customformat.App `json:"app"`
	Name    string           `json:"name"`
	Sources []string         `json:"sources"`
}
type Format struct {
	ID     string              `json:"id"`
	App    customformat.App    `json:"app"`
	Name   string              `json:"name"`
	JSON   json.RawMessage     `json:"json"`
	Format customformat.Format `json:"-"`
}
type Plan struct {
	Formats  []Format       `json:"formats"`
	Cases    []Case         `json:"cases"`
	Excluded map[string]int `json:"excluded"`
}

type CorpusRow struct {
	Name   string           `json:"name"`
	App    customformat.App `json:"app"`
	Func   string           `json:"func"`
	Kind   string           `json:"kind"`
	Skip   string           `json:"skip"`
	Now    string           `json:"now"`
	Folder bool             `json:"folder"`
}

// BuildPlan assesses every importable guide format against the release-name
// corpus. Path/standalone helper calls are not comparable to the parse API;
// count them explicitly instead of silently dropping them.
func BuildPlan(corpus string, snapshots []guide.Snapshot) (Plan, error) {
	p := Plan{Excluded: map[string]int{}}
	for _, s := range snapshots {
		for _, f := range s.Formats {
			raw, err := f.Definition.ArrJSON(f.App)
			if err != nil {
				return p, fmt.Errorf("%s %s %s: %w", s.Guide, f.App, f.GuideID, err)
			}
			id := string(s.Guide) + "/" + string(f.App) + "/" + f.GuideID
			p.Formats = append(p.Formats, Format{ID: id, App: f.App, Name: f.Definition.Name, JSON: raw, Format: customformat.Format{App: f.App, Origin: s.Guide, GuideID: f.GuideID, Definition: f.Definition}})
		}
	}
	slices.SortFunc(p.Formats, func(a, b Format) int { return strings.Compare(a.ID, b.ID) })
	files, err := filepath.Glob(filepath.Join(corpus, "*.json"))
	if err != nil {
		return p, err
	}
	files = append(files, filepath.Join(filepath.Dir(corpus), "compat", "guide-releases.json"))
	cases := map[string]Case{}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			return p, err
		}
		var rows []CorpusRow
		if err := json.Unmarshal(b, &rows); err != nil {
			return p, fmt.Errorf("%s: %w", file, err)
		}
		base := filepath.Base(file)
		for i, row := range rows {
			if row.Skip != "" {
				p.Excluded["explicit skip"]++
				continue
			}
			if base == "provider-ids.json" {
				p.Excluded["provider ID helper"]++
				continue
			}
			if row.Func != "" && row.Func != "parse" || row.Folder || row.Kind != "" {
				p.Excluded["path or helper"]++
				continue
			}
			if row.Now != "" {
				p.Excluded["fixed-date helper"]++
				continue
			}
			if strings.TrimSpace(row.Name) == "" {
				p.Excluded["empty name"]++
				continue
			}
			if strings.ContainsRune(row.Name, 0) {
				p.Excluded["NUL cannot be transported as a release name"]++
				continue
			}
			app := row.App
			if strings.HasPrefix(base, "episode-") {
				app = customformat.Sonarr
			}
			if strings.HasPrefix(base, "movie-") {
				app = customformat.Radarr
			}
			if !app.Valid() {
				return p, fmt.Errorf("unknown app: %s:%d", base, i+1)
			}
			id := string(app) + "/" + digest([]byte(row.Name))
			c := cases[id]
			c.ID, c.Name, c.App = id, row.Name, app
			c.Sources = append(c.Sources, fmt.Sprintf("%s:%d", base, i+1))
			cases[id] = c
		}
	}
	for _, c := range cases {
		p.Cases = append(p.Cases, c)
	}
	slices.SortFunc(p.Cases, func(a, b Case) int { return strings.Compare(a.ID, b.ID) })
	if len(p.Cases) == 0 || len(p.Formats) == 0 {
		return p, fmt.Errorf("empty compatibility plan")
	}
	return p, nil
}

type Result struct {
	Parsed    bool     `json:"parsed"`
	Matches   []string `json:"matches"`
	Undecided []string `json:"undecided,omitempty"`
}

// Evaluate runs both the actual parser and every applicable matching rule.
// The capture date pins time-dependent parsing to the upstream run.
func Evaluate(p Plan, date time.Time, fixesOff bool) map[string]Result {
	off := customformat.FixesOff{}
	if fixesOff {
		for _, f := range customformat.Fixes() {
			off[f.ID] = true
		}
	}
	matchers := map[customformat.App][]*customformat.Matcher{}
	ids := map[customformat.App][]string{}
	for _, f := range p.Formats {
		matchers[f.App] = append(matchers[f.App], customformat.NewMatcher(f.Format, off))
		ids[f.App] = append(ids[f.App], f.ID)
	}
	out := map[string]Result{}
	for _, c := range p.Cases {
		r := Result{Matches: []string{}}
		kind := parser.TV
		if c.App == customformat.Radarr {
			kind = parser.Movies
		}
		parsed, err := parser.ParseAt(c.Name, kind, date)
		if err == nil {
			r.Parsed = true
			release := customformat.NewRelease(parsed)
			for i, m := range matchers[c.App] {
				switch m.Evaluate(release).Outcome {
				case customformat.Met:
					r.Matches = append(r.Matches, ids[c.App][i])
				case customformat.Undecided:
					r.Undecided = append(r.Undecided, ids[c.App][i])
				}
			}
		}
		out[c.ID] = r
	}
	return out
}

// PlanDigest binds the oracle to the precise release set and exported
// definitions. A changed corpus or format requires a fresh upstream run.
func PlanDigest(p Plan) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return digest(b), nil
}
