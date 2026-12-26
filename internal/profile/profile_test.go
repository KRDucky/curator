package profile

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
)

func settings() Settings {
	return Settings{
		Qualities: []QualityItem{
			{Name: "WEB 1080p", Qualities: []string{"webdl-1080p", "webrip-1080p"}, Allowed: true},
			{Name: "hdtv-1080p", Qualities: []string{"hdtv-1080p"}, Allowed: true},
			{Name: "sdtv", Qualities: []string{"sdtv"}},
		},
		UpgradesAllowed: true, UpgradeUntil: "WEB 1080p", UpgradeUntilScore: 10000, MinUpgradeScore: 1, Language: "original",
	}
}

func TestSettingsValidate(t *testing.T) {
	if err := settings().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		change func(*Settings)
		want   string
	}{
		"nothing allowed":        {func(s *Settings) { s.Qualities = s.Qualities[2:] }, "at least one"},
		"unknown quality":        {func(s *Settings) { s.Qualities[1].Qualities[0] = "x" }, "unknown quality"},
		"quality listed twice":   {func(s *Settings) { s.Qualities[0].Qualities[1] = "sdtv" }, "twice"},
		"name used twice":        {func(s *Settings) { s.Qualities[0].Name = "hdtv-1080p" }, "group"},
		"empty group":            {func(s *Settings) { s.Qualities[0].Qualities = nil }, "no qualities"},
		"upgrade until missing":  {func(s *Settings) { s.UpgradeUntil = "x" }, "upgrade until"},
		"upgrade until disabled": {func(s *Settings) { s.UpgradeUntil = "sdtv" }, "upgrade until"},
		"language":               {func(s *Settings) { s.Language = "x" }, "language"},
	} {
		s := settings()
		tc.change(&s)
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error mentioning %q", name, err, tc.want)
		}
	}
}

func TestScoreKeepsYoursApart(t *testing.T) {
	guide, mine := 100, 0
	for _, tc := range []struct {
		s      Score
		want   int
		edited bool
	}{
		{Score{Guide: &guide}, 100, false},
		{Score{Guide: &guide, User: &mine}, 0, true},
		{Score{User: &guide}, 100, false}, // not a guide's, so nothing is overridden
		{Score{}, 0, false},
	} {
		if got := tc.s.Value(); got != tc.want || tc.s.Edited() != tc.edited {
			t.Errorf("%+v: %d edited %v, want %d %v", tc.s, got, tc.s.Edited(), tc.want, tc.edited)
		}
	}
}

func ptr[T any](v T) *T { return &v }

// The guide says 0, the user picks 100, the guide moves to 100 and then to
// 200. The user's 100 must survive the revision where the two were equal.
func TestEditsSurviveConvergence(t *testing.T) {
	p := Profile{ID: db.NewID(), Name: "HD", App: customformat.Radarr, Origin: customformat.TRaSH, GuideID: "x", Settings: settings()}
	guide := func(minScore int, name string) { p.Settings.MinScore, p.Name = minScore, name } // all an update may write
	guide(0, "HD")
	p.Edits = &Edits{MinScore: ptr(100), Name: ptr("Mine")}
	for _, next := range []struct {
		score int
		name  string
	}{{100, "Mine"}, {200, "HD v3"}} {
		guide(next.score, next.name)
		// As stored and read back between revisions.
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		p = Profile{}
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if got := p.Effective().MinScore; got != 100 || p.EffectiveName() != "Mine" {
			t.Errorf("guide at %d: min score %d, name %q; want 100, Mine", next.score, got, p.EffectiveName())
		}
	}
	p.Edits = nil // follow the guide again
	if got := p.Effective().MinScore; got != 200 || p.EffectiveName() != "HD v3" {
		t.Errorf("after clearing the edits: %d, %q", got, p.EffectiveName())
	}
}

