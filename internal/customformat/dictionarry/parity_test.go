package dictionarry

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

// Compare every persisted PCD table (excluding wall-clock timestamps) with
// Node's own SQLite engine, independently replaying the same pinned files.
func TestPinnedReplayParity(t *testing.T) {
	schema, db := os.Getenv("CURATOR_DICTIONARRY_SCHEMA"), os.Getenv("CURATOR_DICTIONARRY_DATABASE")
	if schema == "" || db == "" {
		t.Skip("set pinned schema and database paths")
	}
	node, e := exec.LookPath("node")
	if e != nil {
		t.Skip("Node SQLite oracle unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_, e = readWithReplay(ctx, os.DirFS(schema), os.DirFS(db), "7f8638a", func(ctx context.Context, c *sql.Conn, s guide.Snapshot) error {
		args := []string{"testdata/profilarr-replay.mjs", schema, db}
		profilarr := os.Getenv("CURATOR_PROFILARR_SOURCE")
		if profilarr == "" {
			profilarr = filepath.Join(filepath.Dir(db), "profilarr")
		}
		if _, err := os.Stat(filepath.Join(profilarr, "src/lib/server/sync/customFormats/transformer.ts")); err == nil {
			args = append(args, profilarr)
		}
		cmd := exec.CommandContext(ctx, node, args...)
		out, e := cmd.Output()
		if e != nil {
			return fmt.Errorf("oracle: %w", e)
		}
		var result struct {
			Tables   map[string][]map[string]any `json:"tables"`
			Formats  map[string]json.RawMessage  `json:"formats"`
			Profiles map[string]json.RawMessage  `json:"profiles"`
		}
		if e = json.Unmarshal(out, &result); e != nil {
			return e
		}
		want := result.Tables
		got := map[string][]map[string]any{}
		r := reader{ctx: ctx, conn: c}
		var tables []string
		if e = r.rows("SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name", func(rows *sql.Rows) error {
			var n string
			if e := rows.Scan(&n); e != nil {
				return e
			}
			tables = append(tables, n)
			return nil
		}); e != nil {
			return e
		}
		for _, table := range tables {
			got[table] = []map[string]any{}
			e = r.rows(`SELECT * FROM "`+strings.ReplaceAll(table, `"`, `""`)+`"`, func(rows *sql.Rows) error {
				names, e := rows.Columns()
				if e != nil {
					return e
				}
				v := make([]any, len(names))
				dest := make([]any, len(v))
				for i := range dest {
					dest[i] = &v[i]
				}
				if e = rows.Scan(dest...); e != nil {
					return e
				}
				row := map[string]any{}
				for i, n := range names {
					if n != "created_at" && n != "updated_at" {
						row[n] = v[i]
					}
				}
				got[table] = append(got[table], row)
				return nil
			})
			if e != nil {
				return e
			}
		}
		// Marshal/unmarshal normalizes SQLite's integer types; sort canonical JSON
		// rows so differences in table scan order are not false mismatches.
		canon := func(rows []map[string]any) []string {
			out := []string{}
			for _, row := range rows {
				b, _ := json.Marshal(row)
				out = append(out, string(b))
			}
			slices.Sort(out)
			return out
		}
		if len(got) != len(want) {
			return fmt.Errorf("table count: got %d want %d", len(got), len(want))
		}
		n := 0
		for table, rows := range got {
			other, ok := want[table]
			if !ok || !reflect.DeepEqual(canon(rows), canon(other)) {
				return fmt.Errorf("table %s mismatch (%d vs %d rows)", table, len(rows), len(other))
			}
			n += len(rows)
		}
		t.Logf("independent Node SQLite parity: %d tables, %d rows", len(got), n)
		// The compatibility plan's name-only corpus is a projection of
		// every pinned test_releases row, not a hand-picked sample.
		type releaseName struct {
			Name string           `json:"name"`
			App  customformat.App `json:"app"`
		}
		var projected []releaseName
		data, e := os.ReadFile("../../../testdata/compat/guide-releases.json")
		if e != nil {
			return e
		}
		if e = json.Unmarshal(data, &projected); e != nil {
			return e
		}
		var replayed []releaseName
		e = r.rows("SELECT title, entity_type FROM test_releases ORDER BY id", func(rows *sql.Rows) error {
			var title, typ string
			if e := rows.Scan(&title, &typ); e != nil {
				return e
			}
			app := customformat.Sonarr
			if typ == "movie" {
				app = customformat.Radarr
			}
			replayed = append(replayed, releaseName{title, app})
			return nil
		})
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(projected, replayed) {
			return fmt.Errorf("compatibility corpus does not match pinned database replay")
		}
		t.Logf("compatibility corpus: all %d release names verified against replay", len(replayed))
		if len(result.Formats) > 0 {
			for _, f := range s.Formats {
				raw, ok := result.Formats[string(f.App)+":"+f.GuideID]
				if !ok {
					return fmt.Errorf("missing Profilarr format %s %s", f.App, f.GuideID)
				}
				expected, e := customformat.ParseArr(f.App, raw)
				if e != nil {
					return e
				}
				if expected.IncludeWhenRenaming != f.Definition.IncludeWhenRenaming {
					return fmt.Errorf("rename flag mismatch for %s", f.GuideID)
				}
				normalize := func(in []customformat.Condition) []customformat.Condition {
					out := slices.Clone(in)
					for i := range out {
						out[i].Raw = nil
					}
					slices.SortFunc(out, func(a, b customformat.Condition) int { return strings.Compare(a.Name, b.Name) })
					return out
				}
				if !reflect.DeepEqual(normalize(expected.Conditions), normalize(f.Definition.Conditions)) {
					return fmt.Errorf("Profilarr transformed format differs for %s %s: want %+v got %+v", f.App, f.GuideID, normalize(expected.Conditions), normalize(f.Definition.Conditions))
				}
			}
			t.Logf("actual Profilarr custom format transformer parity: %d formats", len(s.Formats))
			for _, p := range s.Profiles {
				if e := compareProfile(p, result.Profiles[string(p.App)+":"+p.GuideID]); e != nil {
					return e
				}
			}
			t.Logf("actual Profilarr quality profile transformer parity: %d profiles", len(s.Profiles))
		} else {
			t.Log("Profilarr checkout not available: only SQLite replay parity checked")
		}
		return runGuideCases(t, r, s)
	})
	if e != nil {
		t.Fatal(e)
	}
}

