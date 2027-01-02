package compatcheck

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/profile"
)

// DecisionCase is a synthetic, independently specified fixture. The expected
// result is Curator policy, not a prediction of upstream's result. Mode names
// the intended capture path; it doesn't claim that a live capture occurred.
type DecisionCase struct {
	ID         string                `json:"id"`
	Title      string                `json:"title"`
	TVDB       string                `json:"tvdb"`
	TMDB       string                `json:"tmdb"`
	IMDb       string                `json:"imdb"`
	App        customformat.App      `json:"app"`
	Guide      customformat.Origin   `json:"guide"`
	Mode       string                `json:"mode"`
	Scope      string                `json:"scope"`
	Release    string                `json:"release"`
	Size       int64                 `json:"size"`
	Current    string                `json:"current,omitempty"`
	Quality    string                `json:"current_quality,omitempty"`
	ProbeCodec string                `json:"probe_codec,omitempty"`
	Scores     map[string]int        `json:"scores"`
	Settings   profile.Settings      `json:"settings"`
	Sizes      []guide.QualitySize   `json:"sizes,omitempty"`
	Delay      profile.Delay         `json:"delay"`
	AgeMinutes int                   `json:"age_minutes"`
	Flags      []customformat.Flag   `json:"flags,omitempty"`
	Languages  []language.Language   `json:"languages,omitempty"`
	IndexerIDs []metadata.ID         `json:"indexer_ids,omitempty"`
	BlockedBy  decision.BlockedBy    `json:"blocked_by,omitempty"`
	Override   bool                  `json:"override,omitempty"`
	Want       decision.Verdict      `json:"want_curator"`
	Check      decision.CheckKind    `json:"check"`
	Outcome    decision.CheckOutcome `json:"outcome"`
}

type DecisionMatrix struct {
	Title   string            `json:"title"`
	Year    int               `json:"year"`
	Runtime int               `json:"runtime"`
	TVDB    string            `json:"tvdb"`
	TMDB    string            `json:"tmdb"`
	IMDb    string            `json:"imdb"`
	Formats map[string]Format `json:"formats"`
	Cases   []DecisionCase    `json:"cases"`
}

const (
	fixtureTitle   = "Curator Fixture Observatory"
	fixtureYear    = 2024
	fixtureRuntime = 60
	fixtureTVDB    = "9900001"
	fixtureTMDB    = "9900002"
	fixtureIMDb    = "tt9900003"
)

func decisionKey(app customformat.App, origin customformat.Origin, name string) string {
	return string(origin) + "/" + string(app) + "/" + name
}

func stableID(s string) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("curator-compat/"+s))
}

