package guide

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/profile"
)

func snapshot() Snapshot {
	format := func(app customformat.App, id string) Format {
		return Format{App: app, GuideID: id, Definition: customformat.Definition{Name: "F " + id,
			Conditions: []customformat.Condition{{Name: "c", Type: customformat.TypeReleaseTitle, Pattern: "x"}}}}
	}
	return Snapshot{
		Guide: customformat.TRaSH, Revision: "b839273",
		Formats:   []Format{format(customformat.Radarr, "a"), format(customformat.Radarr, "b"), format(customformat.Sonarr, "a")},
		ScoreSets: []ScoreSet{{App: customformat.Radarr, Name: "default", Scores: map[string]int{"a": -10000}}},
		Profiles: []Profile{{App: customformat.Radarr, GuideID: "p", Name: "HD", ScoreSet: "default", Scores: map[string]int{"a": -10000, "b": 0},
			Settings: profile.Settings{Qualities: []profile.QualityItem{{Name: "webdl-1080p", Qualities: []string{"webdl-1080p"}, Allowed: true}}, UpgradesAllowed: true, UpgradeUntil: "webdl-1080p", Language: "original"}}},
		Groups:       []Group{{App: customformat.Radarr, GuideID: "g", Name: "HDR", Formats: []GroupFormat{{GuideID: "a", Required: true}}, Profiles: []string{"p"}}},
		Conflicts:    []Conflict{{App: customformat.Radarr, Formats: []string{"a", "b"}}},
		QualitySizes: []QualitySizes{{App: customformat.Radarr, GuideID: "movie", Name: "movie", Sizes: []QualitySize{{Quality: "webdl-1080p", Min: 12.5, Preferred: 1999, Max: 2000}}}},
		Problems:     []Problem{{App: customformat.Radarr, Item: "quality HDTV-480p", Reason: "Radarr has no such quality"}},
	}
}

