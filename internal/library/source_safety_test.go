package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
)

// Regression tests for Codex's review of PR #26 at 85f7279.

// --- One title or two ---

// record replaces what a provider says about a series.
func (f *evidenceFixture) record(id metadata.ID, name string, year int, ids ...metadata.ID) {
	f.meta.titles[nsKey{metadata.Series, id}] = metadata.Title{Name: name, Year: year, IDs: ids, Status: metadata.StatusEnded, EpisodeCount: 16}
}

func TestProviderSameYearUnrelatedNamesAreNotCorroboration(t *testing.T) {
	if alike(metadata.Title{Name: "Winter Letter", Year: 2020}, metadata.Title{Name: "Summer Crimes", Year: 2020}) {
		t.Error("the same year alone made two names one title")
	}
	if alike(metadata.Title{Name: "Winter Letter", Year: 2020}, metadata.Title{Name: "Summer Crimes"}) {
		t.Error("an unknown year made two names one title")
	}
	f := newEvidenceFixture(t)
	f.record(tmdb("8801"), "Summer Crimes", 2020)
	f.meta.names["Winter Letter"] = f.meta.names["Winter Letter"][:1] // found at TVDB alone
	// TVDB lists no episodes, so the wrong record would be welcome.
	r := f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E01.mkv")
	if !strings.Contains(strings.Join(r.Notes, "\n"), "Summer Crimes (2020)") {
		t.Errorf("notes %q don't name the odd link", r.Notes)
	}
}

func TestProviderSameNameInDifferentYearsNeedsReview(t *testing.T) {
	f := newEvidenceFixture(t)
	f.record(tmdb("8801"), "Winter Letter", 1996)
	f.meta.names["Winter Letter"] = f.meta.names["Winter Letter"][:1]
	r := f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E01.mkv")
	if !strings.Contains(strings.Join(r.Notes, "\n"), "Winter Letter (1996)") {
		t.Errorf("notes %q don't name the odd link", r.Notes)
	}
	_, err := f.svc.PreviewSource(f.ctx, r.Title.ID, tmdb("8801"), "")
	wantRefused(t, err, "Winter Letter (1996)")
}

func TestProviderIDsBothRecordsGiveCorroborateATranslatedName(t *testing.T) {
	imdb := pid(metadata.IMDb, "tt0008801")
	for _, c := range []struct {
		name       string
		tvdb, tmdb []metadata.ID
		year       int
		want       bool
	}{
		{"each names the other", []metadata.ID{tmdb("8801")}, []metadata.ID{tvdb("8001")}, 2020, true},
		{"both give one IMDb ID", []metadata.ID{tmdb("8801"), imdb}, []metadata.ID{imdb}, 2020, true},
		{"only one names the other", []metadata.ID{tmdb("8801")}, nil, 2020, false},
		{"each names the other, but name and year both differ", []metadata.ID{tmdb("8801")}, []metadata.ID{tvdb("8001")}, 1996, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newEvidenceFixture(t)
			f.record(tvdb("8001"), "Winter Letter", 2020, c.tvdb...)
			f.record(tmdb("8801"), "겨울 편지", c.year, c.tmdb...)
			want := tvdb("8001")
			if c.want {
				want = tmdb("8801")
			}
			f.meta.names["Winter Letter"] = f.meta.names["Winter Letter"][:1] // found at TVDB alone
			f.mustAdopt(t, f.tv, "Winter Letter (2020)", want, "x - S01E01.mkv")
		})
	}
}

func TestSourceChangeSameYearWronglyLinkedIDRenamesNothing(t *testing.T) {
	f := newEvidenceFixture(t)
	f.meta.episodes[tvdb("8001")] = seasons(run("t", 1, 16, date(2020, 1, 1))...)
	f.record(tmdb("8801"), "Summer Crimes", 2020)
	ti := *f.mustAdopt(t, f.tv, "Winter Letter {tvdb-8001}", tvdb("8001"), "x - S01E01.mkv").Title
	p, err := f.svc.PreviewSource(f.ctx, ti.ID, tmdb("8801"), "")
	wantRefused(t, err, "Summer Crimes (2020)")
	wantRefused(t, f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("8801"), Token: p.Token}), "Summer Crimes (2020)")
	f.wantUnchanged(t, ti)
}

// --- Episodes ---