func BuildDecisionMatrix(snapshots []guide.Snapshot) (DecisionMatrix, error) {
	m := DecisionMatrix{Title: fixtureTitle, Year: fixtureYear, Runtime: fixtureRuntime,
		TVDB: fixtureTVDB, TMDB: fixtureTMDB, IMDb: fixtureIMDb, Formats: map[string]Format{}}
	for _, origin := range []customformat.Origin{customformat.TRaSH, customformat.Dictionarry} {
		for _, app := range []customformat.App{customformat.Sonarr, customformat.Radarr} {
			add := func(key string, f customformat.Format) error {
				id := decisionKey(app, origin, key)
				f.ID = stableID(id)
				raw, err := f.Definition.ArrJSON(app)
				if err != nil {
					return err
				}
				m.Formats[id] = Format{ID: id, App: app, Name: f.Definition.Name, JSON: raw, Format: f}
				return nil
			}
			actual := func(key, name string) error {
				var found []customformat.Format
				for _, s := range snapshots {
					if s.Guide != origin {
						continue
					}
					for _, f := range s.Formats {
						if f.App == app && f.Definition.Name == name {
							found = append(found, customformat.Format{App: app, Origin: origin, GuideID: f.GuideID, Definition: f.Definition})
						}
					}
				}
				if len(found) != 1 {
					return fmt.Errorf("%s/%s: wanted exactly one pinned %s; found %d", origin, app, name, len(found))
				}
				return add(key, found[0])
			}
			local := func(key string, c customformat.Condition) error {
				return add(key, customformat.Format{App: app, Origin: customformat.User,
					Definition: customformat.Definition{Name: "Fixture " + key, Conditions: []customformat.Condition{c}}})
			}
			hevc := "x265"
			if origin == customformat.TRaSH {
				hevc = "x265 (HD)"
			}
			if err := actual("av1", "AV1"); err != nil {
				return m, err
			}
			if err := actual("hevc", hevc); err != nil {
				return m, err
			}
			if origin == customformat.TRaSH {
				if err := actual("h264", "x264"); err != nil {
					return m, err
				}
			} else if err := local("h264", customformat.Condition{Name: "H.264", Type: customformat.TypeReleaseTitle, Pattern: `[xh][ ._-]?264|\bAVC\b`, Required: true}); err != nil {
				return m, err
			}
			if err := local("group", customformat.Condition{Name: "Bad group", Type: customformat.TypeReleaseTitle, Pattern: `-FixtureBad\b`, Required: true}); err != nil {
				return m, err
			}
			if err := local("scene", customformat.Condition{Name: "Scene flag", Type: customformat.TypeIndexerFlag, Flag: customformat.FlagScene, Required: true}); err != nil {
				return m, err
			}
			m.Cases = append(m.Cases, decisionCases(app, origin)...)
		}
	}
	// Give each scenario its own synthetic library record. No mutation or
	// restarts are needed between searches, and captured names are identical
	// to the ones evaluated by Curator.
	for i := range m.Cases {
		c := &m.Cases[i]
		suffix := fmt.Sprintf("%c%c", 'A'+i/26, 'A'+i%26)
		c.Title = m.Title + " " + suffix
		c.TVDB, c.TMDB, c.IMDb = fmt.Sprint(9901000+i), fmt.Sprint(9902000+i), fmt.Sprintf("tt%d", 9903000+i)
		for _, value := range []*string{&c.Release, &c.Current} {
			*value = strings.Replace(*value, strings.ReplaceAll(m.Title, " ", "."), strings.ReplaceAll(c.Title, " ", "."), 1)
		}
		for j := range c.IndexerIDs {
			if c.IndexerIDs[j].Value == m.TVDB {
				c.IndexerIDs[j].Value = c.TVDB
			}
			if c.IndexerIDs[j].Value == m.TMDB {
				c.IndexerIDs[j].Value = c.TMDB
			}
		}
		// Radarr quality sizes are global; use the same limits for all cases
		// on both sides so the comparison is intentionally identical.
		c.Sizes = []guide.QualitySize{{Quality: "webdl-1080p", Min: 5, Preferred: 50, Max: 100}}
	}
	return m, nil
}