func TestSnapshotValidate(t *testing.T) {
	if err := snapshot().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		change func(*Snapshot)
		want   string
	}{
		"the user isn't a guide":        {func(s *Snapshot) { s.Guide = customformat.User }, "guide"},
		"no revision":                   {func(s *Snapshot) { s.Revision = "" }, "revision"},
		"format twice":                  {func(s *Snapshot) { s.Formats[1].GuideID = "a" }, "twice"},
		"format without ID":             {func(s *Snapshot) { s.Formats[0].GuideID = "" }, "guide ID"},
		"format without conditions":     {func(s *Snapshot) { s.Formats[0].Definition.Conditions = nil }, "conditions"},
		"renamed from a current format": {func(s *Snapshot) { s.Formats[0].RenamedFrom = []string{"b"} }, "still"},
		"empty old name":                {func(s *Snapshot) { s.Formats[0].RenamedFrom = []string{""} }, "empty"},
		"old name given twice":          {func(s *Snapshot) { s.Formats[0].RenamedFrom = []string{"o", "o"} }, "twice"},
		"two formats from one": {func(s *Snapshot) {
			s.Formats[0].RenamedFrom, s.Formats[1].RenamedFrom = []string{"o"}, []string{"n", "o"}
		}, "both"},
		"two profiles from one": {func(s *Snapshot) {
			p := s.Profiles[0]
			p.GuideID, p.RenamedFrom = "p2", []string{"o"}
			s.Profiles[0].RenamedFrom = []string{"o"}
			s.Profiles = append(s.Profiles, p)
		}, "both"},
		"score for a missing format": {func(s *Snapshot) { s.ScoreSets[0].Scores["z"] = 1 }, `"z"`},
		"score for the other app's": {func(s *Snapshot) {
			s.ScoreSets[0].App = customformat.Sonarr
			s.ScoreSets[0].Scores = map[string]int{"b": 1}
		}, `"b"`},
		"profile with a missing format": {func(s *Snapshot) { s.Profiles[0].Scores["z"] = 1 }, `"z"`},
		"profile with a missing set":    {func(s *Snapshot) { s.Profiles[0].ScoreSet = "x" }, "score set"},
		"profile settings":              {func(s *Snapshot) { s.Profiles[0].Settings.UpgradeUntil = "x" }, "upgrade until"},
		"group with a missing format":   {func(s *Snapshot) { s.Groups[0].Formats[0].GuideID = "z" }, `"z"`},
		"group with a missing profile":  {func(s *Snapshot) { s.Groups[0].Profiles[0] = "z" }, `"z"`},
		"conflict of one":               {func(s *Snapshot) { s.Conflicts[0].Formats = []string{"a"} }, "two"},
		"conflict given twice": {func(s *Snapshot) {
			s.Conflicts = append(s.Conflicts, Conflict{App: customformat.Radarr, Formats: []string{"b", "a"}})
		}, "twice"},
		"conflict with itself": {func(s *Snapshot) { s.Conflicts[0].Formats = []string{"a", "a"} }, "twice"},
		"condition the app lacks": {func(s *Snapshot) {
			s.Formats[2].Definition.Conditions = []customformat.Condition{{Name: "e", Type: customformat.TypeEdition, Pattern: "x"}}
		}, "Sonarr has no"},
		"conflict with a missing one":          {func(s *Snapshot) { s.Conflicts[0].Formats[0] = "z" }, `"z"`},
		"size of an unknown quality":           {func(s *Snapshot) { s.QualitySizes[0].Sizes[0].Quality = "x" }, "quality"},
		"preferred size too big":               {func(s *Snapshot) { s.QualitySizes[0].Sizes[0].Preferred = 2000.5 }, "preferred"},
		"preferred size too small":             {func(s *Snapshot) { s.QualitySizes[0].Sizes[0].Preferred = 12 }, "preferred"},
		"preferred size too small, no maximum": {func(s *Snapshot) { s.QualitySizes[0].Sizes[0].Preferred, s.QualitySizes[0].Sizes[0].Max = 12, 0 }, "preferred"},
		"size limits crossed":                  {func(s *Snapshot) { s.QualitySizes[0].Sizes[0].Max = 1 }, "maximum"},
		"problem without a reason":             {func(s *Snapshot) { s.Problems[0].Reason = "" }, "reason"},
	} {
		s := snapshot()
		tc.change(&s)
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error mentioning %q", name, err, tc.want)
		}
	}
}

// The limits themselves are allowed, and a maximum of 0 is no limit, as in
// all of Dictionarry's tables.
func TestSnapshotPreferredSize(t *testing.T) {
	for _, z := range []QualitySize{{Min: 5, Preferred: 5, Max: 9}, {Min: 5, Preferred: 9, Max: 9}, {Preferred: 1990}, {}} {
		s := snapshot()
		z.Quality = "webdl-1080p"
		s.QualitySizes[0].Sizes[0] = z
		if err := s.Validate(); err != nil {
			t.Errorf("%+v: %v", z, err)
		}
	}
}

// The same old name is fine for the other app, and for another kind of item.
func TestSnapshotSharedOldNames(t *testing.T) {
	s := snapshot()
	s.Formats[0].RenamedFrom = []string{"o", "older"} // Radarr
	s.Formats[2].RenamedFrom = []string{"o"}          // Sonarr
	s.Profiles[0].RenamedFrom = []string{"o"}
	if err := s.Validate(); err != nil {
		t.Error(err)
	}
}