// Every setting can be edited, also to its zero value, without touching the
// guide's own.
func TestEditsToZeroValues(t *testing.T) {
	p := Profile{Settings: settings()}
	p.Settings.MinScore = 5
	p.Edits = &Edits{UpgradesAllowed: ptr(false), UpgradeUntil: ptr(""), MinScore: ptr(0), UpgradeUntilScore: ptr(0),
		MinUpgradeScore: ptr(0), Language: ptr("any"), Qualities: settings().Qualities[1:]}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var back Profile
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if want := (Settings{Qualities: settings().Qualities[1:], Language: "any"}); !reflect.DeepEqual(back.Effective(), want) {
		t.Errorf("got %+v\nwant %+v", back.Effective(), want)
	}
	if back.Settings.MinScore != 5 || !back.Settings.UpgradesAllowed {
		t.Errorf("the guide's own settings changed: %+v", back.Settings)
	}
}

func TestProfileValidate(t *testing.T) {
	a, b, c := db.NewID(), db.NewID(), db.NewID()
	five := 5
	good := func() Profile {
		return Profile{ID: db.NewID(), Name: "P", App: customformat.Sonarr, Origin: customformat.TRaSH, GuideID: "x",
			Settings: settings(),
			Scores:   []Score{{FormatID: a, Guide: &five}, {FormatID: b, User: &five}},
			Overlaps: []Overlap{{Formats: []uuid.UUID{a, b}, Scoring: []uuid.UUID{a}, Basis: BasisSameConditions, Reason: "same conditions"}}}
	}
	if err := good().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		change func(*Profile)
		want   string
	}{
		"no name":                 {func(p *Profile) { p.Name = "" }, "name"},
		"app":                     {func(p *Profile) { p.App = "x" }, "app"},
		"edits on your own":       {func(p *Profile) { p.Origin, p.GuideID, p.Edits = customformat.User, "", &Edits{} }, "directly"},
		"emptied name":            {func(p *Profile) { p.Edits = &Edits{Name: ptr(" ")} }, "name"},
		"edit an update broke":    {func(p *Profile) { p.Edits = &Edits{UpgradeUntil: ptr("gone")} }, "with your changes"},
		"by hand with a guide ID": {func(p *Profile) { p.Origin = customformat.User }, "guide ID"},
		"format scored twice":     {func(p *Profile) { p.Scores[1].FormatID = a }, "twice"},
		"score without a value":   {func(p *Profile) { p.Scores[1].User = nil }, "no score"},
		"overlap of one":          {func(p *Profile) { p.Overlaps[0].Formats = p.Overlaps[0].Formats[:1] }, "two"},
		"overlap with itself":     {func(p *Profile) { p.Overlaps[0].Formats = []uuid.UUID{a, a} }, "twice"},
		"overlap repeating one":   {func(p *Profile) { p.Overlaps[0].Formats = []uuid.UUID{a, b, a} }, "twice"},
		"scoring one twice":       {func(p *Profile) { p.Overlaps[0].Scoring, p.Overlaps[0].ByUser = []uuid.UUID{a, a}, true }, "twice"},
		"overlap unscored format": {func(p *Profile) { p.Overlaps[0].Formats[1] = c }, "isn't in"},
		"scoring one outside":     {func(p *Profile) { p.Overlaps[0].Scoring[0] = c }, "outside"},
		"nothing scoring":         {func(p *Profile) { p.Overlaps[0].Scoring = nil }, "none"},
		"all scoring by default":  {func(p *Profile) { p.Overlaps[0].Scoring = []uuid.UUID{a, b} }, "chose"},
		"overlap without reason":  {func(p *Profile) { p.Overlaps[0].Reason = "" }, "reason"},
		"negative delay":          {func(p *Profile) { p.Delay.UsenetMinutes = -1 }, "delay"},
	} {
		p := good()
		tc.change(&p)
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error mentioning %q", name, err, tc.want)
		}
	}
	both := good()
	both.Overlaps[0].Scoring, both.Overlaps[0].ByUser = []uuid.UUID{a, b}, true
	if err := both.Validate(); err != nil {
		t.Errorf("the user may count both: %v", err)
	}
}
