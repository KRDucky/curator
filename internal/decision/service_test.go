package decision

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

func (w *world) service() *Service {
	w.Helper()
	s, err := NewService(ServiceConfig{DB: w.db, Metadata: w, Now: func() time.Time { return w.now },
		Blocked: func(context.Context) ([]Blocked, error) { return w.block, nil }})
	w.must(err)
	return s
}

// file adds a file for some episodes, by their place in the series.
func (w *world) file(name, quality string, eps ...int) library.MediaFile {
	w.Helper()
	n := library.NewFile{TitleID: w.title.ID, Path: "/data/anime/Frieren/" + name + ".mkv", Size: 1 << 30, ModifiedAt: testNow,
		ReleaseName: name, Parsed: library.ParsedFile{Quality: quality}, Method: library.ImportHardlink}
	for _, i := range eps {
		n.Episodes = append(n.Episodes, w.eps[i].ID)
	}
	f, err := w.lib.AddFile(w.ctx, n)
	w.must(err)
	return f
}

func rel(name string) Release {
	return Release{Name: name, Size: 1 << 30, Protocol: profile.Torrent, Published: testNow.Add(-time.Hour)}
}

func one(t *testing.T, s *Service, w *world, r Release, want ...uuid.UUID) Record {
	t.Helper()
	rs, err := s.Decide(w.ctx, Request{TitleID: w.title.ID, Want: want, Releases: []Release{r}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 {
		t.Fatalf("%d decisions", len(rs))
	}
	return rs[0]
}

func TestDecisionServiceGathersAndStores(t *testing.T) {
	w := newWorld(t)
	p := w.profile(noAV1, scored{"H.264", `h\.?264`, 100}, scored{"Good group", `-GOOD\b`, 50})
	w.file(av1Name, "webdl-1080p", 0)
	s := w.service()
	// A stored AV1 file isn't replaced for its codec, and is for a better group.
	want(t, one(t, s, w, rel(goodName)).Decision, NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	r := one(t, s, w, rel(betterName))
	want(t, r.Decision, Grabbed, CheckUpgrade, Passed, "150 is higher than the 100")
	if r.Profile.ID != p.ID || r.Profile.AssignedBy != profile.ByLibrary || r.TitleID != w.title.ID || !r.At.Equal(testNow) {
		t.Errorf("trace %+v", r.Decision)
	}
	got, err := w.store.Get(w.ctx, r.ID)
	w.must(err)
	if !reflect.DeepEqual(got, r) {
		t.Errorf("stored\n%+v\nwant\n%+v", got, r)
	}
	// Names and languages come from the stored metadata.
	want(t, one(t, s, w, rel(groupTag+"葬送のフリーレン - 02 (WEB 1080p)")).Decision, Grabbed, CheckTitle, Passed, "native")
	// Without it, the title's own name still counts, and the trace says so.
	w.info = nil
	want(t, one(t, s, w, rel(groupTag+"葬送のフリーレン - 02 (WEB 1080p)")).Decision, Rejected, CheckTitle, Failed, "")
	r = one(t, s, w, rel(betterName))
	want(t, r.Decision, Grabbed, CheckTitle, Passed, "")
	if !strings.Contains(strings.Join(r.Notes, " "), "metadata") {
		t.Errorf("notes %q", r.Notes)
	}
	// A missing file is no file.
	w.exec("UPDATE media_files SET missing_since = now()")
	want(t, one(t, s, w, rel(goodName)).Decision, Grabbed, CheckUpgrade, Skipped, "")
}

func TestDecisionServiceNotesOnlyWhatIsMissing(t *testing.T) {
	w := newWorld(t)
	w.profile()
	s := w.service()
	notes := func() string {
		t.Helper()
		return strings.Join(one(t, s, w, rel(goodName)).Notes, " | ")
	}
	if n := notes(); n != "" {
		t.Errorf("nothing is missing: %q", n)
	}
	// TVDB's copy is gone, and TMDB's has the names.
	w.info = nil
	other := metadata.Title{Kind: metadata.Series, Name: "Frieren the Slayer", Year: 2023, OriginalLanguage: "ja", Runtime: 24}
	w.more = map[metadata.ID]metadata.Title{pid(metadata.TMDB, "209867"): other}
	want(t, one(t, s, w, rel("Frieren.the.Slayer.S01E01.1080p.WEB-DL-GRP")).Decision, Grabbed, CheckTitle, Passed, "Frieren the Slayer")
	if n := notes(); strings.Contains(n, "weren't known") || !strings.Contains(n, "from TVDB") || strings.Contains(n, "doesn't have") {
		t.Errorf("another provider's copy was used: %q", n)
	}
	// Only the fields nobody has are said to be missing.
	other.Runtime = 0
	w.more[pid(metadata.TMDB, "209867")] = other
	if n := notes(); !strings.Contains(n, "doesn't have its running time") || strings.Contains(n, "language") {
		t.Errorf("no running time: %q", n)
	}
	w.more = nil
	if n := notes(); !strings.Contains(n, "no stored metadata for this title") {
		t.Errorf("nothing stored: %q", n)
	}
}

func TestDecisionServiceChecksIDs(t *testing.T) {
	w := newWorld(t)
	w.profile()
	s := w.service()
	// Another title's ID, one the user removed, and one of its own.
	other, err := w.meta.Resolve(w.ctx, metadata.Series, []metadata.ID{pid(metadata.AniList, "21")}, "anilist")
	w.must(err)
	w.exec("INSERT INTO root_folders (id, library, path) VALUES (?, 'tv', '/data/tv')", db.NewID())
	_, err = w.lib.AddTitle(w.ctx, library.NewTitle{Library: metadata.LibraryTV, Item: other, Source: pid(metadata.AniList, "21"), Name: "One Piece", Year: 1999, Path: "/data/tv/One Piece"})
	w.must(err)
	w.must(w.meta.Unlink(w.ctx, metadata.Series, pid(metadata.TMDB, "209867"), "wrong"))
	r := rel(goodName)
	r.IDs = []metadata.ID{pid(metadata.AniList, "21")}
	want(t, one(t, s, w, r).Decision, Rejected, CheckTitle, Failed, "One Piece")
	r.IDs = []metadata.ID{pid(metadata.TMDB, "209867")}
	want(t, one(t, s, w, r).Decision, Rejected, CheckTitle, Failed, "removed")
	r.IDs = []metadata.ID{pid(metadata.TVDB, "424536")}
	want(t, one(t, s, w, r).Decision, Grabbed, CheckTitle, Passed, "424536")
	// An ID no provider could have given is only noted.
	r.IDs = []metadata.ID{pid("nonsense", "x"), pid(metadata.TVDB, "a\x00b")}
	want(t, one(t, s, w, r).Decision, Grabbed, CheckTitle, Passed, "")
}

// The size limits are the ones the profile's template names, or else its
// guide's for the library.
func TestDecisionServicePicksSizes(t *testing.T) {
	w := newWorld(t)
	p := w.profile()
	accept := func(kind guide.ItemKind, id string, content any) {
		t.Helper()
		b, err := json.Marshal(content)
		w.must(err)
		_, err = w.db.Bun.NewInsert().Model(&guide.Accepted{Guide: customformat.TRaSH, App: customformat.Sonarr, Kind: kind, ItemID: id, Revision: "1", Content: b}).Exec(w.ctx)
		w.must(err)
	}
	set := func(id, name string, most float64) {
		accept(guide.ItemQualitySizes, id, guide.QualitySizes{App: customformat.Sonarr, GuideID: id, Name: name, Sizes: []guide.QualitySize{{Quality: "webdl-1080p", Max: most}}})
	}
	set("aaa", "series", 1)
	set("bbb", "anime", 2)
	set("ccc", "special", 3)
	s := w.service()
	if d := one(t, s, w, rel(goodName)); d.SizeSet != "" || d.check(CheckSize).Outcome != Skipped {
		t.Errorf("a profile without a guide uses %q", d.SizeSet)
	}
	w.exec("UPDATE quality_profiles SET guide = 'trash' WHERE id = ?", p.ID)
	if d := one(t, s, w, rel(goodName)); d.SizeSet != "anime" || d.check(CheckSize).Outcome != Failed {
		t.Errorf("by library: %q, %+v", d.SizeSet, d.check(CheckSize))
	}
	accept(guide.ItemProfile, "tpl", guide.Profile{App: customformat.Sonarr, GuideID: "tpl", Name: "T", QualitySizes: "ccc"})
	w.exec("UPDATE quality_profiles SET origin = 'trash', guide_id = 'tpl' WHERE id = ?", p.ID)
	if d := one(t, s, w, rel(goodName)); d.SizeSet != "special" {
		t.Errorf("by template: %q", d.SizeSet)
	}
}

func TestDecisionServiceOverrides(t *testing.T) {
	w := newWorld(t)
	w.profile(noAV1)
	s := w.service()
	r := rel(av1Name)
	r.IDs, r.Flags = []metadata.ID{pid(metadata.TVDB, "424536")}, []customformat.Flag{customformat.FlagFreeleech}
	first := one(t, s, w, r, w.eps[0].ID)
	want(t, first.Decision, Rejected, CheckMinScore, Failed, "AV1")
	w.now = testNow.Add(time.Hour)
	o, err := s.Override(w.ctx, first.ID, "I like it")
	w.must(err)
	stored, err := w.store.Get(w.ctx, o.ID)
	w.must(err)
	if stored.Verdict != Override || stored.OverrideOf != first.ID || stored.Overridden.Reason != "I like it" || !stored.At.Equal(w.now) ||
		!reflect.DeepEqual(stored.Release, first.Release) || !reflect.DeepEqual(stored.Want, first.Want) {
		t.Errorf("override %+v", stored)
	}
	refused := func(id uuid.UUID, reason, why string) {
		t.Helper()
		var r *Refused
		if _, err := s.Override(w.ctx, id, reason); !errors.As(err, &r) || !strings.Contains(r.Reason, why) {
			t.Errorf("got %v, want a refusal mentioning %q", err, why)
		}
	}
	refused(first.ID, "again", "already")
	refused(o.ID, "again", "already")

	// What was learned since counts: the ID turns out to be another title's.
	second := one(t, s, w, r)
	w.must(w.meta.Unlink(w.ctx, metadata.Series, pid(metadata.TVDB, "424536"), "wrong"))
	refused(second.ID, "still", "title")
	wrong := one(t, s, w, rel("One.Piece.S01E01.1080p.WEB-DL.AV1-GRP"))
	refused(wrong.ID, "still", "title")
	if _, err := s.Override(w.ctx, db.NewID(), "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("no such decision: %v", err)
	}
}

func TestDecisionServiceNeedsAProfile(t *testing.T) {
	w := newWorld(t)
	s := w.service()
	var r *Refused
	if _, err := s.Decide(w.ctx, Request{TitleID: w.title.ID, Releases: []Release{rel(goodName)}}); !errors.As(err, &r) || !strings.Contains(r.Reason, "quality profile") {
		t.Errorf("title without a profile: %v", err)
	}
	if _, err := s.Test(w.ctx, TestRequest{Release: rel(goodName), Library: metadata.LibraryTV}); !errors.As(err, &r) || !strings.Contains(r.Reason, "quality profile") {
		t.Errorf("library without a profile: %v", err)
	}
}

var testerNames = []string{goodName, av1Name, betterName, "One.Piece.S01E01.1080p.WEB-DL-GRP", "Frieren.Beyond.Journeys.End.S02.1080p.WEB-DL-GRP",
	groupTag + "Sousou no Frieren - 05 (WEB 1080p) [ABCD1234]", "Frieren.Beyond.Journeys.End.S01E01.720p.WEB-DL-GRP", "nonsense", "bad\x00name"}

func TestDecisionTesterMatchesProductionEvaluator(t *testing.T) {
	w := newWorld(t)
	w.profile(noAV1, scored{"H.264", `h\.?264`, 100}, scored{"Good", "GOOD", 300})
	w.file(goodName, "webdl-1080p", 0)
	s := w.service()
	verdicts := map[Verdict]bool{}
	for _, name := range testerNames {
		made := one(t, s, w, rel(name))
		tested, err := s.Test(w.ctx, TestRequest{Release: rel(name), TitleID: w.title.ID})
		w.must(err)
		if !reflect.DeepEqual(tested, made.Decision) {
			t.Errorf("%q: the tester says\n%+v\nand the real decision\n%+v", name, tested, made.Decision)
		}
		verdicts[tested.Verdict] = true
	}
	if len(verdicts) < 3 {
		t.Errorf("the names only give %v", verdicts)
	}

	d, err := s.Test(w.ctx, TestRequest{Release: rel(goodName), Library: metadata.LibraryAnime})
	w.must(err)
	want(t, d, Grabbed, CheckTitle, Skipped, "No title")
	if d.Against != AgainstLibrary || !strings.Contains(d.Reason, "title wasn't checked") {
		t.Errorf("library only: %s, %s", d.Against, d.Reason)
	}
	if _, err := s.Test(w.ctx, TestRequest{Release: rel(goodName)}); err == nil {
		t.Error("neither a title nor a library, and accepted")
	}
	if _, err := s.Test(w.ctx, TestRequest{Release: rel(goodName), TitleID: w.title.ID, Library: metadata.LibraryTV}); err == nil {
		t.Error("a title of another library was accepted")
	}
}

// contents is every row of every table, to see whether anything was written.
func (w *world) contents() map[string]string {
	w.Helper()
	var tables []string
	w.must(w.db.Bun.NewRaw("SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'").Scan(w.ctx, &tables))
	out := map[string]string{}
	for _, t := range tables {
		var rows string
		w.must(w.db.Bun.NewRaw("SELECT COALESCE(string_agg(t::text, E'\n' ORDER BY t::text), '') FROM ? AS t", bun.Ident(t)).Scan(w.ctx, &rows))
		out[t] = rows
	}
	if len(out) < 20 || out["titles"] == "" || out["episodes"] == "" {
		w.Fatalf("fixture: only %d tables read", len(out))
	}
	return out
}

func TestDecisionTesterHasNoPersistenceSideEffects(t *testing.T) {
	w := newWorld(t)
	w.profile(noAV1)
	w.file(goodName, "webdl-1080p", 0)
	s := w.service()
	before := w.contents()
	for _, name := range testerNames {
		r := rel(name)
		r.IDs = []metadata.ID{pid(metadata.TVDB, "5"), pid(metadata.AniDB, "77")}
		_, err := s.Test(w.ctx, TestRequest{Release: r, TitleID: w.title.ID, Want: []uuid.UUID{w.eps[0].ID}})
		w.must(err)
		_, err = s.Test(w.ctx, TestRequest{Release: r, Library: metadata.LibraryAnime})
		w.must(err)
	}
	if after := w.contents(); !reflect.DeepEqual(after, before) {
		t.Error("testing releases changed the database")
	}
	// The check itself notices a write.
	one(t, s, w, rel(goodName))
	if reflect.DeepEqual(w.contents(), before) {
		t.Error("a stored decision went unnoticed")
	}
}

// What ffprobe found in a file counts, not what its name says.
func TestDecisionServiceUsesStoredProbes(t *testing.T) {
	for _, c := range []struct {
		name, file, probe string
		needed            bool // by ffprobe, still
		verdict           Verdict
		reason            string
	}{
		{"AV1 under another name", strings.Replace(goodName, "H.264", "HEVC", 1), `{"video":{"codec":"av1","width":1920,"height":1080}}`, false, NotNeeded, "100 is not higher than 100"},
		{"not read yet", strings.Replace(goodName, "H.264", "HEVC", 1), "", true, Grabbed, "100 is higher than the 0"},
		{"read before it changed", strings.Replace(goodName, "H.264", "HEVC", 1), `{"video":{"codec":"av1","width":1920,"height":1080}}`, true, Grabbed, "100 is higher than the 0"},
		{"not AV1 as the name says", av1Name, `{"video":{"codec":"hevc","width":1920,"height":1080}}`, false, Grabbed, "100 is higher than the 0"},
		{"no video", av1Name, `{"video":null}`, false, NotNeeded, "100 is not higher than 100"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.profile(noAV1, scored{"H.264", `h\.?264`, 100})
			f := w.file(c.file, "webdl-1080p", 0)
			if c.probe != "" {
				_, err := w.db.SQL.ExecContext(w.ctx, "UPDATE media_files SET probe = $1::jsonb, probe_needed = $2 WHERE id = $3", c.probe, c.needed, f.ID)
				w.must(err)
			}
			want(t, one(t, w.service(), w, rel(goodName)).Decision, c.verdict, CheckUpgrade, map[Verdict]CheckOutcome{Grabbed: Passed, NotNeeded: Failed}[c.verdict], c.reason)
		})
	}
}