func TestSourceChangeConflictingNamedEpisodesDoNotUseNumberAlone(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	have := []Episode{
		{ID: a, Season: 1, Number: 1, SourceID: "old1", Name: "The Beginning"},
		{ID: b, Season: 1, Number: 2, SourceID: "old2", Name: "The Missing Letter"},
		{ID: c, Season: 1, Number: 3, SourceID: "old3", Name: "Episode 3"},
	}
	in := []metadata.Episode{
		{Season: 1, Number: 1, SourceID: "new1", Name: "The Beginning"},
		{Season: 1, Number: 2, SourceID: "new2", Name: "A Different Story"},
		{Season: 1, Number: 3, SourceID: "new3", Name: "Third Time"},
	}
	got := mapEpisodes(nil, tvdb("1"), tmdb("2"), have, in, 0)
	if m := got[b]; len(m.to) > 0 || !strings.Contains(m.reason, "A Different Story") {
		t.Errorf("episodes of different names: %+v", m)
	}
	if m := got[c]; !slices.Equal(m.to, []int{2}) {
		t.Errorf("a name that says nothing is no contradiction: %+v", m)
	}
}

func TestSourceChangeAnimeListConflictsWithUniqueEpisodeNameOnSameDay(t *testing.T) {
	f := newEvidenceFixture(t)
	day := date(2018, 4, 15)
	e := Episode{ID: uuid.New(), Season: 1, Number: 3, SourceID: "s", Name: "The Missing Letter", Aired: day}
	// The lists put S01E03 at TMDB's S02E01. That aired the same day, but the
	// name is another episode's.
	in := []metadata.Episode{
		{Season: 1, Number: 3, SourceID: "m3", Name: "The Missing Letter", Aired: day},
		{Season: 2, Number: 1, SourceID: "m4", Name: "A Different Story", Aired: day},
	}
	m := mapEpisodes(f.meta.ix, tvdb("6000"), tmdb("6600"), []Episode{e}, in, 0)[e.ID]
	if len(m.to) > 0 || !strings.Contains(m.reason, "anime lists") {
		t.Errorf("placed %+v", m)
	}
	// Without a name to contradict them, the lists decide.
	e.Name = ""
	if m := mapEpisodes(f.meta.ix, tvdb("6000"), tmdb("6600"), []Episode{e}, in, 0)[e.ID]; !slices.Equal(m.to, []int{1}) {
		t.Errorf("without a name: %+v", m)
	}
}

// --- The folder ---

func (f *evidenceFixture) wantUnchanged(t *testing.T, ti Title) {
	t.Helper()
	now, err := f.lib.Title(f.ctx, ti.ID)
	if err != nil {
		t.Fatal(err)
	}
	if now.Source() != ti.Source() || now.Path != ti.Path {
		t.Errorf("changed to %s at %s", now.Source(), now.Path)
	}
}

func mustRename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

func wantDir(t *testing.T, p string) {
	t.Helper()
	if fi, err := os.Lstat(p); err != nil || !fi.IsDir() {
		t.Errorf("%s isn't a folder: %v", p, err)
	}
}

// interrupted plans a change of a title with one file, and applies it after
// swap has left the disk as if Curator had been stopped.
func (f *evidenceFixture) interrupted(t *testing.T, swap func(p SourcePlan)) (Title, error) {
	t.Helper()
	ti := f.splitTitle(t, "a - S01E03.mkv")
	p := f.plan(t, ti, tmdb("6600"))
	swap(p)
	return ti, f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token})
}

func TestSourceChangeRecoveryRefusesSymlinkedDestination(t *testing.T) {
	f := newEvidenceFixture(t)
	outside := filepath.Join(t.TempDir(), "moved")
	ti, err := f.interrupted(t, func(p SourcePlan) {
		mustRename(t, p.Folder, outside)
		if err := os.Symlink(outside, p.NewFolder); err != nil {
			t.Fatal(err)
		}
	})
	wantRefused(t, err, "Split Show [tmdbid-6600]")
	f.wantUnchanged(t, ti)
}

func TestSourceChangeRecoveryRefusesUnrelatedSameSizeFile(t *testing.T) {
	f := newEvidenceFixture(t)
	ti, err := f.interrupted(t, func(p SourcePlan) {
		mustRename(t, p.Folder, filepath.Join(t.TempDir(), "moved")) // still there, so no inode is reused
		touch(t, p.NewFolder, "a - S01E03.mkv")
	})
	wantRefused(t, err, "rename it back")
	f.wantUnchanged(t, ti)
}

