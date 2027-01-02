package importer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/search"
)

// forced makes a download one that the user took against the rules.
func (s *shelf) forced(id uuid.UUID) {
	s.Helper()
	d := s.get(id)
	dec, err := s.decisions.Decide(s.ctx, decision.Request{TitleID: *d.TitleID, Releases: []decision.Release{{Name: d.ReleaseName}}, Want: d.Episodes})
	s.must(err)
	rec, err := s.decisions.Override(s.ctx, dec[0].ID, "I want it")
	s.must(err)
	s.exec("UPDATE downloads SET decision_id = ? WHERE id = ?", rec.ID, id)
}

// torrent makes a download a torrent that is imported the given way.
func (s *shelf) torrent(d search.Download, how downloadclient.ImportMethod) search.Download {
	s.Helper()
	s.exec("UPDATE downloads SET protocol = 'torrent', client_id = ? WHERE id = ?", s.torr, d.ID)
	s.how(how)
	return s.get(d.ID)
}

func (s *shelf) how(m downloadclient.ImportMethod) {
	for i := range s.client.list {
		s.client.list[i].Settings.Import = m
	}
}

// tree lists the files under a folder.
func (s *shelf) tree(dir string, want ...string) {
	s.Helper()
	var got []string
	s.must(filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			if strings.HasPrefix(rel, recycle) { // has the date and an ID
				rel = recycle + "/…/" + filepath.Base(rel)
			}
			got = append(got, rel)
		}
		return err
	}))
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		s.Errorf("in %s\n got %q\nwant %q", filepath.Base(dir), got, want)
	}
}

// records compares the title's recorded files, as "file method episodes".
func (s *shelf) records(t library.Title, want ...string) {
	s.Helper()
	fs, err := s.lib.Files(s.ctx, t.ID)
	s.must(err)
	var got []string
	for _, f := range fs {
		line := filepath.Base(f.Path) + " " + string(f.ImportMethod)
		for _, e := range f.EpisodeIDs {
			for _, x := range s.eps {
				if x.ID == e {
					line += " " + x.Code()
				}
			}
		}
		st, err := os.Lstat(f.Path)
		if err != nil || st.Size() != f.Size || st.ModTime().Sub(f.ModifiedAt).Abs() > time.Millisecond {
			s.Errorf("%s: the record isn't what is there: %v", f.Path, err)
		}
		got = append(got, line)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		s.Errorf("records\n got %q\nwant %q", got, want)
	}
}

func (s *shelf) removed(want ...string) {
	s.Helper()
	if !slices.Equal(s.client.removed, want) {
		s.Errorf("removed at the client %q, want %q", s.client.removed, want)
	}
}

const season1 = "Dark Matter (2015)/Season 01/"

func TestImportEpisode(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv", r+".en.srt", "readme.nfo")
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.tree(s.tv, season1+r+".mkv", season1+r+".en.srt")
	s.tree(s.drop)
	s.records(s.show, r+".mkv move S01E02")
	s.removed(r + " with files")
	fs, _ := s.lib.Files(s.ctx, s.show.ID)
	if fs[0].ReleaseName != r || !strings.Contains(string(fs[0].Parsed), "webdl-1080p") || !fs[0].ProbeNeeded {
		t.Errorf("%+v", fs[0])
	}
	// Done is done.
	s.must(s.bring(s.ctx, d.ID))
	s.removed(r + " with files")
}

func TestImportMovie(t *testing.T) {
	s := newShelf(t)
	r := "Some.Movie.2015.1080p.BluRay.x264-GRP"
	d := s.grab(s.film, r, nil, r+".mkv")
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.tree(s.movies, "Some Movie (2015)/"+r+".mkv")
	s.records(s.film, r+".mkv move")
}

func TestImportUpgrade(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 01/old.mkv", rel("S01E02", "WEB-DL"), s.ep(2)...)
	s.have(s.show, "Season 01/other.mkv", rel("S01E01", "WEB-DL"), s.ep(1)...)
	r := rel("S01E02", "BluRay")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.tree(s.tv, season1+r+".mkv", season1+"other.mkv", recycle+"/…/old.mkv")
	s.records(s.show, r+".mkv move S01E02", "other.mkv adopted S01E01")
	var was, path string
	var moved bool
	s.must(s.db.Bun.NewRaw("SELECT was, path, moved FROM recycled_files WHERE download_id = ? AND title_id = ?", d.ID, s.show.ID).Scan(s.ctx, &was, &path, &moved))
	if was != season1+"old.mkv" || !moved {
		t.Errorf("recycled %q %v", was, moved)
	}
	if b, err := os.ReadFile(filepath.Join(s.tv, path)); err != nil || string(b) != "Season 01/old.mkv" {
		t.Errorf("%q %v", b, err)
	}
}

func TestImportBlocked(t *testing.T) {
	s := newShelf(t)
	d := s.grab(s.show, rel("S01E02", "WEB-DL"), s.ep(2), "Other.Show.S01E02.1080p.WEB-DL-GRP.mkv")
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Blocked, "isn't a known name")
	s.tree(s.tv)
	s.removed()
}

// With files left out, the client keeps them.
func TestImportLeavesTheRest(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 01/one.mkv", rel("S01E01", "BluRay"), s.ep(1)...)
	r := rel("S01", "WEB-DL")
	d := s.grab(s.show, r, s.ep(1, 2), rel("S01E01", "WEB-DL")+".mkv", rel("S01E02", "WEB-DL")+".mkv")
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.records(s.show, "one.mkv adopted S01E01", rel("S01E02", "WEB-DL")+".mkv move S01E02")
	s.tree(d.Path, rel("S01E01", "WEB-DL")+".mkv")
	s.removed()
	if n := s.get(d.ID).Note; !strings.Contains(n, "S01E01") {
		t.Errorf("note %q", n)
	}
}