// Exercise every upstream custom-format test using the same Curator parser
// and matcher used for releases. Some tests require parser/ARR-specific
// metadata or intentionally differ under Curator fixes; enumerate rather
// than pretend they all pass. A later corpus gate can classify differences.
func runGuideCases(t *testing.T, r reader, s guide.Snapshot) error {
	type key struct {
		app  customformat.App
		name string
	}
	formats := map[key]*customformat.Matcher{}
	for _, f := range s.Formats {
		formats[key{f.App, f.GuideID}] = customformat.NewMatcher(customformat.Format{App: f.App, Origin: customformat.Dictionarry, GuideID: f.GuideID, Definition: f.Definition}, nil)
	}
	passed, failed, unavailable, parseFailed := 0, 0, 0, 0
	e := r.rows("SELECT custom_format_name,title,type,should_match FROM custom_format_tests ORDER BY id", func(rows *sql.Rows) error {
		var name, title, typ string
		var expect int
		if e := rows.Scan(&name, &title, &typ, &expect); e != nil {
			return e
		}
		app, kind := customformat.Sonarr, parser.TV
		if typ == "movie" {
			app, kind = customformat.Radarr, parser.Movies
		}
		m := formats[key{app, name}]
		if m == nil {
			unavailable++
			return nil
		}
		p, e := parser.Parse(title, kind)
		if e != nil {
			parseFailed++
			return nil
		}
		result := m.Evaluate(customformat.NewRelease(p))
		if (result.Outcome == customformat.Met) == (expect == 1) && result.Outcome != customformat.Undecided {
			passed++
		} else {
			failed++
			if failed <= 15 {
				t.Logf("guide test differs: %s %q expected %d got %s (%s)", app, name, expect, result.Outcome, title)
			}
		}
		return nil
	})
	t.Logf("guide-supplied tests: %d passed, %d differed, %d unavailable format, %d unparsed", passed, failed, unavailable, parseFailed)
	if e != nil {
		return e
	}
	// This pinned guide has no assertions in custom_format_tests; its
	// actual published corpus is test_releases. Run every entry with the
	// guide's size, flags and language evidence. The corpus has no expected
	// match/score values, so do not report it as an assertion match.
	tested, unparsed, evaluations, undecided := 0, 0, 0, 0
	e = r.rows(`SELECT tr.title,tr.entity_type,tr.size_bytes,tr.languages,tr.flags,te.year
 FROM test_releases tr JOIN test_entities te ON te.type=tr.entity_type AND te.tmdb_id=tr.entity_tmdb_id ORDER BY tr.id`, func(rows *sql.Rows) error {
		var title, typ, langs, flags string
		var size, year sql.NullInt64
		if e := rows.Scan(&title, &typ, &size, &langs, &flags, &year); e != nil {
			return e
		}
		app, kind := customformat.Sonarr, parser.TV
		if typ == "movie" {
			app, kind = customformat.Radarr, parser.Movies
		}
		p, e := parser.Parse(title, kind)
		if e != nil {
			unparsed++
			return nil
		}
		tested++
		release := customformat.NewRelease(p)
		release.Size = size.Int64
		release.TitleYear = int(year.Int64)
		var names, flagNames []string
		if e = json.Unmarshal([]byte(langs), &names); e != nil {
			return e
		}
		if e = json.Unmarshal([]byte(flags), &flagNames); e != nil {
			return e
		}
		if len(names) > 0 {
			release.Languages = nil
		}
		for _, n := range names {
			if l, ok := language.ByName(n); ok {
				release.Languages = append(release.Languages, l)
			}
		}
		for _, n := range flagNames {
			release.Flags = append(release.Flags, customformat.Flag(normalized(n)))
		}
		for k, m := range formats {
			if k.app != app {
				continue
			}
			if e := r.ctx.Err(); e != nil {
				return e
			}
			result := m.Evaluate(release)
			evaluations++
			if result.Outcome == customformat.Undecided {
				undecided++
			}
			if e := result.Validate(); e != nil {
				return fmt.Errorf("corpus format %q: %w", k.name, e)
			}
		}
		return nil
	})
	t.Logf("guide release corpus: %d parsed, %d unparsed, %d format evaluations, %d undecided (no upstream expected scores)", tested, unparsed, evaluations, undecided)
	if e != nil {
		return e
	}
	if tested == 0 && passed+failed == 0 {
		return fmt.Errorf("no guide test data exercised")
	}
	return nil
}