func decisionCases(app customformat.App, origin customformat.Origin) []DecisionCase {
	prefix := strings.ReplaceAll(fixtureTitle, " ", ".")
	if app == customformat.Sonarr {
		prefix += ".S01E01"
	} else {
		prefix += ".2024"
	}
	name := func(quality, codec, group string) string { return prefix + "." + quality + "." + codec + "-" + group }
	web := name("1080p.WEB-DL", "H.264", "FixtureGood")
	hevc := name("1080p.WEB-DL", "x265", "FixtureGood")
	av1 := name("1080p.WEB-DL", "AV1", "FixtureGood")
	bluray := name("1080p.BluRay", "x265", "FixtureGood")
	var cases []DecisionCase
	add := func(id string, want decision.Verdict, check decision.CheckKind, outcome decision.CheckOutcome, edit func(*DecisionCase)) {
		c := DecisionCase{ID: decisionKey(app, origin, id), App: app, Guide: origin,
			Mode: "interactive", Scope: "Interactive indexer search; no download",
			Release: web, Size: 1 << 30, AgeMinutes: 60, Scores: map[string]int{},
			Settings: profile.Settings{Qualities: []profile.QualityItem{
				{Name: "bluray-1080p", Qualities: []string{"bluray-1080p"}, Allowed: true},
				{Name: "webdl-1080p", Qualities: []string{"webdl-1080p"}, Allowed: true},
				{Name: "webdl-720p", Qualities: []string{"webdl-720p"}},
			}, UpgradesAllowed: true, UpgradeUntil: "bluray-1080p", UpgradeUntilScore: 10000, MinUpgradeScore: 1, Language: "any"},
			Want: want, Check: check, Outcome: outcome}
		if edit != nil {
			edit(&c)
		}
		cases = append(cases, c)
	}
	withFile := func(c *DecisionCase, release, quality string) { c.Current, c.Quality = release, quality }
	curatorOnly := func(c *DecisionCase, why string) { c.Mode, c.Scope = "curator-only", why }
	add("wanted-missing-file", decision.Grabbed, decision.CheckTitle, decision.Passed, nil)
	add("disallowed-720p", decision.Rejected, decision.CheckQuality, decision.Failed, func(c *DecisionCase) { c.Release = name("720p.WEB-DL", "H.264", "FixtureGood") })
	add("size-below-minimum", decision.Rejected, decision.CheckSize, decision.Failed, func(c *DecisionCase) {
		c.Sizes = []guide.QualitySize{{Quality: "webdl-1080p", Min: 5, Max: 100}}
		c.Size = 50 << 20
	})
	add("size-above-maximum", decision.Rejected, decision.CheckSize, decision.Failed, func(c *DecisionCase) {
		c.Sizes = []guide.QualitySize{{Quality: "webdl-1080p", Min: 5, Max: 100}}
		c.Size = 20 << 30
	})
	add("incoming-av1-below-minimum-score", decision.Rejected, decision.CheckMinScore, decision.Failed, func(c *DecisionCase) { c.Release = av1; c.Scores["av1"] = -10000 })
	add("library-av1-ignores-codec-penalty", decision.NotNeeded, decision.CheckUpgrade, decision.Failed, func(c *DecisionCase) { withFile(c, av1, "webdl-1080p"); c.Scores["av1"] = -10000 })
	add("library-av1-ignores-h264-only-bonus", decision.NotNeeded, decision.CheckUpgrade, decision.Failed, func(c *DecisionCase) { withFile(c, av1, "webdl-1080p"); c.Scores["h264"] = 100 })
	add("library-av1-ignores-hevc-only-bonus", decision.NotNeeded, decision.CheckUpgrade, decision.Failed, func(c *DecisionCase) {
		withFile(c, av1, "webdl-1080p")
		c.Release = hevc
		c.Scores["hevc"] = 100
	})
	add("library-av1-keeps-non-codec-penalty", decision.Grabbed, decision.CheckUpgrade, decision.Passed, func(c *DecisionCase) {
		withFile(c, name("1080p.WEB-DL", "AV1", "FixtureBad"), "webdl-1080p")
		c.Scores["av1"], c.Scores["group"] = -10000, -500
	})
	add("library-av1-allows-superior-quality", decision.Grabbed, decision.CheckUpgrade, decision.Passed, func(c *DecisionCase) {
		withFile(c, av1, "webdl-1080p")
		c.Release = bluray
		c.Scores["av1"], c.Scores["hevc"] = -10000, 100
	})
	add("non-av1-codec-penalty-still-counts", decision.Grabbed, decision.CheckUpgrade, decision.Passed, func(c *DecisionCase) {
		withFile(c, hevc, "webdl-1080p")
		c.Scores["hevc"] = -500
	})
	add("probed-av1-with-stale-hevc-name", decision.NotNeeded, decision.CheckUpgrade, decision.Failed, func(c *DecisionCase) {
		withFile(c, hevc, "webdl-1080p")
		c.ProbeCodec = "av1"
		c.Scores["hevc"] = -500
		curatorOnly(c, "Curator file probe is authoritative; equivalent Arr media-info semantics require separate evidence")
	})
	add("probed-hevc-with-stale-av1-name", decision.Grabbed, decision.CheckUpgrade, decision.Passed, func(c *DecisionCase) {
		withFile(c, av1, "webdl-1080p")
		c.ProbeCodec = "hevc"
		c.Scores["hevc"] = -500
		curatorOnly(c, "Curator file probe is authoritative; equivalent Arr media-info semantics require separate evidence")
	})
	add("same-quality-no-improvement", decision.NotNeeded, decision.CheckUpgrade, decision.Failed, func(c *DecisionCase) { withFile(c, web, "webdl-1080p") })
	add("upgrades-disabled", decision.NotNeeded, decision.CheckUpgrade, decision.Failed, func(c *DecisionCase) {
		withFile(c, web, "webdl-1080p")
		c.Release = bluray
		c.Settings.UpgradesAllowed = false
	})
	add("quality-cutoff-reached", decision.NotNeeded, decision.CheckCutoff, decision.Failed, func(c *DecisionCase) {
		withFile(c, web, "webdl-1080p")
		c.Release = bluray
		c.Settings.UpgradeUntil = "webdl-1080p"
	})
	add("minimum-score-gain-not-reached", decision.NotNeeded, decision.CheckUpgrade, decision.Failed, func(c *DecisionCase) {
		withFile(c, web, "webdl-1080p")
		c.Release = hevc
		c.Scores["hevc"] = 100
		c.Settings.MinUpgradeScore = 101
	})
	add("score-cutoff-reached", decision.NotNeeded, decision.CheckCutoff, decision.Failed, func(c *DecisionCase) {
		withFile(c, web, "webdl-1080p")
		c.Release = hevc
		c.Scores["hevc"] = 200
		c.Scores["h264"] = 100
		c.Settings.UpgradeUntilScore = 100
	})
	add("wrong-title-even-with-indexer-echoed-id", decision.Rejected, decision.CheckTitle, decision.Failed, func(c *DecisionCase) {
		c.Release = strings.Replace(web, strings.ReplaceAll(fixtureTitle, " ", "."), "Different.Fixture", 1)
		if app == customformat.Sonarr {
			c.IndexerIDs = []metadata.ID{{Provider: metadata.TVDB, Value: fixtureTVDB}}
		} else {
			c.IndexerIDs = []metadata.ID{{Provider: metadata.TMDB, Value: fixtureTMDB}}
		}
	})
	add("matching-name-conflicting-provider-id", decision.Rejected, decision.CheckTitle, decision.Failed, func(c *DecisionCase) {
		c.IndexerIDs = []metadata.ID{{Provider: metadata.IMDb, Value: "tt9900999"}}
	})
	if app == customformat.Sonarr {
		add("wrong-episode-number", decision.Rejected, decision.CheckEpisodes, decision.Failed, func(c *DecisionCase) { c.Release = strings.Replace(web, "S01E01", "S01E02", 1) })
	}
	add("required-english-rejects-french", decision.Rejected, decision.CheckLanguage, decision.Failed, func(c *DecisionCase) {
		c.Settings.Language = "english"
		c.Languages = []language.Language{language.French}
		c.Release = name("1080p.WEB-DL.FRENCH", "H.264", "FixtureGood")
		if app == customformat.Sonarr {
			curatorOnly(c, "Sonarr's current quality profile does not expose a direct language requirement; compare custom-format language separately")
		}
	})
	add("scene-flag-penalty", decision.Rejected, decision.CheckMinScore, decision.Failed, func(c *DecisionCase) {
		c.Scores["scene"] = -500
		c.Flags = []customformat.Flag{customformat.FlagScene}
	})
	add("delay-waits-for-young-release", decision.Waiting, decision.CheckDelay, decision.Failed, func(c *DecisionCase) {
		c.Delay.UsenetMinutes = 90
		c.Mode, c.Scope = "rss", "Automatic RSS decision required; interactive search is not delay parity"
	})
	add("delay-expired-release", decision.Grabbed, decision.CheckDelay, decision.Passed, func(c *DecisionCase) {
		c.Delay.UsenetMinutes = 90
		c.AgeMinutes = 120
		c.Mode, c.Scope = "rss", "Automatic RSS decision required; interactive search is not delay parity"
	})
	add("never-grab-user-block", decision.Rejected, decision.CheckNeverGrab, decision.Failed, func(c *DecisionCase) {
		c.BlockedBy = decision.BlockedByUser
		curatorOnly(c, "Curator's explicit Never grab rule; do not pretend it is equivalent to an Arr failed download")
	})
	add("failed-download-blocklist", decision.Rejected, decision.CheckNeverGrab, decision.Failed, func(c *DecisionCase) { c.BlockedBy = decision.BlockedByFailure })
	add("manual-override-of-score", decision.Override, decision.CheckMinScore, decision.Failed, func(c *DecisionCase) {
		c.Release = av1
		c.Scores["av1"] = -10000
		c.Override = true
		curatorOnly(c, "Pure Overrule test; never call upstream POST release because that initiates a grab")
	})
	add("manual-override-refuses-wrong-title", decision.Rejected, decision.CheckTitle, decision.Failed, func(c *DecisionCase) {
		c.Release = strings.Replace(web, strings.ReplaceAll(fixtureTitle, " ", "."), "Different.Fixture", 1)
		c.Override = true
		curatorOnly(c, "Pure Overrule test; incorrect identity is not overridable")
	})
	return cases
}