func TestSourceStored(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	s := snapshot()
	now := time.Now().Truncate(time.Microsecond)
	in := Source{Guide: s.Guide, Revision: s.Revision, Snapshot: &s, FetchedAt: &now, CheckedAt: &now, CheckError: "timed out"}
	if _, err := d.Bun.NewInsert().Model(&in).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	var out Source
	if err := d.Bun.NewSelect().Model(&out).Where("guide = ?", customformat.TRaSH).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.Snapshot, &s) || out.CheckError != "timed out" || !out.FetchedAt.Equal(now) {
		t.Errorf("came back as %+v", out)
	}
	// Never read yet, and a revision without its content.
	if _, err := d.Bun.NewInsert().Model(&Source{Guide: customformat.Dictionarry}).Exec(ctx); err != nil {
		t.Error(err)
	}
	if _, err := d.Bun.NewUpdate().Model((*Source)(nil)).Set("revision = 'x'").Where("guide = 'dictionarry'").Exec(ctx); err == nil {
		t.Error("a revision without a snapshot was stored")
	}
}

func TestChangeStored(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	after, _ := json.Marshal(snapshot().Formats[0])
	now := time.Now()
	insert := func(change func(*Change)) error {
		c := Change{ID: db.NewID(), Guide: customformat.TRaSH, App: customformat.Radarr, Kind: ItemFormat, ItemID: "a", Revision: "r", After: after, State: ChangePending}
		change(&c)
		_, err := d.Bun.NewInsert().Model(&c).Exec(ctx)
		return err
	}
	if err := insert(func(*Change) {}); err != nil {
		t.Fatal(err)
	}
	if err := insert(func(c *Change) { c.State, c.Reason, c.DecidedAt = ChangeSkipped, "skipped by you", &now }); err != nil {
		t.Errorf("a decided change beside the pending one: %v", err)
	}
	if err := insert(func(c *Change) { c.ItemID, c.Blocked = "renamed", "two stored formats claim it" }); err != nil {
		t.Errorf("a blocked pending change: %v", err)
	}
	for name, change := range map[string]func(*Change){
		"a second pending change":  func(*Change) {},
		"applied without a reason": func(c *Change) { c.State, c.DecidedAt = ChangeApplied, &now },
		"undone without a time":    func(c *Change) { c.State, c.Reason = ChangeUndone, "x" },
		"neither before nor after": func(c *Change) { c.ItemID, c.After = "c", nil },
		"applied while blocked": func(c *Change) {
			c.State, c.Reason, c.DecidedAt, c.Blocked = ChangeApplied, "x", &now, "two stored formats claim it"
		},
		"a change to something else":   func(c *Change) { c.ItemID, c.Kind = "d", "x" },
		"a change to the user's items": func(c *Change) { c.ItemID, c.Guide = "e", customformat.User },
	} {
		if insert(change) == nil {
			t.Errorf("%s was stored", name)
		}
	}
	var got Change
	if err := d.Bun.NewSelect().Model(&got).Where("state = ? AND item_id = 'a'", ChangePending).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	var f Format
	if err := json.Unmarshal(got.After, &f); err != nil || got.Before != nil || !reflect.DeepEqual(f, snapshot().Formats[0]) {
		t.Errorf("came back as %+v (%v)", got, err)
	}
}

func TestDefaultGuide(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	s := NewStore(d)
	check := func(want customformat.Origin, wantNote bool) {
		t.Helper()
		got, note, err := s.Default(ctx)
		if err != nil || got != want || (note != "") != wantNote {
			t.Errorf("got %q, note %q, %v; want %q", got, note, err, want)
		}
	}
	check(customformat.TRaSH, false)
	if err := s.SetDefault(ctx, customformat.Dictionarry); err != nil {
		t.Fatal(err)
	}
	check(customformat.Dictionarry, false)
	if s.SetDefault(ctx, customformat.User) == nil {
		t.Error("the user's own formats were accepted as the default guide")
	}
	check(customformat.Dictionarry, false)
	if err := s.SetDefault(ctx, customformat.TRaSH); err != nil {
		t.Fatal(err)
	}
	check(customformat.TRaSH, false)
	for _, bad := range []string{`"gone"`, `7`} {
		if _, err := d.SQL.ExecContext(ctx, `UPDATE settings SET value = $1::jsonb WHERE key = $2`, bad, SettingDefault); err != nil {
			t.Fatal(err)
		}
		check(customformat.TRaSH, true)
	}
}