func TestSourceChangeRecoveryRefusesAnotherFolderWithTheSameFiles(t *testing.T) {
	f := newEvidenceFixture(t)
	ti, err := f.interrupted(t, func(p SourcePlan) {
		moved := filepath.Join(t.TempDir(), "moved")
		mustRename(t, p.Folder, moved)
		if err := os.Mkdir(p.NewFolder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(filepath.Join(moved, "a - S01E03.mkv"), filepath.Join(p.NewFolder, "a - S01E03.mkv")); err != nil {
			t.Fatal(err)
		}
	})
	wantRefused(t, err, "rename it back")
	f.wantUnchanged(t, ti)
}

func TestSourceChangeRecoveryRefusesAReplacedFile(t *testing.T) {
	f := newEvidenceFixture(t)
	ti, err := f.interrupted(t, func(p SourcePlan) {
		mustRename(t, p.Folder, p.NewFolder)
		// Another file of the same name, size and time.
		file := filepath.Join(p.NewFolder, "a - S01E03.mkv")
		fi, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		mustRename(t, file, filepath.Join(t.TempDir(), "a.mkv"))
		touch(t, p.NewFolder, "a - S01E03.mkv")
		if err := os.Chtimes(file, fi.ModTime(), fi.ModTime()); err != nil {
			t.Fatal(err)
		}
	})
	wantRefused(t, err, "rename it back")
	f.wantUnchanged(t, ti)
}

func TestSourceChangeRecoveryRefusesSymlinkedChild(t *testing.T) {
	f := newEvidenceFixture(t)
	ti, err := f.interrupted(t, func(p SourcePlan) {
		mustRename(t, p.Folder, p.NewFolder)
		file, outside := filepath.Join(p.NewFolder, "a - S01E03.mkv"), filepath.Join(t.TempDir(), "a.mkv")
		mustRename(t, file, outside)
		if err := os.Symlink(outside, file); err != nil {
			t.Fatal(err)
		}
	})
	wantRefused(t, err, "rename it back")
	f.wantUnchanged(t, ti)
}

func TestSourceChangeRecoveryChecksNFOsAtTheNewFolder(t *testing.T) {
	f := newEvidenceFixture(t)
	ti, err := f.interrupted(t, func(p SourcePlan) {
		mustRename(t, p.Folder, p.NewFolder)
		putTestNFO(t, p.NewFolder, "tvshow.nfo", `<tvshow><title>Breaking Bad</title><uniqueid type="tvdb">81189</uniqueid></tvshow>`)
	})
	wantRefused(t, err, "Breaking Bad")
	f.wantUnchanged(t, ti)
}

func TestSourceChangeNewPreviewNeverTakesOverARenamedFolder(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E03.mkv")
	p := f.plan(t, ti, tmdb("6600"))
	mustRename(t, p.Folder, p.NewFolder)
	_, err := f.svc.PreviewSource(f.ctx, ti.ID, tmdb("6600"), "")
	wantRefused(t, err, "rename it back")
	mustRename(t, p.NewFolder, filepath.Join(t.TempDir(), "gone"))
	_, err = f.svc.PreviewSource(f.ctx, ti.ID, tmdb("6600"), "")
	wantRefused(t, err, "isn't there")
}

func TestSourceChangeRefusesNonDirectorySource(t *testing.T) {
	for _, kind := range []string{"file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			f := newEvidenceFixture(t)
			ti, err := f.interrupted(t, func(p SourcePlan) {
				moved := filepath.Join(t.TempDir(), "moved")
				mustRename(t, p.Folder, moved)
				var err error
				if kind == "file" {
					err = os.WriteFile(p.Folder, []byte("not a folder"), 0o600)
				} else {
					err = os.Symlink(moved, p.Folder)
				}
				if err != nil {
					t.Fatal(err)
				}
			})
			wantRefused(t, err, "isn't a folder")
			f.wantUnchanged(t, ti)
			if _, err := os.Lstat(filepath.Join(f.anime, "Split Show [tmdbid-6600]")); !os.IsNotExist(err) {
				t.Errorf("it was renamed: %v", err)
			}
		})
	}
}

func TestSourceChangeAtomicRenameCollisionLeavesBothFolders(t *testing.T) {
	f := newEvidenceFixture(t)
	// Plain rename(2) replaces an empty folder.
	ti, err := f.interrupted(t, func(p SourcePlan) {
		if err := os.Mkdir(p.NewFolder, 0o755); err != nil {
			t.Fatal(err)
		}
	})
	wantRefused(t, err, "already exists")
	f.wantUnchanged(t, ti)
	wantDir(t, ti.Path)
	wantDir(t, filepath.Join(f.anime, "Split Show [tmdbid-6600]"))

	root := t.TempDir()
	from, to := filepath.Join(root, "from"), filepath.Join(root, "to")
	for _, d := range []string{from, to} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := renameNoReplace(from, to); !errors.Is(err, os.ErrExist) {
		t.Errorf("rename over an empty folder: %v", err)
	}
	wantDir(t, from)
	wantDir(t, to)
}

