package recommend

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

func number[T any](v T) *T { return &v }

func args(lib metadata.Library, responses ...string) Preferences {
	p := Preferences{Library: lib, Answers: map[string][]string{}}
	for i := 0; i < len(responses); i += 2 {
		p.Answers[responses[i]] = []string{responses[i+1]}
	}
	return p
}

func stored(s guide.Snapshot) []customformat.Format {
	var out []customformat.Format
	for _, f := range s.Formats {
		id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(string(s.Guide)+"/"+string(f.App)+"/"+f.GuideID))
		out = append(out, customformat.Format{ID: id, App: f.App, Origin: s.Guide, GuideID: f.GuideID, Definition: f.Definition})
	}
	return out
}

// draftForTests reconstructs the accepted template and its default groups
// using deterministic fake storage IDs. The DB integration test uses Draft.
func draftForTests(t *testing.T, p Preferences, in Input) profile.Profile {
	t.Helper()
	sel, err := Select(p, in.DefaultGuide, in.Accepted, nil)
	if err != nil || len(sel.Conflicts) != 0 {
		t.Fatalf("select: %+v, %v", sel, err)
	}
	s, _ := snapshot(in.Accepted, sel.Guide)
	app := customformat.AppFor(p.Library)
	i := slices.IndexFunc(s.Profiles, func(t guide.Profile) bool { return t.App == app && t.GuideID == sel.TemplateID })
	tpl := s.Profiles[i]
	d := profile.Profile{App: app, Origin: s.Guide, GuideID: tpl.GuideID, Guide: s.Guide, Prefer: s.Guide, Name: tpl.Name, Settings: tpl.Settings}
	scores := map[string]int{}
	for id, v := range tpl.Scores {
		scores[id] = v
	}
	for _, g := range s.Groups {
		if g.App != app || !g.Default || !slices.Contains(g.Profiles, tpl.GuideID) {
			continue
		}
		d.Groups = append(d.Groups, profile.GroupUse{Guide: s.Guide, GroupID: g.GuideID})
		for _, f := range g.Formats {
			if _, exists := scores[f.GuideID]; exists || (!f.Default && !f.Required) {
				continue
			}
			for _, name := range []string{"default", tpl.ScoreSet} {
				for _, set := range s.ScoreSets {
					if set.App == app && set.Name == name {
						if v, ok := set.Scores[f.GuideID]; ok {
							scores[f.GuideID] = v
						}
					}
				}
			}
			if _, ok := scores[f.GuideID]; !ok {
				scores[f.GuideID] = 0
			}
		}
	}
	for _, f := range in.Formats {
		if f.Origin == s.Guide && f.App == app {
			if v, ok := scores[f.GuideID]; ok {
				d.Scores = append(d.Scores, profile.Score{FormatID: f.ID, Guide: &v})
				delete(scores, f.GuideID)
			}
		}
	}
	if len(scores) > 0 {
		t.Fatalf("missing %v", scores)
	}
	return d
}

