package profile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata"
)

type fixture struct {
	*testing.T
	ctx context.Context
	db  *db.DB
	s   *Store
	// def is the default guide the store sees.
	def customformat.Origin
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{T: t, ctx: context.Background(), db: dbtest.Migrated(t), def: customformat.TRaSH}
	f.s = NewStore(f.db, func(context.Context) (customformat.Origin, string, error) { return f.def, "", nil })
	return f
}

func (f *fixture) must(err error) {
	f.Helper()
	if err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) refused(err error, want string) {
	f.Helper()
	var r *Refused
	if !errors.As(err, &r) || !strings.Contains(r.Reason, want) {
		f.Errorf("got %v, want a refusal mentioning %q", err, want)
	}
}

func (f *fixture) exec(q string, args ...any) {
	f.Helper()
	_, err := f.db.Bun.ExecContext(f.ctx, q, args...)
	f.must(err)
}

func (f *fixture) format(o customformat.Origin, guideID, pattern string) customformat.Format {
	f.Helper()
	x := titleFormat(o, guideID, pattern)
	_, err := f.db.Bun.NewInsert().Model(&x).Exec(f.ctx)
	f.must(err)
	return x
}

func (f *fixture) manual(name string, fs ...customformat.Format) Profile {
	f.Helper()
	p := profileWith(customformat.User, fs...)
	p.ID, p.Name = uuid.Nil, name
	p, err := f.s.Create(f.ctx, p)
	f.must(err)
	return p
}

func (f *fixture) title(lib metadata.Library) uuid.UUID {
	f.Helper()
	item, root, id := db.NewID(), db.NewID(), db.NewID()
	f.exec("INSERT INTO metadata_items (id, kind) VALUES (?, ?)", item, lib.Kind())
	f.exec("INSERT INTO root_folders (id, library, path) VALUES (?, ?, ?)", root, lib, "/data/"+root.String())
	f.exec(`INSERT INTO titles (id, item_id, kind, library, source_provider, source_id, name, sort_name, path, root_folder_id, tracked, track_new)
		VALUES (?, ?, ?, ?, 'tmdb', '1', 'Dark', 'dark', ?, ?, true, true)`, id, item, lib.Kind(), lib, "/data/"+root.String()+"/x", root)
	return id
}

func TestStoreManualProfile(t *testing.T) {
	f := newFixture(t)
	a, b := f.format(customformat.TRaSH, "a", "a"), f.format(customformat.User, "", "b")
	p := profileWith(customformat.User, a, b)
	p.ID, p.Prefer = uuid.Nil, ""
	p.Delay = Delay{Prefer: Usenet, UsenetMinutes: 5, TorrentMinutes: 60}
	p.Settings.Language = "german"
	p.SetScore(b.ID, ptr(0))
	made, err := f.s.Create(f.ctx, p)
	f.must(err)
	if made.ID.Version() != 7 || made.Revision != 1 || made.Prefer != customformat.TRaSH {
		t.Errorf("%+v", made)
	}
	got, err := f.s.Get(f.ctx, made.ID)
	f.must(err)
	if !same(got, made) || got.Delay != p.Delay || got.ScoreOf(b.ID).User == nil || !same(got.Settings, p.Settings) {
		t.Errorf("read back\n%+v, want\n%+v", got, made)
	}

	up, err := f.s.Update(f.ctx, made.ID, func(p *Profile) error {
		p.Name, p.Settings.MinScore = "Mine", -50
		p.SetScore(b.ID, nil)
		return nil
	})
	f.must(err)
	got, err = f.s.Get(f.ctx, made.ID)
	f.must(err)
	if !same(got, up) || got.Revision != 2 || got.Name != "Mine" || len(got.Scores) != 1 {
		t.Errorf("after an update: %+v", got)
	}
	up, err = f.s.Update(f.ctx, made.ID, func(*Profile) error { return nil })
	if f.must(err); up.Revision != 2 {
		t.Error("nothing changed, but the revision did")
	}

	// Changing the default guide changes no profile.
	f.def = customformat.Dictionarry
	up, err = f.s.Update(f.ctx, made.ID, func(p *Profile) error { p.Settings.MinScore = 0; return nil })
	if f.must(err); up.Prefer != customformat.TRaSH {
		t.Error("the preferred guide followed the default")
	}
	if other := f.manual("Other"); other.Prefer != customformat.TRaSH { // set by profileWith
		t.Error("Prefer was overruled")
	}
	p.Scores, p.Name = nil, "New"
	made, err = f.s.Create(f.ctx, p)
	if f.must(err); made.Prefer != customformat.Dictionarry {
		t.Error("a new profile should use the default guide of now")
	}
	list, err := f.s.List(f.ctx, customformat.Sonarr)
	if f.must(err); len(list) != 3 || list[0].Name != "Mine" {
		t.Errorf("list: %+v", list)
	}

	f.must(f.s.Delete(f.ctx, made.ID))
	if _, err := f.s.Get(f.ctx, made.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted: %v", err)
	}
	if err := f.s.Delete(f.ctx, made.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted twice: %v", err)
	}
}