func TestSourceChangeRenameNeverReplacesAFolderMadeMeanwhile(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "from"), filepath.Join(root, "to")
	for i := range 3000 {
		if err := os.Mkdir(from, 0o755); err != nil {
			t.Fatal(err)
		}
		made := make(chan error)
		go func() { made <- os.Mkdir(to, 0o755) }()
		renamed := renameNoReplace(from, to)
		if made := <-made; made == nil && renamed == nil {
			t.Fatalf("round %d: the rename replaced a new folder", i)
		}
		_ = os.Remove(from)
		_ = os.Remove(to)
	}
}

func TestSourceChangeRollbackDoesNotReplaceExistingFolder(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E03.mkv")
	p := f.plan(t, ti, tmdb("6600"))
	mustRename(t, p.Folder, p.NewFolder)
	if err := os.Mkdir(p.Folder, 0o755); err != nil { // someone made it anew
		t.Fatal(err)
	}
	cause := errors.New("saving failed")
	err := f.svc.undoMove(f.ctx, p, cause)
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "couldn't be renamed back") {
		t.Errorf("undo says %v", err)
	}
	wantDir(t, p.Folder)
	if _, err := os.Stat(filepath.Join(p.NewFolder, "a - S01E03.mkv")); err != nil {
		t.Error(err)
	}
	// With the name free again, it goes back.
	if err := os.Remove(p.Folder); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.undoMove(f.ctx, p, cause); err != cause {
		t.Errorf("undo says %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.Folder, "a - S01E03.mkv")); err != nil {
		t.Error(err)
	}
}

func TestSourceChangeFailedSaveRenamesTheFolderBack(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E03.mkv")
	p := f.plan(t, ti, tmdb("6600"))
	// The database refuses the change only when it's committed.
	for _, q := range []string{
		`CREATE FUNCTION refuse_source() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'disk full'; END $$`,
		`CREATE CONSTRAINT TRIGGER refuse_source AFTER UPDATE ON titles DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_source()`,
	} {
		if _, err := f.db.Bun.ExecContext(f.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("change says %v", err)
	}
	f.wantUnchanged(t, ti)
	if _, err := os.Stat(filepath.Join(ti.Path, "a - S01E03.mkv")); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(p.NewFolder); !os.IsNotExist(err) {
		t.Errorf("the new folder is still there: %v", err)
	}
}

// The last check, just before the rename, stands on its own.
func TestSourceChangeMoveChecksTheFolderItself(t *testing.T) {
	root := t.TempDir()
	from, to, away := filepath.Join(root, "show [tvdbid-1]"), filepath.Join(root, "show [tmdbid-2]"), filepath.Join(t.TempDir(), "away")
	touch(t, from, "episode.mkv")
	files := []MediaFile{{Path: filepath.Join(from, "episode.mkv")}}
	was, _, err := folderIdentity(from, from, files)
	if err != nil {
		t.Fatal(err)
	}
	move := func(files []MediaFile, was string) error {
		t.Helper()
		renamed, err := moveFolder(NewConfiner(root), from, to, files, was)
		if renamed && err != nil {
			t.Errorf("renamed, but %v", err)
		}
		return err
	}
	wantRefused(t, move(files, was+"x"), "preview again")
	wantDir(t, from)
	mustRename(t, from, away)
	if err := os.Symlink(away, to); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, move(files, was), "isn't a folder")
	if err := os.Remove(to); err != nil {
		t.Fatal(err)
	}
	mustRename(t, away, to)
	if err := move(files, was); err != nil {
		t.Errorf("the very folder, renamed before: %v", err)
	}
	// Without recorded files there's too little to go by.
	was, _, err = folderIdentity(to, from, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantRefused(t, move(nil, was), "rename it back")
}

func TestSourceChangeRollbackLeavesAnotherFolderAlone(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E03.mkv")
	p := f.plan(t, ti, tmdb("6600"))
	mustRename(t, p.Folder, filepath.Join(t.TempDir(), "moved"))
	touch(t, p.NewFolder, "a - S01E03.mkv")
	if err := f.svc.undoMove(f.ctx, p, errors.New("saving failed")); err == nil || !strings.Contains(err.Error(), "couldn't be renamed back") {
		t.Errorf("undo says %v", err)
	}
	wantDir(t, p.NewFolder)
}

func TestSourceChangeOfAMissingFolderIsRefused(t *testing.T) {
	f := newEvidenceFixture(t)
	// No tag in the name, so nothing would be renamed. But its NFOs can't be read.
	ti := *f.mustAdopt(t, f.tv, "Winter Letter (2020)", tmdb("8801"), "x - S01E01.mkv").Title
	f.meta.episodes[tvdb("8001")] = seasons(run("t", 1, 16, date(2020, 1, 1))...)
	mustRename(t, ti.Path, filepath.Join(t.TempDir(), "away"))
	_, err := f.svc.PreviewSource(f.ctx, ti.ID, tvdb("8001"), "")
	wantRefused(t, err, "is mounted")
}

// --- The preview's token ---

func TestSourceChangeMappingRefreshInvalidatesPreview(t *testing.T) {
	// Also when the episode that goes elsewhere has no file: its Tracked
	// choice moves with it.
	for _, file := range []string{"a - S01E03.mkv", "a - S01E01.mkv"} {
		t.Run(file, func(t *testing.T) {
			f := newEvidenceFixture(t)
			// Two episodes aired on one day. Only the lists know which is S01E03.
			f.meta.episodes[tmdb("6600")] = seasons(append(run("m1", 1, 2, date(2018, 4, 1)),
				ep(1, 3, "m1-3", date(2018, 4, 15)), ep(2, 1, "m2-1", date(2018, 4, 15)))...)
			ti := f.splitTitle(t, file)
			p := f.plan(t, ti, tmdb("6600"))
			// The next refresh brings lists without this show.
			svc, err := NewService(ServiceConfig{Store: f.lib, Metadata: f.meta, Items: f.fixture.meta, Anime: fakeLists{}, Now: func() time.Time { return now }})
			if err != nil {
				t.Fatal(err)
			}
			f.svc = svc
			if again := f.plan(t, ti, tmdb("6600")); (outcomes(again) == outcomes(p)) != (file == "a - S01E01.mkv") {
				t.Fatalf("%s became %s", outcomes(p), outcomes(again))
			}
			wantRefused(t, f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token}), "preview")
			f.wantUnchanged(t, ti)
			wantDir(t, ti.Path)
		})
	}
}