func fixture(g customformat.Origin) guide.Snapshot {
	s := guide.Snapshot{Guide: g, Revision: "test"}
	// These are small independent fixtures matching the intended semantics,
	// not copies of complete upstream guides. Pinned tests below use real data.
	patterns := map[string]string{"av1": `\bAV1\b`, "dv": `\bDV\b`, "dv-only": `^(?!.*HDR).*\bDV\b`,
		"sdr": "SDR", "sdr-nonweb": "SDR.BluRay", "hdr": `\bHDR10?\b`, "hdr10plus": `HDR10(?:\+|Plus)`, "dual": `\bDUAL[ .-]?AUDIO\b|\bDUAL\b`, "dub": `\bDUBBED\b`,
		"raw": "RAWS", "fansub": "FanSUB", "hevc": "HEVC|x265", "h264": "H.264|x264",
		"atmos": "TrueHD.ATMOS", "atmos-dd": "DDP.ATMOS", "dtsx": "DTS.X", "truehd": "TrueHD", "dtshd": "DTS.HD.MA", "flac": "FLAC"}
	for _, app := range customformat.Apps {
		var formats []guide.Format
		for role, ids := range roles {
			id := ids.sonarr
			if app == customformat.Radarr {
				id = ids.radarr
			}
			if g == customformat.Dictionarry {
				id = ids.dictionarry
			}
			if id == "" {
				continue
			}
			formats = append(formats, guide.Format{App: app, GuideID: id, Definition: customformat.Definition{Name: role,
				Conditions: []customformat.Condition{{Name: "title", Type: customformat.TypeReleaseTitle, Required: true, Pattern: patterns[role]}}}})
		}
		slices.SortFunc(formats, func(a, b guide.Format) int { return strings.Compare(a.GuideID, b.GuideID) })
		s.Formats = append(s.Formats, formats...)
		for _, lib := range metadata.Libraries {
			if customformat.AppFor(lib) != app {
				continue
			}
			for _, res := range []string{"1080p", "2160p", "720p"} {
				for _, src := range []string{"web", "bluray", "remux"} {
					for _, id := range templateCandidates(args(lib, "resolution", res, "source", src), g) {
						if slices.ContainsFunc(s.Profiles, func(p guide.Profile) bool { return p.App == app && p.GuideID == id }) {
							continue
						}
						t := guide.Profile{App: app, GuideID: id, Name: "Test template " + id, Scores: map[string]int{},
							Settings: profile.Settings{Language: "any", UpgradesAllowed: true, UpgradeUntil: "bluray-2160p", UpgradeUntilScore: 10000, MinUpgradeScore: 1}}
						for _, key := range []string{"remux-2160p", "bluray-2160p", "webdl-2160p", "remux-1080p", "bluray-1080p", "webdl-1080p", "webdl-720p"} {
							t.Settings.Qualities = append(t.Settings.Qualities, profile.QualityItem{Name: key, Qualities: []string{key}, Allowed: true})
						}
						// Only some formats are in the guide's profile already.
						for _, f := range formats {
							if f.Definition.Name == "h264" || f.Definition.Name == "hdr" {
								t.Scores[f.GuideID] = 100
							}
						}
						s.Profiles = append(s.Profiles, t)
					}
				}
			}
		}
	}
	return s
}

func fixtureInput() Input {
	t, d := fixture(customformat.TRaSH), fixture(customformat.Dictionarry)
	return Input{Accepted: []guide.Snapshot{t, d}, Formats: append(stored(t), stored(d)...)}
}

func preview(t *testing.T, p Preferences, in Input) Recommendation {
	t.Helper()
	if in.Current == nil && in.Draft == nil {
		d := draftForTests(t, p, in)
		in.Draft = &d
	}
	r, err := Preview(p, in)
	if err != nil || len(r.Conflicts) > 0 {
		t.Fatalf("preview: %+v, %v", r.Conflicts, err)
	}
	return r
}

func TestRecommendationTRaSHDefaultAcrossAllLibraries(t *testing.T) {
	in := fixtureInput()
	for _, lib := range metadata.Libraries {
		t.Run(string(lib), func(t *testing.T) {
			r := preview(t, args(lib), in)
			if r.Guide != customformat.TRaSH || r.Profile.MixGuides || r.Profile.App != customformat.AppFor(lib) {
				t.Fatalf("wrong primary guide: %+v", r.Profile)
			}
			for _, f := range r.Formats {
				if f.Origin != customformat.TRaSH {
					t.Fatal("borrowed a format")
				}
			}
		})
	}
}

func TestRecommendationDictionarrySettingAndExplicitTRaSH(t *testing.T) {
	in := fixtureInput()
	in.DefaultGuide = customformat.Dictionarry
	p := args(metadata.LibraryMovies, "codec", "avoid-av1")
	r := preview(t, p, in)
	if r.Guide != customformat.Dictionarry {
		t.Fatal("ignored setting")
	}
	p.Guide = customformat.TRaSH
	r = preview(t, p, in)
	if r.Guide != customformat.TRaSH {
		t.Fatal("ignored explicit choice")
	}
}

func TestRecommendationNeverSwitchesExistingGuide(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryTV)
	current := preview(t, p, in).Profile
	current.ID, current.Revision = uuid.New(), 6
	current.Prefer = customformat.User // overlap preference isn't the guide
	in.Current, in.DefaultGuide = &current, customformat.Dictionarry
	r := preview(t, p, in)
	if r.Guide != customformat.TRaSH || r.Profile.Prefer != customformat.User || len(r.Changes) != 0 {
		t.Fatalf("unexpected change: %+v", r.Changes)
	}
	p.Guide = customformat.Dictionarry
	r, err := Preview(p, in)
	if err != nil || len(r.Conflicts) != 1 {
		t.Fatalf("expected guide switch conflict: %+v %v", r, err)
	}
}