// Nor may what another download has too, or what Curator didn't look into,
// be deleted.
func TestImportKeepsShared(t *testing.T) {
	r := rel("S01E02", "WEB-DL")
	for name, prepare := range map[string]func(s *shelf, d search.Download){
		"same item": func(s *shelf, d search.Download) {
			o := s.grab(s.show, "Other", s.ep(1))
			s.exec("UPDATE downloads SET item_id = ?, client_id = ?, state = 'downloading' WHERE id = ?", d.ItemID, d.ClientID, o.ID)
		},
		"same folder": func(s *shelf, d search.Download) {
			o := s.grab(s.show, "Other", s.ep(1))
			s.exec("UPDATE downloads SET path = ?, state = 'blocked', reason = 'x' WHERE id = ?", d.Path+"/inside", o.ID)
		},
		"link": func(s *shelf, d search.Download) {
			s.must(os.Symlink(s.movies, filepath.Join(d.Path, "more")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			d := s.grab(s.show, r, s.ep(2), r+".mkv")
			prepare(s, d)
			s.must(s.bring(s.ctx, d.ID))
			s.is(d.ID, search.Imported, "")
			s.removed()
			if s.get(d.ID).Note == "" {
				t.Error("no word on why the files stay")
			}
		})
	}
}

func TestImportCopy(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.torrent(s.grab(s.show, r, s.ep(2), r+".mkv"), downloadclient.Copy)
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.records(s.show, r+".mkv copy S01E02")
	s.tree(d.Path, r+".mkv")
	s.removed()
}

// Hardlinked now, and cleaned up once the torrent has seeded enough.
func TestImportHardlink(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.torrent(s.grab(s.show, r, s.ep(2), r+".mkv", "sample/"+r+"-sample.mkv"), downloadclient.HardlinkNow)
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Seeding, "")
	s.records(s.show, r+".mkv hardlink S01E02")
	s.tree(d.Path, r+".mkv", "sample/"+r+"-sample.mkv")
	s.removed()
	a, _ := os.Stat(filepath.Join(d.Path, r+".mkv"))
	b, _ := os.Stat(filepath.Join(s.tv, season1, r+".mkv"))
	if !os.SameFile(a, b) {
		t.Error("it's a copy")
	}
	s.exec("UPDATE downloads SET state = 'importing' WHERE id = ?", d.ID) // as follow does at the goal
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.removed(r + " with files")
	s.records(s.show, r+".mkv hardlink S01E02")
}

// If the library's file has gone meanwhile, the client's is the last one.
func TestImportHardlinkLost(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.torrent(s.grab(s.show, r, s.ep(2), r+".mkv"), downloadclient.HardlinkNow)
	s.must(s.bring(s.ctx, d.ID))
	s.must(os.Remove(filepath.Join(s.tv, season1, r+".mkv")))
	s.exec("UPDATE downloads SET state = 'importing' WHERE id = ?", d.ID)
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.removed()
}

func TestImportNoLink(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.torrent(s.grab(s.show, r, s.ep(2), r+".mkv"), downloadclient.HardlinkNow)
	far, err := os.MkdirTemp("/dev/shm", "curator-test-")
	if err != nil {
		t.Skip("no second filesystem: ", err)
	}
	t.Cleanup(func() { os.RemoveAll(far) })
	dev := func(p string) uint64 {
		st, err := os.Stat(p)
		s.must(err)
		return uint64(st.Sys().(*syscall.Stat_t).Dev)
	}
	if dev(far) == dev(s.tv) {
		t.Skip("/dev/shm is the same filesystem as the temporary folder")
	}
	s.mapped(far)
	s.exec("UPDATE downloads SET path = ? WHERE id = ?", write(t, filepath.Join(far, r), r+".mkv"), d.ID)
	s.at(r, filepath.Join(far, r))
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Seeding, "")
	if g := s.get(d.ID); !g.NoLink || g.InLibrary || !strings.Contains(g.Note, "hardlink") {
		t.Errorf("%+v", g)
	}
	s.tree(s.tv)
	s.exec("UPDATE downloads SET state = 'importing' WHERE id = ?", d.ID)
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.records(s.show, r+".mkv move S01E02")
	s.removed(r + " with files")
}