func TestStoreRefuses(t *testing.T) {
	f := newFixture(t)
	a := f.format(customformat.TRaSH, "a", "a")
	p := f.manual("P", a)
	for want, change := range map[string]func(*Profile){
		"above the upgrade-until score": func(p *Profile) { p.Settings.MinScore = 99999 },
		"upgrade until":                 func(p *Profile) { p.Settings.UpgradeUntil = "sdtv" },
		"twice":                         func(p *Profile) { p.Settings.Qualities[0].Qualities[1] = "sdtv" },
		"delay":                         func(p *Profile) { p.Delay.UsenetMinutes = -1 },
		"doesn't exist":                 func(p *Profile) { p.SetScore(db.NewID(), ptr(1)) },
		"don't overlap": func(p *Profile) {
			b := f.format(customformat.Dictionarry, db.NewID().String(), "other")
			p.MixGuides = true
			p.SetScore(b.ID, ptr(1))
			p.Choose([]uuid.UUID{a.ID, b.ID}, []uuid.UUID{a.ID})
		},
	} {
		_, err := f.s.Update(f.ctx, p.ID, func(p *Profile) error { change(p); return nil })
		f.refused(err, want)
	}
	if _, err := f.s.Update(f.ctx, p.ID, func(p *Profile) error { p.App = customformat.Radarr; return nil }); err == nil {
		t.Error("a profile changed app")
	}
	if _, err := f.s.Update(f.ctx, p.ID, func(p *Profile) error { p.Origin, p.GuideID = "trash", "x"; return nil }); err == nil {
		t.Error("an update linked a profile to a guide")
	}
	got, err := f.s.Get(f.ctx, p.ID)
	if f.must(err); !same(got, p) {
		t.Errorf("a refused change was saved: %+v", got)
	}
	g := profileWith(customformat.TRaSH, a)
	if _, err := f.s.Create(f.ctx, g); err == nil {
		t.Error("the store made a guide's profile without checking the template")
	}
}