func TestRecommendationUnsupportedAnswerDoesNotBorrow(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryAnime, "anime-source", "fansub")
	p.Guide = customformat.Dictionarry
	d := draftForTests(t, p, in)
	in.Draft = &d
	r, err := Preview(p, in)
	if err != nil || len(r.Conflicts) == 0 || !strings.Contains(r.Conflicts[0].Text, "TRaSH") {
		t.Fatalf("missing alternative: %+v %v", r.Conflicts, err)
	}
	for _, f := range r.Formats {
		if f.Origin != customformat.Dictionarry {
			t.Fatal("borrowed other guide")
		}
	}
}

func TestRecommendationMissingPrimaryTemplateDoesNotFallback(t *testing.T) {
	in := fixtureInput()
	in.Accepted = in.Accepted[1:]
	s, err := Select(args(metadata.LibraryMovies), "", in.Accepted, nil)
	if err != nil || len(s.Conflicts) == 0 || s.Guide != customformat.TRaSH {
		t.Fatalf("silent fallback: %+v %v", s, err)
	}
}

func TestRecommendationRerunPreservesUserEditsAndReportsExplicitDiff(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryTV)
	current := preview(t, p, in).Profile
	current.ID, current.Revision = uuid.New(), 3
	current.Edits = &profile.Edits{Name: number("My TV"), MinScore: number(0)}
	current.Delay.TorrentMinutes = 17
	f := customformat.Format{ID: uuid.New(), App: current.App, Origin: customformat.User, Definition: customformat.Definition{Name: "my format",
		Conditions: []customformat.Condition{{Name: "mine", Type: customformat.TypeReleaseTitle, Pattern: "MYGROUP"}}}}
	in.Formats = append(in.Formats, f)
	current.SetScore(f.ID, number(900))
	in.Current = &current
	before := jsonText(in)
	r := preview(t, args(metadata.LibraryTV, "codec", "avoid-av1", "language", "any"), in)
	if jsonText(in) != before || r.Profile.ID != current.ID || r.Profile.Revision != 3 || r.Profile.EffectiveName() != "My TV" || r.Profile.Delay.TorrentMinutes != 17 ||
		r.Profile.ScoreOf(f.ID).Value() != 900 || r.Profile.Edits.MinScore == nil || r.Profile.Edits.Language == nil {
		t.Fatal("input or unrelated user edits changed")
	}
	if !slices.ContainsFunc(r.Changes, func(c Change) bool { return c.Setting == "language" }) ||
		!slices.ContainsFunc(r.Changes, func(c Change) bool { return c.FormatID != nil }) {
		t.Fatalf("missing explicit equal-value or score diff: %+v", r.Changes)
	}
	r2 := preview(t, args(metadata.LibraryTV, "codec", "avoid-av1", "language", "any"), in)
	if jsonText(r) != jsonText(r2) {
		t.Fatal("non-deterministic preview")
	}
	// Ensure the output's format and profile do not alias the input.
	r.Profile.Edits.Name = number("changed")
	r.Formats[0].Definition.Conditions[0].Name = "changed"
	if jsonText(in) != before {
		t.Fatal("output aliases input")
	}
}

func TestRecommendationRenamedDictionarryRole(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryMovies, "codec", "avoid-av1")
	p.Guide = customformat.Dictionarry
	s := &in.Accepted[1]
	for i := range s.Formats {
		f := &s.Formats[i]
		if f.App == customformat.Radarr && f.GuideID == "AV1" {
			f.GuideID, f.RenamedFrom = "New AV1", []string{"AV1"}
		}
	}
	in.Formats = append(stored(in.Accepted[0]), stored(*s)...)
	r := preview(t, p, in)
	for _, f := range r.Formats {
		if f.GuideID == "New AV1" && r.Profile.ScoreOf(f.ID).Value() < 0 {
			return
		}
	}
	t.Fatal("did not follow proven rename")
}