// Curator may stop at any point; the next run finishes what was begun.
func TestImportInterrupted(t *testing.T) {
	r := rel("S01E02", "BluRay")
	for name, stop := range map[string]func(s *shelf, f planned, old string){
		"planned": func(*shelf, planned, string) {},
		"linked": func(s *shelf, f planned, _ string) {
			s.must(os.MkdirAll(filepath.Dir(filepath.Join(f.Root, f.Target)), 0o755))
			s.must(os.Link(f.Source, filepath.Join(f.Root, f.Target)))
		},
		"moved": func(s *shelf, f planned, _ string) {
			s.must(os.MkdirAll(filepath.Dir(filepath.Join(f.Root, f.Target)), 0o755))
			s.must(os.Rename(f.Source, filepath.Join(f.Root, f.Target)))
		},
		"half copied": func(s *shelf, f planned, _ string) {
			dir := filepath.Dir(filepath.Join(f.Root, f.Target))
			s.must(os.MkdirAll(dir, 0o755))
			s.must(os.WriteFile(filepath.Join(dir, ".curator-transfer-0123456789abcdef0123456789abcdef.part"), []byte("half"), 0o644))
		},
		"recycled": func(s *shelf, f planned, old string) {
			s.must(os.MkdirAll(filepath.Dir(filepath.Join(f.Root, f.Target)), 0o755))
			s.must(os.Rename(f.Source, filepath.Join(f.Root, f.Target)))
			s.must(os.MkdirAll(filepath.Join(s.tv, recycle, "x"), 0o755))
			s.must(os.Rename(filepath.Join(s.tv, old), filepath.Join(s.tv, recycle, "x", "old.mkv")))
			s.exec("INSERT INTO recycled_files (id, title_id, download_id, root, was, path, size) SELECT ?, title_id, id, ?, ?, ?, 1 FROM downloads",
				db.NewID(), s.tv, old, recycle+"/x/old.mkv")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			s.have(s.show, "Season 01/old.mkv", rel("S01E02", "WEB-DL"), s.ep(2)...)
			d := s.grab(s.show, r, s.ep(2), r+".mkv")
			p := s.plan(d)
			s.must(s.lay(s.ctx, d, p, "move"))
			stop(s, p.Files[0], season1+"old.mkv")
			s.must(s.bring(s.ctx, d.ID))
			s.is(d.ID, search.Imported, "")
			s.tree(s.tv, season1+r+".mkv", recycle+"/…/old.mkv")
			s.tree(s.drop)
			s.records(s.show, r+".mkv move S01E02")
			s.removed(r + " with files")
		})
	}
}

// Whatever changed since the plan was made is left to the user.
func TestImportChanged(t *testing.T) {
	r := rel("S01E02", "WEB-DL")
	for name, x := range map[string]struct {
		change func(s *shelf, f planned)
		why    string
	}{
		"source gone":    {func(s *shelf, f planned) { s.must(os.Remove(f.Source)) }, "is gone"},
		"source changed": {func(s *shelf, f planned) { s.must(os.WriteFile(f.Source, []byte("something else entirely"), 0o644)) }, "changed"},
		"target taken":   {func(s *shelf, f planned) { write(s.T, f.Root, f.Target) }, "already"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			d := s.grab(s.show, r, s.ep(2), r+".mkv")
			p := s.plan(d)
			s.must(s.lay(s.ctx, d, p, "move"))
			x.change(s, p.Files[0])
			s.must(s.bring(s.ctx, d.ID))
			s.is(d.ID, search.Blocked, x.why)
			s.records(s.show)
			s.removed()
		})
	}
}

// The import is done although the client can't be reached; only its own copy
// is still to go.
func TestImportClientDown(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.client.stuck = &downloadclient.Error{Client: "sab", Kind: downloadclient.Unavailable, Reason: "no answer"}
	if err := s.bring(s.ctx, d.ID); err == nil {
		t.Error("nothing to try again")
	}
	if g := s.get(d.ID); g.State != search.Importing || !g.InLibrary || !strings.Contains(g.Note, "no answer") {
		t.Errorf("%+v", g)
	}
	s.records(s.show, r+".mkv move S01E02")
	s.client.stuck = nil
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.removed(r + " with files")
}

// Two workers with the same download do it once.
func TestImportOnce(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	errs := make(chan error, 4)
	for range 4 {
		go func() { errs <- s.bring(s.ctx, d.ID) }()
	}
	for range 4 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	s.is(d.ID, search.Imported, "")
	s.records(s.show, r+".mkv move S01E02")
	s.removed(r + " with files")
}

func TestRetry(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), "x.rar")
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Blocked, "packed")
	write(t, d.Path, r+".mkv")
	s.must(s.Retry(s.ctx, d.ID))
	s.is(d.ID, search.Importing, "")
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	if err := s.Retry(s.ctx, d.ID); !errors.Is(err, search.ErrNotFound) {
		t.Error(err)
	}
	// A plan that didn't work out is made anew.
	e := s.grab(s.show, rel("S01E01", "WEB-DL"), s.ep(1), rel("S01E01", "WEB-DL")+".mkv")
	s.must(s.lay(s.ctx, e, s.plan(e), "move"))
	s.must(os.Rename(filepath.Join(e.Path, rel("S01E01", "WEB-DL")+".mkv"), filepath.Join(e.Path, "S01E01.mkv")))
	s.must(s.bring(s.ctx, e.ID))
	s.is(e.ID, search.Blocked, "is gone")
	s.must(s.Retry(s.ctx, e.ID))
	s.must(s.bring(s.ctx, e.ID))
	s.is(e.ID, search.Imported, "")
}

func TestImportNow(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.torrent(s.grab(s.show, r, s.ep(2), r+".mkv"), downloadclient.MoveAfterSeeding)
	if err := s.ImportNow(s.ctx, d.ID); !errors.Is(err, search.ErrNotFound) { // it's importing already
		t.Error(err)
	}
	s.exec("UPDATE downloads SET state = 'seeding', note = 'x' WHERE id = ?", d.ID)
	s.must(s.ImportNow(s.ctx, d.ID))
	s.is(d.ID, search.Importing, "")
	if !s.get(d.ID).ImportNow {
		t.Error("the choice is forgotten when the client is asked again")
	}
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.removed(r + " with files")
}