// Profilarr's Arr payload lists quality items worst-first; Curator's
// contract is best-first. Disabled unused qualities have no ranking effect.
func compareProfile(p guide.Profile, raw json.RawMessage) error {
	type item struct {
		ID      int
		Name    string
		Allowed bool
		Quality struct {
			ID   int
			Name string
		}
		Items []struct {
			Quality struct {
				ID   int
				Name string
			}
		}
	}
	var want struct {
		Items                                                            []item
		UpgradeAllowed                                                   bool
		Cutoff, MinFormatScore, CutoffFormatScore, MinUpgradeFormatScore int
		Language                                                         *struct {
			ID   int
			Name string
		}
		FormatItems []struct {
			Name  string
			Score int
		}
	}
	if e := json.Unmarshal(raw, &want); e != nil {
		return e
	}
	settings := p.Settings
	fail := func(what string) error { return fmt.Errorf("Profilarr profile %s %s differs: %s", p.App, p.Name, what) }
	if settings.UpgradesAllowed != want.UpgradeAllowed || settings.MinScore != want.MinFormatScore || settings.UpgradeUntilScore != want.CutoffFormatScore || settings.MinUpgradeScore != want.MinUpgradeFormatScore {
		return fail("upgrade or score limits")
	}
	if want.Language != nil {
		l, ok := language.ByRadarrID(want.Language.ID)
		if !ok || l.Key != settings.Language {
			return fail("language")
		}
	}
	key := func(id int) string {
		var q quality.Quality
		var ok bool
		if p.App == customformat.Sonarr {
			q, ok = quality.BySonarrID(id)
		} else {
			q, ok = quality.ByRadarrID(id)
		}
		if !ok {
			return ""
		}
		return q.Key
	}
	var expected, actual []profile.QualityItem
	cutoff := ""
	all := map[string]bool{}
	for i := len(want.Items) - 1; i >= 0; i-- {
		it := want.Items[i]
		q := profile.QualityItem{Name: it.Name, Allowed: it.Allowed}
		id := it.ID
		if len(it.Items) > 0 {
			for j := len(it.Items) - 1; j >= 0; j-- {
				q.Qualities = append(q.Qualities, key(it.Items[j].Quality.ID))
			}
		} else {
			id = it.Quality.ID
			q.Name = key(id)
			q.Qualities = []string{q.Name}
		}
		if id == want.Cutoff {
			cutoff = q.Name
		}
		for _, k := range q.Qualities {
			all[k] = true
		}
		if q.Allowed {
			expected = append(expected, q)
		}
	}
	for _, q := range settings.Qualities {
		for _, k := range q.Qualities {
			if !all[k] {
				return fail("quality membership")
			}
			delete(all, k)
		}
		if q.Allowed {
			actual = append(actual, q)
		}
	}
	if len(all) != 0 || !reflect.DeepEqual(expected, actual) {
		return fail(fmt.Sprintf("quality ordering: want %+v got %+v", expected, actual))
	}
	if settings.UpgradesAllowed && cutoff != settings.UpgradeUntil {
		return fail("cutoff")
	}
	scores := map[string]int{}
	for _, v := range want.FormatItems {
		scores[v.Name] = v.Score
		if p.Scores[v.Name] != v.Score {
			return fail("score for " + v.Name)
		}
	}
	for n, v := range p.Scores {
		if s, ok := scores[n]; !ok || s != v {
			return fail("extra score for " + n)
		}
	}
	return nil
}