func TestRecommendationModifiedFormatIsAConflict(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryTV, "codec", "avoid-av1")
	d := draftForTests(t, p, in)
	in.Draft = &d
	for i := range in.Formats {
		f := &in.Formats[i]
		if f.App == customformat.Sonarr && f.GuideID == roles["av1"].sonarr {
			f.Edits = &customformat.Edits{Conditions: []customformat.Condition{{Name: "different", Type: customformat.TypeReleaseTitle, Pattern: "HEVC"}}}
		}
	}
	r, err := Preview(p, in)
	if err != nil || len(r.Conflicts) == 0 {
		t.Fatalf("misrepresented edited AV1 definition: %+v %v", r, err)
	}
}

func TestRecommendationContradictoryAnimeLanguage(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryAnime, "language", "original", "anime-audio", "dubbed")
	d := draftForTests(t, p, in)
	in.Draft = &d
	r, err := Preview(p, in)
	if err != nil || !slices.ContainsFunc(r.Conflicts, func(c Conflict) bool {
		return slices.Contains(c.Questions, "language") && slices.Contains(c.Questions, "anime-audio")
	}) {
		t.Fatalf("contradiction not reported: %+v %v", r.Conflicts, err)
	}
}

func TestRecommendationQualityGroupAndCutoff(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryMovies, "source", "web", "resolution", "1080p", "upgrades", "best")
	d := draftForTests(t, p, in)
	in.Draft = &d
	// A mixed group cannot retain Blu-ray as allowed in a WEB-only profile.
	d.Settings.Qualities = append([]profile.QualityItem{{Name: "Mixed", Qualities: []string{"bluray-1080p", "webdl-1080p"}, Allowed: true}},
		slices.DeleteFunc(d.Settings.Qualities, func(q profile.QualityItem) bool { return q.Name == "bluray-1080p" || q.Name == "webdl-1080p" })...)
	r := preview(t, p, in)
	for _, q := range r.Profile.Effective().Qualities {
		if q.Allowed {
			for _, k := range q.Qualities {
				if !strings.HasPrefix(k, "web") || strings.Contains(k, "2160") {
					t.Fatalf("wrong allowed quality %s", k)
				}
			}
		}
	}
	if r.Profile.Effective().UpgradeUntil != "webdl-1080p" {
		t.Fatal("cutoff did not follow allowed group")
	}
}

var now = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

func titleFor(lib metadata.Library, name string, year int, lang string) *decision.Title {
	t := &decision.Title{Title: library.Title{ID: uuid.New(), ItemID: uuid.New(), Library: lib, Kind: lib.Kind(), Name: name, Year: year},
		Info: metadata.Title{Kind: lib.Kind(), Name: name, OriginalLanguage: lang, Year: year, Runtime: 24}}
	if lib.Kind() == metadata.Series {
		t.Episodes = []library.Episode{{ID: uuid.New(), TitleID: t.ID, Season: 1, Number: 1, Absolute: 1, Name: "The Journey's End", Aired: now.Add(-time.Hour), Runtime: 24}}
	}
	return t
}