func TestRemoveDownload(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	if err := s.Remove(s.ctx, d.ID, RemoveOptions{}); !errors.Is(err, search.ErrNotFound) { // it's being imported
		t.Error(err)
	}
	s.exec("UPDATE downloads SET state = 'blocked', reason = 'x' WHERE id = ?", d.ID)
	s.client.stuck = &downloadclient.Error{Client: "sab", Kind: downloadclient.Unavailable, Reason: "no answer"}
	if err := s.Remove(s.ctx, d.ID, RemoveOptions{Files: true}); err == nil {
		t.Error("removed without the client")
	}
	s.is(d.ID, search.Blocked, "x")
	s.client.stuck = nil
	s.must(s.Remove(s.ctx, d.ID, RemoveOptions{Files: true, NeverAgain: true}))
	s.is(d.ID, search.Removed, "You removed it")
	s.removed(r + " with files")
	if !s.get(d.ID).NeverAgain {
		t.Error("it may be taken again")
	}
	// One that is in the library stays an import.
	l := s.torrent(s.grab(s.show, "L", s.ep(1), "l.mkv"), downloadclient.HardlinkNow)
	s.exec("UPDATE downloads SET state = 'seeding', in_library = true WHERE id = ?", l.ID)
	s.must(s.Remove(s.ctx, l.ID, RemoveOptions{}))
	s.is(l.ID, search.Imported, "")
	// Files that another download needs stay.
	a, b := s.grab(s.show, "A", s.ep(1), "a.mkv"), s.grab(s.show, "B", s.ep(1), "b.mkv")
	s.exec("UPDATE downloads SET state = 'blocked', reason = 'x', item_id = 'same' WHERE id IN (?, ?)", a.ID, b.ID)
	var refused *decision.Refused
	if err := s.Remove(s.ctx, a.ID, RemoveOptions{Files: true}); !errors.As(err, &refused) {
		t.Error(err)
	}
}

// The library is told after an import, and the search after a failure.
func TestHooks(t *testing.T) {
	s := newShelf(t)
	var told []string
	s.imported = func(_ context.Context, title uuid.UUID) { told = append(told, "imported "+title.String()) }
	s.failed = func(_ context.Context, d search.Download) error {
		told = append(told, "failed "+d.ID.String())
		return nil
	}
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.must(s.bring(s.ctx, d.ID))
	f := s.add("f", profile.Usenet)
	s.client.items["f"] = downloadclient.Item{ID: "f", State: downloadclient.Failed, Reason: "x"}
	s.must(s.follow(s.ctx))
	s.must(s.follow(s.ctx))
	if want := []string{"imported " + s.show.ID.String(), "failed " + f.String()}; !slices.Equal(told, want) {
		t.Errorf("%q, want %q", told, want)
	}
}

// A torrent that lost files to the library can't seed any more. It leaves the
// client, but what wasn't imported stays on disk.
func TestImportTorrentLeavesTheRest(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 01/one.mkv", rel("S01E01", "BluRay"), s.ep(1)...)
	r := rel("S01", "WEB-DL")
	d := s.torrent(s.grab(s.show, r, s.ep(1, 2), rel("S01E01", "WEB-DL")+".mkv", rel("S01E02", "WEB-DL")+".mkv"), downloadclient.MoveNow)
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.removed(r)
	s.tree(d.Path, rel("S01E01", "WEB-DL")+".mkv")
}

// Two downloads of one title take turns, or both could replace the same file.
func TestImportTakesTurns(t *testing.T) {
	s := newShelf(t)
	a, b := rel("S01E01", "WEB-DL"), rel("S01E02", "WEB-DL")
	da, dbl := s.grab(s.show, a, s.ep(1), a+".mkv"), s.grab(s.show, b, s.ep(2), b+".mkv")
	conn, err := s.db.Bun.Conn(s.ctx)
	s.must(err)
	defer conn.Close()
	_, err = conn.ExecContext(s.ctx, "SELECT pg_advisory_lock(hashtextextended(?, 0))", "curator import "+s.show.ID.String())
	s.must(err)
	for _, d := range []search.Download{da, dbl} {
		ctx, stop := context.WithTimeout(s.ctx, 300*time.Millisecond)
		if err := s.bring(ctx, d.ID); err == nil {
			t.Error("it didn't wait")
		}
		stop()
		s.is(d.ID, search.Importing, "")
	}
	_, err = conn.ExecContext(s.ctx, "SELECT pg_advisory_unlock_all()")
	s.must(err)
	s.must(s.bring(s.ctx, da.ID))
	s.must(s.bring(s.ctx, dbl.ID))
	s.records(s.show, a+".mkv move S01E01", b+".mkv move S01E02")
}

func TestImportPlacedAndGone(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.must(s.lay(s.ctx, d, s.plan(d), "copy"))
	s.exec("UPDATE import_files SET state = 'placed'")
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Blocked, "is gone from there")
	s.tree(s.tv)
}

// The file to replace may be gone. That doesn't keep the new one out.
func TestImportNobodyThere(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 01/old.mkv", rel("S01E02", "WEB-DL"), s.ep(2)...)
	r := rel("S01E02", "BluRay")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.must(s.lay(s.ctx, d, s.plan(d), "move"))
	s.must(os.Remove(filepath.Join(s.show.Path, "Season 01/old.mkv")))
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.records(s.show, r+".mkv move S01E02")
	s.tree(s.tv, season1+r+".mkv")
	s.removed(r + " with files")
}