func TestAssignments(t *testing.T) {
	f := newFixture(t)
	tv, movies := f.manual("TV"), profileWith(customformat.User)
	movies.App, movies.Name = customformat.Radarr, "Films"
	movies, err := f.s.Create(f.ctx, movies)
	f.must(err)
	show, anime, film := f.title(metadata.LibraryTV), f.title(metadata.LibraryAnime), f.title(metadata.LibraryMovies)

	if _, _, err := f.s.ForTitle(f.ctx, show); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "TV has no default") {
		t.Errorf("no profile at all: %v", err)
	}
	f.must(f.s.SetLibraryDefault(f.ctx, metadata.LibraryTV, &tv.ID))
	f.must(f.s.SetLibraryDefault(f.ctx, metadata.LibraryMovies, &movies.ID))
	f.refused(f.s.SetLibraryDefault(f.ctx, metadata.LibraryAnime, &movies.ID), "for movies, but Anime needs one for series")
	f.refused(f.s.AssignTitles(f.ctx, []uuid.UUID{show, film}, &tv.ID), "for series")
	if p, by, err := f.s.ForTitle(f.ctx, show); err != nil || p.ID != tv.ID || by != ByLibrary {
		t.Errorf("the library's default: %s %s %v; a refused batch must assign nothing", p.Name, by, err)
	}
	own := f.manual("Own")
	f.must(f.s.AssignTitles(f.ctx, []uuid.UUID{show, anime, show}, &own.ID))
	if p, by, err := f.s.ForTitle(f.ctx, show); err != nil || p.ID != own.ID || by != ByTitle {
		t.Errorf("its own: %s %s %v", p.Name, by, err)
	}
	f.refused(f.s.Delete(f.ctx, own.ID), "2 titles use it")
	f.refused(f.s.Delete(f.ctx, tv.ID), "the default of TV")
	f.exec("DELETE FROM titles WHERE id = ?", anime)
	f.refused(f.s.Delete(f.ctx, own.ID), "1 title uses it")
	f.must(f.s.AssignTitles(f.ctx, []uuid.UUID{show}, nil))
	f.must(f.s.Delete(f.ctx, own.ID))
	f.must(f.s.SetLibraryDefault(f.ctx, metadata.LibraryTV, nil))
	defaults, err := f.s.LibraryDefaults(f.ctx)
	if f.must(err); len(defaults) != 1 || defaults[metadata.LibraryMovies] != movies.ID {
		t.Errorf("defaults: %v", defaults)
	}
	f.refused(f.s.AssignTitles(f.ctx, []uuid.UUID{db.NewID()}, &tv.ID), "isn't in your libraries")
	if err := f.s.AssignTitles(f.ctx, []uuid.UUID{show}, &own.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("assigning a deleted profile: %v", err)
	}
}