func verdictFor(t *testing.T, e *decision.Engine, title *decision.Title, name string, files ...decision.File) decision.Decision {
	t.Helper()
	d, err := e.Decide(decision.Input{Title: title, Library: title.Library, Now: now, Release: decision.Release{Name: name, Size: 2 << 30, Protocol: profile.Torrent}, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s => %s (%d): %s", name, d.Verdict, d.Score, d.Reason)
	return d
}

func engineFor(t *testing.T, r Recommendation) *decision.Engine {
	t.Helper()
	e, err := decision.NewEngine(decision.Rules{Profile: r.Profile, Formats: r.Formats})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func requireVerdict(t *testing.T, d decision.Decision, verdict decision.Verdict, check decision.CheckKind, outcome decision.CheckOutcome) {
	t.Helper()
	if d.Verdict != verdict || !slices.ContainsFunc(d.Checks, func(c decision.Check) bool { return c.Kind == check && c.Outcome == outcome }) {
		t.Fatalf("%s: %s, want %s with %s %s", d.Release.Name, d.Reason, verdict, check, outcome)
	}
}

func TestRecommendationDVWithHDRFallbackDecision(t *testing.T) {
	r := preview(t, args(metadata.LibraryMovies, "resolution", "2160p", "hdr", "dv-fallback"), fixtureInput())
	e := engineFor(t, r)
	title := titleFor(metadata.LibraryMovies, "Dune", 2021, "en")
	hdr := verdictFor(t, e, title, "Dune.2021.2160p.WEB-DL.HDR10.HEVC-GRP")
	dv := verdictFor(t, e, title, "Dune.2021.2160p.WEB-DL.DV.HDR10.HEVC-GRP")
	bad := verdictFor(t, e, title, "Dune.2021.2160p.WEB-DL.DV.HEVC-GRP")
	requireVerdict(t, hdr, decision.Grabbed, decision.CheckMinScore, decision.Passed)
	requireVerdict(t, dv, decision.Grabbed, decision.CheckMinScore, decision.Passed)
	requireVerdict(t, bad, decision.Rejected, decision.CheckMinScore, decision.Failed)
	if dv.Score <= hdr.Score {
		t.Fatal("DV with fallback not preferred")
	}
}

func TestRecommendationDualAudioAnimeDecision(t *testing.T) {
	r := preview(t, args(metadata.LibraryAnime, "anime-audio", "dual"), fixtureInput())
	e := engineFor(t, r)
	title := titleFor(metadata.LibraryAnime, "Frieren: Beyond Journey's End", 2023, "ja")
	// Actual corpus name, and a controlled single-audio variant.
	dual := "Frieren.Beyond.Journeys.End.S01E01.The.Journeys.End.1080p.CR.WEB-DL.DUAL.AAC2.0.H.264-VARYG"
	single := strings.Replace(dual, ".DUAL", "", 1)
	d, s := verdictFor(t, e, title, dual), verdictFor(t, e, title, single)
	requireVerdict(t, d, decision.Grabbed, decision.CheckMinScore, decision.Passed)
	requireVerdict(t, s, decision.Grabbed, decision.CheckMinScore, decision.Passed)
	if d.Score <= s.Score {
		t.Fatal("dual audio not preferred")
	}
}

func TestRecommendationAV1RejectsIncomingRetainsExistingAndAllowsUpgrade(t *testing.T) {
	r := preview(t, args(metadata.LibraryTV, "codec", "avoid-av1", "source", "bluray", "resolution", "1080p", "upgrades", "best"), fixtureInput())
	e := engineFor(t, r)
	title := titleFor(metadata.LibraryTV, "Frieren: Beyond Journey's End", 2023, "ja")
	name := "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL.%s-GRP"
	av1 := fmt.Sprintf(name, "AV1")
	requireVerdict(t, verdictFor(t, e, title, av1), decision.Rejected, decision.CheckMinScore, decision.Failed)
	file := decision.File{ID: uuid.New(), Path: av1 + ".mkv", Release: av1, Quality: "webdl-1080p", Episodes: []uuid.UUID{title.Episodes[0].ID}, Size: 2 << 30}
	for _, codec := range []string{"H.264", "HEVC"} {
		requireVerdict(t, verdictFor(t, e, title, fmt.Sprintf(name, codec), file), decision.NotNeeded, decision.CheckUpgrade, decision.Failed)
	}
	requireVerdict(t, verdictFor(t, e, title, "Frieren.Beyond.Journeys.End.S01E01.1080p.BluRay.HEVC-GRP", file), decision.Grabbed, decision.CheckUpgrade, decision.Passed)
}

func TestRecommendationQuestionCatalogueStableAndIndependent(t *testing.T) {
	q := Questions()
	for i, a := range q {
		if a.ID == "" || a.Text == "" || len(a.Choices) < 2 || slices.ContainsFunc(q[:i], func(x Question) bool { return x.ID == a.ID }) {
			t.Fatalf("invalid question %+v", a)
		}
		for j, c := range a.Choices {
			if c.ID == "" || c.Text == "" || slices.ContainsFunc(a.Choices[:j], func(x Choice) bool { return x.ID == c.ID }) {
				t.Fatalf("invalid choice %+v", c)
			}
		}
	}
	q[0].Choices[0].ID = "modified"
	if Questions()[0].Choices[0].ID == "modified" {
		t.Fatal("shared questions")
	}
	// Every catalogue value can round-trip in stored preference JSON.
	raw, err := json.Marshal(args(metadata.LibraryAnimeMovies, "anime-audio", "dual"))
	var p Preferences
	if err != nil || json.Unmarshal(raw, &p) != nil || p.Validate(Questions()) != nil {
		t.Fatal("preferences JSON round-trip")
	}
}

func TestRecommendationFixturesAreValidAcceptedSnapshots(t *testing.T) {
	for _, g := range customformat.Guides {
		if err := fixture(g).Validate(); err != nil {
			t.Fatalf("%s: %v", g, err)
		}
	}
}

func TestRecommendationNewAnime4KKeepsAnimeTemplateAndHighestCutoff(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryAnime, "resolution", "2160p")
	r := preview(t, p, in)
	if r.Profile.GuideID != "20e0fc959f1f1704bed501f23bdae76f" || !strings.Contains(r.Profile.Effective().UpgradeUntil, "2160") {
		t.Fatalf("anime guide or cutoff lost: %+v", r.Profile.Effective())
	}
}

func TestRecommendationSizeSetFromSelectedGuideAndTemplate(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryMovies)
	s := &in.Accepted[0]
	for i := range s.Profiles {
		tpl := &s.Profiles[i]
		if tpl.App == customformat.Radarr && tpl.GuideID == "e8c5acb741363a0dbda67d3978f4912f" {
			tpl.QualitySizes = "named"
		}
	}
	s.QualitySizes = []guide.QualitySizes{
		{App: customformat.Radarr, GuideID: "movie", Name: "movie", Sizes: []guide.QualitySize{{Quality: "webdl-1080p", Min: 1}}},
		{App: customformat.Radarr, GuideID: "named", Name: "specific", Sizes: []guide.QualitySize{{Quality: "webdl-1080p", Min: 5}}},
	}
	r := preview(t, p, in)
	if r.Sizes.GuideID != "named" || r.Sizes.Sizes[0].Min != 5 {
		t.Fatalf("wrong size set: %+v", r.Sizes)
	}
	r.Sizes.Sizes[0].Min = 9
	if s.QualitySizes[1].Sizes[0].Min != 5 {
		t.Fatal("size set aliases input")
	}
}

func TestRecommendationAV1BlockSurvivesAllPositiveBonuses(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryTV)
	current := preview(t, p, in).Profile
	current.ID, current.Revision = uuid.New(), 1
	f := customformat.Format{ID: uuid.New(), App: current.App, Origin: customformat.User,
		Definition: customformat.Definition{Name: "Very highly scored group", Conditions: []customformat.Condition{{Name: "group", Type: customformat.TypeReleaseTitle, Pattern: "GRP"}}}}
	in.Formats = append(in.Formats, f)
	current.SetScore(f.ID, number(1000000))
	in.Current = &current
	r := preview(t, args(metadata.LibraryTV, "codec", "avoid-av1"), in)
	e := engineFor(t, r)
	title := titleFor(metadata.LibraryTV, "Frieren: Beyond Journey's End", 2023, "ja")
	requireVerdict(t, verdictFor(t, e, title, "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL.AV1-GRP"), decision.Rejected, decision.CheckMinScore, decision.Failed)
}