// What the client has to solve isn't solved by looking again.
func TestRetryOnlyImports(t *testing.T) {
	s := newShelf(t)
	d := s.grab(s.show, rel("S01E02", "WEB-DL"), s.ep(2), "x.mkv")
	for _, set := range []string{"state = 'blocked', reason = 'x', client_state = 'blocked'", "state = 'blocked', reason = 'x', client_state = '', path = ''", "state = 'downloading', path = '/x'"} {
		s.exec("UPDATE downloads SET " + set)
		if err := s.Retry(s.ctx, d.ID); !errors.Is(err, search.ErrNotFound) {
			t.Errorf("%s: %v", set, err)
		}
	}
}

// at sets where the client says that a download is.
func (s *shelf) at(item, path string) {
	it := s.client.items[item]
	it.Path = path
	s.client.items[item] = it
}

// A client deletes whatever it has where it has it. Curator asks where that is
// right before, since the user may have moved it, even into the library.
func TestTidyMovedDownload(t *testing.T) {
	r := rel("S01E02", "WEB-DL")
	for name, path := range map[string]func(s *shelf) string{
		"into the library": func(s *shelf) string { return s.show.Path },
		"elsewhere":        func(s *shelf) string { return write(s.T, filepath.Join(s.drop, "else"), "x") },
		"unknown":          func(*shelf) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			d := s.torrent(s.grab(s.show, r, s.ep(2), r+".mkv"), downloadclient.HardlinkNow)
			s.must(s.bring(s.ctx, d.ID))
			s.at(r, path(s))
			s.exec("UPDATE downloads SET state = 'importing' WHERE id = ?", d.ID)
			s.must(s.bring(s.ctx, d.ID))
			s.is(d.ID, search.Imported, "")
			s.removed()
			if s.get(d.ID).Note == "" {
				t.Error("no word on why the files stay")
			}
		})
	}
}

func TestRemoveFilesConfined(t *testing.T) {
	r := rel("S01E02", "WEB-DL")
	for name, x := range map[string]struct {
		path    func(s *shelf) string
		state   downloadclient.State
		usenet  bool
		allowed bool
	}{
		"in the library":        {func(s *shelf) string { return write(s.T, s.show.Path, "x.mkv") }, downloadclient.Seeding, false, false},
		"holds the library":     {func(s *shelf) string { return filepath.Dir(s.tv) }, downloadclient.Seeding, false, false},
		"torrent, unknown":      {func(*shelf) string { return "" }, downloadclient.Downloading, false, false},
		"torrent, not seen":     {func(*shelf) string { return "/nowhere/x" }, downloadclient.Downloading, false, false},
		"torrent, its folder":   {func(s *shelf) string { return write(s.T, filepath.Join(s.drop, "own"), "x") }, downloadclient.Downloading, false, true},
		"usenet, not done yet":  {func(*shelf) string { return "" }, downloadclient.Downloading, true, true},
		"usenet, done, unknown": {func(*shelf) string { return "" }, downloadclient.Completed, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			d := s.grab(s.show, r, s.ep(2), "x.mkv")
			if !x.usenet {
				d = s.torrent(d, downloadclient.MoveAfterSeeding)
			}
			s.exec("UPDATE downloads SET state = 'downloading', path = ''")
			s.client.items[r] = downloadclient.Item{ID: r, State: x.state, Path: x.path(s)}
			err := s.Remove(s.ctx, d.ID, RemoveOptions{Files: true})
			var refused *decision.Refused
			if x.allowed && err != nil || !x.allowed && !errors.As(err, &refused) {
				t.Fatal(err)
			}
			if x.allowed {
				s.is(d.ID, search.Removed, "You removed it")
				s.removed(r + " with files")
				return
			}
			s.is(d.ID, search.Downloading, "")
			s.removed()
			// Without the files it's always possible.
			s.must(s.Remove(s.ctx, d.ID, RemoveOptions{}))
			s.removed(r)
		})
	}
}

// No import may begin while the client is asked to delete the files.
func TestRemoveAgainstImport(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.exec("UPDATE downloads SET state = 'seeding' WHERE id = ?", d.ID)
	begun := make(chan error, 1)
	s.client.removing = func() {
		// follow finds it ready just now, and a worker takes it up.
		s.exec("UPDATE downloads SET state = 'importing' WHERE id = ?", d.ID)
		go func() { begun <- s.bring(s.ctx, d.ID) }()
		time.Sleep(200 * time.Millisecond)
	}
	s.must(s.Remove(s.ctx, d.ID, RemoveOptions{Files: true}))
	s.must(<-begun)
	s.is(d.ID, search.Removed, "You removed it")
	s.records(s.show)
	s.tree(s.tv)
	// And the other way round: it doesn't wait for a long import.
	e := s.grab(s.show, rel("S01E01", "WEB-DL"), s.ep(1), "x.mkv")
	s.exec("UPDATE downloads SET state = 'blocked', reason = 'x' WHERE id = ?", e.ID)
	s.must(s.exclusive(s.ctx, e, true, func(context.Context) error {
		var refused *decision.Refused
		if err := s.Remove(s.ctx, e.ID, RemoveOptions{}); !errors.As(err, &refused) {
			t.Error(err)
		}
		// A retry throws the old plan away, which mustn't be one in use.
		s.must(s.lay(s.ctx, e, s.plan(e), "move"))
		if err := s.Retry(s.ctx, e.ID); !errors.As(err, &refused) {
			t.Error(err)
		}
		if rows, err := s.files(s.ctx, e.ID); err != nil || len(rows) != 1 {
			t.Error("the plan is gone", rows, err)
		}
		return nil
	}))
}