// The database itself refuses what the Go code should never try.
func TestConstraints(t *testing.T) {
	f := newFixture(t)
	a := f.format(customformat.TRaSH, "a", "a")
	p := f.manual("P", a)
	film := f.title(metadata.LibraryMovies)
	for _, q := range []string{
		"DELETE FROM custom_formats",
		"UPDATE quality_profile_scores SET guide_score = NULL, user_score = NULL",
		"UPDATE quality_profile_scores SET app = 'radarr'",
		"UPDATE quality_profiles SET origin = 'trash'",
		"UPDATE quality_profiles SET edits = '{}'",
		"UPDATE quality_profiles SET delay_usenet = -1",
		"UPDATE quality_profiles SET prefer = 'sonarr'",
		"UPDATE quality_profiles SET name = ' '",
		fmt.Sprintf("INSERT INTO library_profiles (library, app, profile_id) VALUES ('movies', 'sonarr', '%s')", p.ID),
		fmt.Sprintf("INSERT INTO library_profiles (library, app, profile_id) VALUES ('movies', 'radarr', '%s')", p.ID),
		fmt.Sprintf("INSERT INTO title_profiles (title_id, title_kind, app, profile_id) VALUES ('%s', 'movie', 'sonarr', '%s')", film, p.ID),
		fmt.Sprintf("INSERT INTO title_profiles (title_id, title_kind, app, profile_id) VALUES ('%s', 'series', 'sonarr', '%s')", film, p.ID),
		fmt.Sprintf("INSERT INTO quality_profile_choices (profile_id, format_id, app, choice_id, scoring) VALUES ('%s', '%s', 'sonarr', '%[1]s', true)", p.ID, db.NewID()),
	} {
		if _, err := f.db.Bun.ExecContext(f.ctx, q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
}

func TestConcurrentUpdatesAllCount(t *testing.T) {
	f := newFixture(t)
	p := f.manual("P")
	const n = 12
	formats := make([]customformat.Format, n)
	for i := range formats {
		formats[i] = f.format(customformat.User, "", fmt.Sprintf("p%d", i))
	}
	var wg sync.WaitGroup
	for _, x := range formats {
		wg.Go(func() {
			if _, err := f.s.Update(f.ctx, p.ID, func(p *Profile) error { p.SetScore(x.ID, ptr(1)); return nil }); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := f.s.Get(f.ctx, p.ID)
	if f.must(err); len(got.Scores) != n || got.Revision != n+1 {
		t.Errorf("%d scores at revision %d: an update was lost", len(got.Scores), got.Revision)
	}
}

func TestStaleSaveAndRecalculate(t *testing.T) {
	f := newFixture(t)
	a, b := f.format(customformat.TRaSH, "a", "av1"), f.format(customformat.Dictionarry, "b", "vp9")
	p := f.manual("P", a, b)
	err := f.s.write(f.ctx, func(ctx context.Context, tx *Tx) error {
		old := p.Clone()
		old.Revision = 0
		_, err := tx.Save(ctx, old)
		return err
	})
	if !errors.Is(err, ErrStale) {
		t.Errorf("a stale copy was saved: %v", err)
	}
	b.Edits = &customformat.Edits{Conditions: a.Definition.Conditions}
	f.must(f.s.write(f.ctx, func(ctx context.Context, tx *Tx) error {
		if _, err := tx.db.NewUpdate().Model(&b).Column("edits").WherePK().Exec(ctx); err != nil {
			return err
		}
		return tx.Recalculate(ctx)
	}))
	got, err := f.s.Get(f.ctx, p.ID)
	if f.must(err); len(got.Overlaps) != 1 || got.Overlaps[0].Scoring[0] != a.ID {
		t.Errorf("the edited format now overlaps: %+v", got.Overlaps)
	}
	w, err := f.s.Warnings(f.ctx, got, nil)
	if f.must(err); len(w) != 1 || w[0].Kind != WarnScale {
		t.Errorf("warnings: %+v", w)
	}
}

func TestFormatsKeepToOneGuide(t *testing.T) {
	f := newFixture(t)
	a, b, own := f.format(customformat.TRaSH, "a", "a"), f.format(customformat.Dictionarry, "b", "b"), f.format(customformat.User, "", "c")
	offered := func(guides ...customformat.Origin) (ids []uuid.UUID) {
		fs, err := f.s.Formats(f.ctx, customformat.Sonarr, guides...)
		f.must(err)
		for _, x := range fs {
			ids = append(ids, x.ID)
		}
		return ids
	}
	if got := offered(customformat.TRaSH); !slices.Equal(got, []uuid.UUID{a.ID, own.ID}) {
		t.Errorf("one guide and your own: %v", got)
	}
	if got := offered(); !slices.Equal(got, []uuid.UUID{own.ID}) {
		t.Errorf("only your own: %v", got)
	}
	if got := offered(customformat.Guides...); len(got) != 3 {
		t.Errorf("all: %v", got)
	}

	// Either guide will do for a profile, but not both by accident.
	p := f.manual("P", b, own)
	if p.MixGuides {
		t.Fatal("one guide isn't a mix")
	}
	add := func(p *Profile) error { p.SetScore(a.ID, ptr(0)); return nil }
	_, err := f.s.Update(f.ctx, p.ID, add)
	f.refused(err, "turn on mixing guides")
	mixed, err := f.s.Update(f.ctx, p.ID, func(p *Profile) error { p.MixGuides = true; return add(p) })
	if f.must(err); len(mixed.Scores) != 3 {
		t.Errorf("%+v", mixed)
	}
	if got, err := f.s.Get(f.ctx, p.ID); err != nil || !got.MixGuides {
		t.Errorf("the choice isn't stored: %v", err)
	}
	_, err = f.s.Update(f.ctx, p.ID, func(p *Profile) error { p.MixGuides = false; return nil })
	f.refused(err, "turn on mixing guides")

	// One guide's formats are on that guide's scale, whatever the default is.
	w, err := f.s.Warnings(f.ctx, p, nil)
	if f.must(err); len(w) != 0 {
		t.Errorf("warned about a profile of one guide: %+v", w)
	}
}

func TestManualProfileUpdateRejectsUnreviewedGuideSwitch(t *testing.T) {
	f := newFixture(t)
	a, b, own := f.format(customformat.TRaSH, "a", "a"), f.format(customformat.Dictionarry, "b", "b"), f.format(customformat.User, "", "c")
	p := f.manual("P", a, own)
	to := func(mix bool, trash, dict *int) (Profile, error) {
		return f.s.Update(f.ctx, p.ID, func(p *Profile) error {
			p.MixGuides = mix
			p.SetScore(a.ID, trash)
			p.SetScore(b.ID, dict)
			return nil
		})
	}
	const want = "can't be switched to Dictionarry"
	for _, mix := range []bool{false, true} {
		_, err := to(mix, nil, ptr(1))
		f.refused(err, want)
	}
	if got, err := f.s.Get(f.ctx, p.ID); err != nil || !same(got, p) {
		t.Errorf("a refused switch changed the profile: %+v %v", got, err)
	}
	// Nor in two steps: by mixing, or by taking the guide's formats out.
	_, err := to(true, ptr(1), ptr(1))
	f.must(err)
	_, err = to(true, nil, ptr(1))
	f.refused(err, want)
	_, err = to(false, nil, nil)
	f.must(err)
	_, err = to(false, nil, ptr(1))
	f.refused(err, want)
	_, err = to(false, ptr(3), nil)
	f.must(err) // back to its own guide
}

func TestSingleGuideProfileRejectsImplicitMixing(t *testing.T) {
	f := newFixture(t)
	a, b := f.format(customformat.TRaSH, "a", "a"), f.format(customformat.Dictionarry, "b", "b")
	p := f.manual("P", a)
	add := func(p *Profile) error { p.SetScore(b.ID, ptr(0)); return nil }
	_, err := f.s.Update(f.ctx, p.ID, add)
	f.refused(err, "turn on mixing guides")
	_, err = f.s.Update(f.ctx, p.ID, func(p *Profile) error { p.MixGuides = true; return add(p) })
	f.must(err)
	_, err = f.s.Update(f.ctx, p.ID, func(p *Profile) error { p.MixGuides = false; return nil })
	f.refused(err, "turn on mixing guides")
}

func TestSingleGuideProfileAllowsUserFormats(t *testing.T) {
	f := newFixture(t)
	for _, g := range customformat.Guides {
		p := f.manual("P", f.format(g, "a", "a"), f.format(customformat.User, "", "b"))
		x := f.format(customformat.User, "", "c")
		p, err := f.s.Update(f.ctx, p.ID, func(p *Profile) error { p.SetScore(x.ID, ptr(-10000)); return nil })
		if f.must(err); p.MixGuides || len(p.Scores) != 3 {
			t.Errorf("%s: %+v", g, p)
		}
	}
}

// Prefer is about overlaps, and says nothing about the guide in use.
func TestGuideIsNotPrefer(t *testing.T) {
	f := newFixture(t)
	a, b, own := f.format(customformat.TRaSH, "a", "a"), f.format(customformat.Dictionarry, "b", "b"), f.format(customformat.User, "", "c")
	check := func(p Profile, on customformat.Origin, uses ...customformat.Origin) {
		t.Helper()
		if got, err := f.s.GuidesUsed(f.ctx, p); err != nil || !slices.Equal(got, uses) || p.Guide != on {
			t.Errorf("built on %q, uses %v %v; want %q, %v", p.Guide, got, err, on, uses)
		}
	}
	p := f.manual("Mine", own)
	check(p, "")
	p, err := f.s.Update(f.ctx, p.ID, func(p *Profile) error {
		p.Prefer, p.Guide = customformat.Dictionarry, customformat.Dictionarry // Guide isn't the caller's to set
		p.SetScore(a.ID, ptr(1))
		return nil
	})
	f.must(err)
	check(p, customformat.TRaSH, customformat.TRaSH)
	p, err = f.s.Update(f.ctx, p.ID, func(p *Profile) error { p.MixGuides = true; p.SetScore(b.ID, ptr(1)); return nil })
	f.must(err)
	check(p, customformat.TRaSH, customformat.Guides...)
}