func TestRecommendationDoesNotOverrideExplicitOverlapChoice(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryTV)
	current := preview(t, p, in).Profile
	current.ID, current.Revision = uuid.New(), 1
	i := slices.IndexFunc(in.Formats, func(f customformat.Format) bool { return f.App == current.App && f.GuideID == roles["av1"].sonarr })
	foreign := in.Formats[i]
	user := foreign
	user.ID, user.Origin, user.GuideID = uuid.New(), customformat.User, ""
	in.Formats = append(in.Formats, user)
	current.SetScore(user.ID, number(10))
	if err := current.SetWizardScore(foreign.ID, "codec", 0); err != nil {
		t.Fatal(err)
	}
	current.Choose([]uuid.UUID{user.ID, foreign.ID}, []uuid.UUID{user.ID})
	in.Current = &current
	r, err := Preview(args(metadata.LibraryTV, "codec", "avoid-av1"), in)
	if err != nil || len(r.Conflicts) == 0 || !slices.ContainsFunc(r.Conflicts, func(c Conflict) bool {
		return strings.Contains(c.Text, "overlap")
	}) {
		t.Fatalf("silent override: %+v %v", r.Conflicts, err)
	}
	if !slices.Equal(r.Profile.Choices[0].Scoring, []uuid.UUID{user.ID}) {
		t.Fatal("changed explicit overlap choice")
	}
}