// A rescan may see the new file before the import records it.
func TestImportAlreadyScanned(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.must(s.lay(s.ctx, d, s.plan(d), "move"))
	s.must(os.MkdirAll(filepath.Join(s.tv, season1), 0o755))
	s.must(os.Rename(filepath.Join(d.Path, r+".mkv"), filepath.Join(s.tv, season1, r+".mkv")))
	st, err := os.Stat(filepath.Join(s.tv, season1, r+".mkv"))
	s.must(err)
	_, err = s.lib.AddFile(s.ctx, library.NewFile{TitleID: s.show.ID, Path: filepath.Join(s.tv, season1, r+".mkv"), Size: st.Size(), ModifiedAt: st.ModTime(), Method: library.ImportAdopted, Episodes: s.ep(2)})
	s.must(err)
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.records(s.show, r+".mkv move S01E02")
	s.tree(s.tv, season1+r+".mkv")
}

// SABnzbd deletes what it has only for jobs that aren't finished. Its history
// names a job's folder, or the one file in it however deep, or the folder of
// the whole category if that is where it unpacks.
func TestDeleteUsenetFiles(t *testing.T) {
	r := rel("S01E02", "WEB-DL")
	for name, x := range map[string]struct {
		files []string // in the category folder, next to another download
		path  string
		left  []string
	}{
		"job folder":          {[]string{r + "/a.mkv", r + "/b.nfo"}, r, nil},
		"one file":            {[]string{r + "/a.mkv"}, r + "/a.mkv", nil},
		"one file, deep":      {[]string{r + "/" + r + "/a.mkv"}, r + "/" + r + "/a.mkv", nil},
		"second try":          {[]string{r + ".1/a.mkv", r + "/old.mkv"}, r + ".1/a.mkv", []string{r + "/old.mkv"}},
		"Weaver's second try": {[]string{r + ".#10009/a.mkv", r + "/old.mkv"}, r + ".#10009/a.mkv", []string{r + "/old.mkv"}},
		"no job folder":       {[]string{"a.mkv"}, "a.mkv", nil},
		"shared folder":       {[]string{"a.mkv"}, "", []string{"a.mkv"}},
		// A folder further up may have a job's name by chance.
		"others around the file": {[]string{r + "/movies/a.mkv", r + "/movies/Else/b.mkv"}, r + "/movies/a.mkv", []string{r + "/movies/Else/b.mkv"}},
		"others around":          {[]string{r + "/movies/a.mkv", r + "/movies/Else/b.mkv"}, r + "/movies", []string{r + "/movies/a.mkv", r + "/movies/Else/b.mkv"}},
		"numbered alike":         {[]string{r + "-2/a.mkv"}, r + "-2", []string{r + "-2/a.mkv"}},
		"similar release":        {[]string{r + "-X/a.mkv"}, r + "-X", []string{r + "-X/a.mkv"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			d := s.grab(s.show, r, s.ep(2), "x.mkv")
			s.must(os.RemoveAll(d.Path))
			cat := filepath.Join(s.drop, "tv")
			for _, f := range append(x.files, "Other/o.mkv") {
				write(t, filepath.Join(cat, filepath.Dir(f)), filepath.Base(f))
			}
			s.exec("UPDATE downloads SET state = 'blocked', reason = 'x', path = ? WHERE id = ?", filepath.Join(cat, x.path), d.ID)
			s.client.items[r] = downloadclient.Item{ID: r, Name: r, State: downloadclient.Completed, Path: filepath.Join(cat, x.path)}
			err := s.Remove(s.ctx, d.ID, RemoveOptions{Files: true})
			s.tree(cat, append(x.left, "Other/o.mkv")...)
			var refused *decision.Refused
			if x.left != nil && slices.Contains(x.left, x.files[0]) {
				if !errors.As(err, &refused) {
					t.Error(err)
				}
				s.removed()
				return
			}
			s.must(err)
			s.removed(r + " with files")
			if es, _ := os.ReadDir(cat); len(es) != 1+len(x.left) {
				t.Errorf("empty folders are left: %v", es)
			}
		})
	}
}

// NZBGet puts jobs with one name into one folder.
func TestUsenetFolderOfTwoJobs(t *testing.T) {
	r := rel("S01E02", "WEB-DL")
	s := newShelf(t)
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	write(t, d.Path, "sample.nfo")
	s.client.items[r] = downloadclient.Item{ID: r, Name: r, State: downloadclient.Completed, Path: d.Path, Shared: true}
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.removed()
	if _, err := os.Stat(filepath.Join(d.Path, "sample.nfo")); err != nil {
		t.Error("deleted what may be another job's:", err)
	}
	if note := s.get(d.ID).Note; !strings.Contains(note, "another download") {
		t.Errorf("note %q", note)
	}
}

func TestTidyUsenetFolder(t *testing.T) {
	r := rel("S01E02", "WEB-DL")
	for name, more := range map[string]string{"": "", "another video": "b.mkv"} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			d := s.grab(s.show, r, s.ep(2), r+".mkv")
			if more != "" {
				write(t, d.Path, more)
			}
			file := filepath.Join(d.Path, r+".mkv")
			s.exec("UPDATE downloads SET path = ? WHERE id = ?", file, d.ID)
			s.client.items[r] = downloadclient.Item{ID: r, Name: r, State: downloadclient.Completed, Path: file}
			s.must(s.bring(s.ctx, d.ID))
			s.is(d.ID, search.Imported, "")
			_, err := os.Stat(d.Path)
			if more == "" && !errors.Is(err, os.ErrNotExist) {
				t.Error("the job's folder is left:", err)
			} else if more != "" && err != nil {
				t.Error("a video that wasn't imported is gone:", err)
			}
		})
	}
}