func TestSourceChangeFilePathOrSizeChangeInvalidatesPreview(t *testing.T) {
	for _, c := range []struct{ name, sql string }{
		{"nothing", ""},
		{"path", "UPDATE media_files SET path = path || '.mkv' WHERE title_id = ?"},
		{"size", "UPDATE media_files SET size = size + 1 WHERE title_id = ?"},
		{"missing", "UPDATE media_files SET missing_since = now() WHERE title_id = ?"},
		{"unmatched", "UPDATE unmatched SET reason = 'another' WHERE title_id = ?"},
	} {
		for _, kind := range []string{"series", "movie"} {
			if kind == "movie" && c.name == "unmatched" {
				continue
			}
			t.Run(kind+" "+c.name, func(t *testing.T) {
				f := newEvidenceFixture(t)
				var ti Title
				to := tmdb("6600")
				if kind == "series" {
					ti = f.splitTitle(t, "a - S01E03.mkv", "odd name.mkv")
				} else {
					root := filepath.Join(filepath.Dir(f.mov), "anime-films")
					if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnimeMovies, root, true); err != nil {
						t.Fatal(err)
					}
					ti, to = *f.mustAdopt(t, root, "Paper Moon Film {tmdb-9500}", tmdb("9500"), "film.mkv").Title, anilist("1500")
				}
				p := f.plan(t, ti, to)
				if c.sql != "" {
					res, err := f.db.Bun.ExecContext(f.ctx, c.sql, ti.ID)
					if err != nil {
						t.Fatal(err)
					}
					if n, _ := res.RowsAffected(); n == 0 {
						t.Fatal("nothing to change")
					}
				}
				err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: to, Token: p.Token})
				if c.sql == "" {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				wantRefused(t, err, "preview")
				f.wantUnchanged(t, ti)
				wantDir(t, ti.Path)
			})
		}
	}
}

func TestSourceChangeFileReplacedOnDiskInvalidatesPreview(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E03.mkv")
	p := f.plan(t, ti, tmdb("6600"))
	if err := os.WriteFile(filepath.Join(ti.Path, "a - S01E03.mkv"), []byte("another file altogether"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, f.svc.ChangeSource(context.WithoutCancel(f.ctx), SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token}), "preview")
	f.wantUnchanged(t, ti)
}