func (m DecisionMatrix) Evaluate(c DecisionCase) (decision.Decision, error) {
	p := profile.Profile{ID: stableID(c.ID + "/profile"), App: c.App, Origin: customformat.User,
		Guide: c.Guide, Prefer: c.Guide, Name: c.ID, Settings: c.Settings, Delay: c.Delay, Revision: 1}
	r := decision.Rules{Profile: p, AssignedBy: profile.ByLibrary,
		Sizes: guide.QualitySizes{App: c.App, Name: "Fixture sizes", Sizes: c.Sizes}}
	// Stable order makes scores and traces reproducible.
	for _, key := range []string{"av1", "hevc", "h264", "group", "scene"} {
		score, ok := c.Scores[key]
		if !ok {
			continue
		}
		f, ok := m.Formats[decisionKey(c.App, c.Guide, key)]
		if !ok {
			return decision.Decision{}, fmt.Errorf("missing format %s", key)
		}
		r.Formats = append(r.Formats, f.Format)
		r.Profile.Scores = append(r.Profile.Scores, profile.Score{FormatID: f.Format.ID, User: &score})
	}
	if len(r.Formats) != len(c.Scores) {
		return decision.Decision{}, fmt.Errorf("unknown score in %s", c.ID)
	}
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	lib, provider, source := metadata.LibraryTV, metadata.TVDB, c.TVDB
	if c.App == customformat.Radarr {
		lib, provider, source = metadata.LibraryMovies, metadata.TMDB, c.TMDB
	}
	t := &decision.Title{Title: library.Title{ID: stableID(c.ID + "/title"), ItemID: stableID(c.ID + "/item"),
		Library: lib, Kind: lib.Kind(), SourceProvider: provider, SourceID: source, Name: c.Title, Year: m.Year},
		Info: metadata.Title{Kind: lib.Kind(), Source: provider, SourceID: source, Name: c.Title, Year: m.Year, Runtime: m.Runtime, OriginalLanguage: "en"},
		IDs:  []metadata.ID{{Provider: provider, Value: source}, {Provider: metadata.IMDb, Value: c.IMDb}}}
	in := decision.Input{Library: lib, Title: t, Now: now, Release: decision.Release{Name: c.Release,
		Size: c.Size, Protocol: profile.Usenet, Indexer: "Fixture indexer",
		Published: now.Add(-time.Duration(c.AgeMinutes) * time.Minute), IDs: c.IndexerIDs, Flags: c.Flags, Languages: c.Languages}}
	if c.App == customformat.Sonarr {
		for i := 1; i <= 2; i++ {
			t.Episodes = append(t.Episodes, library.Episode{ID: stableID(fmt.Sprintf("%s/episode/%d", c.ID, i)),
				TitleID: t.ID, Season: 1, Number: i, Absolute: i, Runtime: m.Runtime, Name: fmt.Sprintf("Fixture episode %d", i), Aired: now.AddDate(-1, 0, i)})
		}
		in.Want = []uuid.UUID{t.Episodes[0].ID}
	}
	if c.Current != "" {
		f := decision.File{ID: stableID(c.ID + "/file"), Path: "/fixture/" + c.Current + ".mkv",
			Release: c.Current, Quality: c.Quality, Episodes: in.Want, Size: 1 << 30}
		if c.ProbeCodec != "" {
			f.Probe = &decision.Probe{Width: 1920, Height: 1080, Codec: c.ProbeCodec}
		}
		in.Files = []decision.File{f}
	}
	if c.BlockedBy != "" {
		r.Blocked = []decision.Blocked{{Name: c.Release, By: c.BlockedBy, TitleID: t.ID, Reason: "Fixture block"}}
	}
	e, err := decision.NewEngine(r)
	if err != nil {
		return decision.Decision{}, err
	}
	d, err := e.Decide(in)
	if err != nil {
		return d, err
	}
	if c.Override {
		o, err := decision.Overrule(d, "Explicit synthetic fixture override", now)
		if c.Want == decision.Override {
			if err != nil {
				return d, err
			}
			d = o
		} else if err == nil {
			return d, fmt.Errorf("unsafe override was accepted")
		}
	}
	return d, d.Validate()
}