// What is left at the client goes only if Curator has the files for certain.
func TestTidyOnlyWhatIsKept(t *testing.T) {
	r := rel("S01E02", "WEB-DL")
	for name, x := range map[string]struct {
		change func(s *shelf, d search.Download)
		gone   bool
	}{
		"kept":   {func(*shelf, search.Download) {}, true},
		"copied": {func(s *shelf, _ search.Download) { s.exec("UPDATE import_files SET method = 'copy'") }, false},
		"replaced since": {func(s *shelf, d search.Download) {
			s.replaced(d, r+".mkv", int64(len(r+".mkv")), true)
		}, true},
		"an older file was replaced": {func(s *shelf, d search.Download) { s.replaced(d, r+".mkv", 1, true) }, false},
		"replaced and cut short": {func(s *shelf, d search.Download) {
			s.replaced(d, r+".mkv", int64(len(r+".mkv")), true)
			s.must(os.Truncate(filepath.Join(s.tv, recycle, "2026-01-01 x", r+".mkv"), 1))
		}, false},
		"replaced and deleted": {func(s *shelf, d search.Download) { s.replaced(d, r+".mkv", int64(len(r+".mkv")), false) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			d := s.torrent(s.grab(s.show, r, s.ep(2), r+".mkv"), downloadclient.HardlinkNow)
			s.at(r, d.Path)
			s.client.items[r] = downloadclient.Item{ID: r, State: downloadclient.Seeding, Path: d.Path}
			s.must(s.bring(s.ctx, d.ID))
			s.is(d.ID, search.Seeding, "")
			x.change(s, d)
			s.exec("UPDATE downloads SET state = 'importing' WHERE id = ?", d.ID)
			s.client.items[r] = downloadclient.Item{ID: r, State: downloadclient.Completed, Path: d.Path}
			s.how(downloadclient.MoveAfterSeeding)
			s.must(s.bring(s.ctx, d.ID))
			s.is(d.ID, search.Imported, "")
			if x.gone {
				s.removed(r + " with files")
			} else {
				s.removed()
				if name != "copied" && s.get(d.ID).Note == "" {
					t.Error("no word on why the files stay")
				}
			}
		})
	}
}

// replaced takes a file out of the library as an upgrade does.
func (s *shelf) replaced(d search.Download, name string, size int64, there bool) {
	s.Helper()
	s.must(os.Remove(filepath.Join(s.tv, season1, name)))
	path := recycle + "/2026-01-01 x/" + name
	if there {
		s.must(os.MkdirAll(filepath.Dir(filepath.Join(s.tv, path)), 0o755))
		s.must(os.WriteFile(filepath.Join(s.tv, path), make([]byte, size), 0o644))
	}
	s.exec("INSERT INTO recycled_files (id, title_id, download_id, root, was, path, size, moved) VALUES (?, ?, ?, ?, ?, ?, ?, true)",
		db.NewID(), s.show.ID, d.ID, s.tv, season1+name, path, size)
}

// Even files that Curator deletes itself are looked at once more.
func TestTidyUsenetIntoLibrary(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv", "more.nfo")
	s.client.err = map[uuid.UUID]error{s.usenet: &downloadclient.Error{Client: "sab", Kind: downloadclient.Unavailable, Reason: "no answer"}}
	if err := s.bring(s.ctx, d.ID); err == nil {
		t.Fatal("the client wasn't asked")
	}
	s.is(d.ID, search.Importing, "")
	s.client.err = nil
	_, err := s.lib.AddRootFolder(s.ctx, metadata.LibraryMovies, d.Path, false)
	s.must(err)
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.tree(d.Path, "more.nfo")
	s.removed()
}

// Where only some files could be hardlinked, the user is told to have the
// client copy, and that has to help.
func TestRetryPartlyLinked(t *testing.T) {
	s := newShelf(t)
	a, b := rel("S01E01", "WEB-DL"), rel("S01E02", "WEB-DL")
	d := s.torrent(s.grab(s.show, rel("S01", "WEB-DL"), s.ep(1, 2, 3), a+".mkv", b+".mkv"), downloadclient.HardlinkNow)
	s.must(s.lay(s.ctx, d, s.plan(d), library.ImportHardlink))
	rows, err := s.files(s.ctx, d.ID)
	s.must(err)
	s.must(s.place(s.ctx, d, &rows[0], ""))
	s.exec("UPDATE downloads SET state = 'blocked', client_state = 'seeding', reason = 'x' WHERE id = ?", d.ID)
	s.how(downloadclient.Copy)
	s.must(s.Retry(s.ctx, d.ID))
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Seeding, "")
	s.records(s.show, a+".mkv hardlink S01E01", b+".mkv copy S01E02")
}

// The path that a client reports has to be in a folder that is mapped for it.
// That it's the place where Curator sees another folder isn't enough, nor that
// nothing is there.
func TestRemoveUnmapped(t *testing.T) {
	for name, path := range map[string]func(d search.Download) string{
		"coincides": func(d search.Download) string { return d.Path },
		"gone":      func(d search.Download) string { return d.Path + ".gone" },
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			r := rel("S01E02", "WEB-DL")
			d := s.grab(s.show, r, s.ep(2), r+".mkv")
			for i := range s.client.list {
				s.client.list[i].Settings.Mappings = []downloadclient.Mapping{{Remote: "/remote", Local: s.drop}}
			}
			s.at(r, path(d))
			s.exec("UPDATE downloads SET state = 'blocked', client_state = 'completed', reason = 'x' WHERE id = ?", d.ID)
			if err := s.Remove(s.ctx, d.ID, RemoveOptions{Files: true}); err == nil || !strings.Contains(err.Error(), "path mapping") {
				t.Errorf("%v", err)
			}
			s.removed()
			if _, err := os.Stat(filepath.Join(d.Path, r+".mkv")); err != nil {
				t.Error(err)
			}
		})
	}
}

// With its client, a download loses the mappings that said where Curator may
// look. Nothing is taken from the path on record, and the reason doesn't ask
// for a mapping that can't be added any more.
func TestImportClientDeleted(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.exec("DELETE FROM download_clients")
	s.client.list = nil
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Blocked, "was deleted from Curator")
	s.is(d.ID, search.Blocked, "Stop following")
	s.records(s.show)
	if _, err := os.Stat(filepath.Join(d.Path, r+".mkv")); err != nil {
		t.Error(err)
	}
	s.removed()
}

// A plan may be older than the rule that a path needs a mapping, and mappings
// change. So it's asked again for each file that isn't in the library yet.
func TestImportStoredPlan(t *testing.T) {
	r := rel("S01E02", "WEB-DL")
	for name, c := range map[string]struct {
		change func(*shelf)
		want   string
	}{
		"client deleted": {func(s *shelf) { s.exec("DELETE FROM download_clients"); s.client.list = nil }, "was deleted from Curator"},
		"no mapping":     {func(s *shelf) { s.client.list[0].Settings.Mappings = nil }, "path mapping"},
		"other mapping": {func(s *shelf) {
			s.must(os.Mkdir(s.drop+"-other", 0o755))
			s.client.list[0].Settings.Mappings = []downloadclient.Mapping{{Remote: "/downloads", Local: s.drop + "-other"}}
		}, "path mapping"},
	} {
		for _, method := range []library.ImportMethod{library.ImportMove, library.ImportCopy, library.ImportHardlink} {
			t.Run(name+" "+string(method), func(t *testing.T) {
				s := newShelf(t)
				d := s.grab(s.show, r, s.ep(2), r+".mkv")
				s.must(s.lay(s.ctx, d, s.plan(d), method))
				c.change(s)
				s.must(s.bring(s.ctx, d.ID))
				s.is(d.ID, search.Blocked, c.want)
				s.records(s.show)
				s.tree(s.tv)
				if _, err := os.Stat(filepath.Join(d.Path, r+".mkv")); err != nil {
					t.Error(err)
				}
			})
			// It was put in place, and Curator stopped before it could say so.
			t.Run(name+" "+string(method)+" placed", func(t *testing.T) {
				s := newShelf(t)
				d := s.grab(s.show, r, s.ep(2), r+".mkv")
				s.must(s.lay(s.ctx, d, s.plan(d), method))
				rows, err := s.files(s.ctx, d.ID)
				s.must(err)
				s.must(os.MkdirAll(filepath.Dir(rows[0].path()), 0o755))
				s.must(os.Link(rows[0].Source, rows[0].path()))
				c.change(s)
				s.must(s.bring(s.ctx, d.ID))
				recorded := method
				if name == "client deleted" && method == library.ImportHardlink {
					recorded = library.ImportCopy // there's no seeding left to wait for
				}
				s.records(s.show, r+".mkv "+string(recorded)+" S01E02")
				if _, err := os.Stat(rows[0].Source); err != nil {
					t.Error("the download was touched:", err)
				}
			})
		}
	}
}

// The mapped folder itself may be a link; a plan has the paths behind it.
func TestImportStoredPlanLinkedFolder(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	link := s.drop + "-link"
	s.must(os.Symlink(s.drop, link))
	s.client.list[0].Settings.Mappings = []downloadclient.Mapping{{Remote: "/downloads", Local: link}}
	s.exec("UPDATE downloads SET path = ? WHERE id = ?", filepath.Join(link, r), d.ID)
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.records(s.show, r+".mkv move S01E02")
}

// Since the plan was made, a folder on the way may have become a link, or a
// mapped folder may be gone.
func TestImportStoredPlanMoved(t *testing.T) {
	r := rel("S01E02", "WEB-DL")
	for name, x := range map[string]struct {
		change func(s *shelf, d search.Download)
		want   string
	}{
		"folder became a link": {func(s *shelf, d search.Download) {
			s.must(os.Rename(d.Path, s.drop+"-elsewhere"))
			s.must(os.Symlink(s.drop+"-elsewhere", d.Path))
		}, "link"},
		"mapped folder is gone": {func(s *shelf, d search.Download) {
			s.must(os.Rename(s.drop, s.drop+"-elsewhere"))
		}, "can't see"},
		"mapped folder became a link": {func(s *shelf, d search.Download) {
			s.must(os.Rename(s.drop, s.drop+"-elsewhere"))
			s.must(os.Symlink(s.drop+"-elsewhere", s.drop))
		}, "path mapping"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			d := s.grab(s.show, r, s.ep(2), r+".mkv")
			s.must(s.lay(s.ctx, d, s.plan(d), "copy"))
			x.change(s, d)
			s.must(s.bring(s.ctx, d.ID))
			s.is(d.ID, search.Blocked, x.want)
			s.records(s.show)
			s.tree(s.tv)
		})
	}
}
