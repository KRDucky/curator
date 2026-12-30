package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/search"
)

const show = "Dark Matter (2015)/"

func (s *shelf) merges() []SeasonMerge {
	s.Helper()
	ms, err := s.Merges(s.ctx, s.show.ID)
	s.must(err)
	return ms
}

// merge makes season 1 one folder and expects a state.
func (s *shelf) merge(state MergeState, reason string) SeasonMerge {
	s.Helper()
	s.must(s.mergeSeasons(s.ctx, s.show.ID, []int{1}))
	ms := s.merges()
	if len(ms) == 0 {
		if state != "" {
			s.Fatal("nothing was merged")
		}
		return SeasonMerge{}
	}
	if ms[0].State != state || !strings.Contains(ms[0].Reason, reason) || (reason == "") != (ms[0].Reason == "") {
		s.Fatalf("%s %q, want %s %q", ms[0].State, ms[0].Reason, state, reason)
	}
	return ms[0]
}

func (s *shelf) queued(want ...string) {
	s.Helper()
	var got []string
	s.must(s.db.Bun.NewRaw("SELECT payload::text FROM jobs WHERE kind = ? AND state = 'pending'", JobSeasons).Scan(s.ctx, &got))
	for i := range got {
		if len(got) != len(want) || !sameJSON(got[i], want[i]) {
			s.Fatalf("queued %q, want %q", got, want)
		}
	}
	if len(got) != len(want) {
		s.Fatalf("queued %q, want %q", got, want)
	}
}

func sameJSON(a, b string) bool {
	var x, y any
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}

func (s *shelf) put(rel, content string) {
	s.Helper()
	p := filepath.Join(s.tv, rel)
	s.must(os.MkdirAll(filepath.Dir(p), 0o755))
	s.must(os.WriteFile(p, []byte(content), 0o644))
}

func (s *shelf) holds(rel, content string) {
	s.Helper()
	if b, err := os.ReadFile(filepath.Join(s.tv, rel)); err != nil || string(b) != content {
		s.Errorf("%s: %q %v, want %q", rel, b, err, content)
	}
}

func TestMergeSeasons(t *testing.T) {
	s := newShelf(t)
	one := s.have(s.show, "Season 1/one.mkv", "", s.ep(1)...)
	s.have(s.show, "Season 01/two.mkv", "", s.ep(2)...)
	for _, f := range []string{"Season 1/one.nfo", "Season 1/extras/x.txt", "Season 1 (1080p)/z.mkv", "Season 1 Extras/y.mkv", "Season 2/q.mkv", "Season 10/r.mkv"} {
		s.put(show+f, f)
	}
	s.exec(`INSERT INTO library_nfo_sidecars (root_folder_id, path, title_path, scope, snapshot, document, exported_snapshot)
		VALUES (?, ?, ?, 'episodedetails', '{}', '{}', '{"Size":1}')`, s.show.RootFolderID, filepath.Join(s.show.Path, "Season 1/one.nfo"), s.show.Path)
	s.exec(`INSERT INTO unmatched (id, path, kind, library, root_folder_id, title_id, reason) VALUES (?, ?, 'file', 'tv', ?, ?, 'x')`,
		db.NewID(), filepath.Join(s.show.Path, "Season 1/extras/x.txt"), s.show.RootFolderID, s.show.ID)
	m := s.merge("done", "")
	s.tree(s.tv, show+"Season 01/one.mkv", show+"Season 01/one.nfo", show+"Season 01/extras/x.txt", show+"Season 01/two.mkv",
		show+"Season 1 (1080p)/z.mkv", show+"Season 1 Extras/y.mkv", show+"Season 2/q.mkv", show+"Season 10/r.mkv")
	if _, err := os.Stat(filepath.Join(s.show.Path, "Season 1")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the empty folder is left", err)
	}
	s.records(s.show, "one.mkv adopted S01E01", "two.mkv adopted S01E02")
	fs, _ := s.lib.Files(s.ctx, s.show.ID)
	if fs[0].ID != one && fs[1].ID != one {
		t.Error("the file lost its ID")
	}
	var n int
	s.must(s.db.Bun.NewRaw(`SELECT (SELECT count(*) FROM library_nfo_sidecars WHERE path LIKE '%/Season 01/one.nfo' AND exported_snapshot IS NOT NULL)
		+ (SELECT count(*) FROM unmatched WHERE path LIKE '%/Season 01/extras/x.txt')`).Scan(s.ctx, &n))
	if n != 2 {
		t.Error("sidecar or unmatched file wasn't followed", n)
	}
	// Nothing more to do.
	s.must(s.mergeSeasons(s.ctx, s.show.ID, []int{1}))
	if len(s.merges()) != 1 {
		t.Error("merged twice")
	}
	// Back again, and then it's left alone.
	s.must(s.UndoMerge(s.ctx, m.ID))
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	s.merge("undone", "")
	s.tree(s.tv, show+"Season 1/one.mkv", show+"Season 1/one.nfo", show+"Season 1/extras/x.txt", show+"Season 01/two.mkv",
		show+"Season 1 (1080p)/z.mkv", show+"Season 1 Extras/y.mkv", show+"Season 2/q.mkv", show+"Season 10/r.mkv")
	s.records(s.show, "one.mkv adopted S01E01", "two.mkv adopted S01E02")
	if err := s.UndoMerge(s.ctx, m.ID); !errors.Is(err, search.ErrNotFound) {
		t.Error("undone twice", err)
	}
}

func TestMergeSeasonsNotNeeded(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 1/one.mkv", "", s.ep(1)...)
	s.put(show+"Season 1 Extras/y.mkv", "y")
	s.merge("", "")
	s.tree(s.tv, show+"Season 1/one.mkv", show+"Season 1 Extras/y.mkv")
}

// The folder with the right name is made if there are only others.
func TestMergeSeasonsNewName(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 1/one.mkv", "", s.ep(1)...)
	s.have(s.show, "S01/two.mkv", "", s.ep(2)...)
	s.merge("done", "")
	s.tree(s.tv, show+"Season 01/one.mkv", show+"Season 01/two.mkv")
}

func TestMergeSameNames(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 01/a.mkv", "good")
	s.put(show+"Season 01/a.nfo", "nfo")
	s.put(show+"Season 01/same.mkv", "same")
	s.put(show+"Season 01/season.nfo", "1")
	s.put(show+"Season 1/a.mkv", "other")
	s.put(show+"Season 1/a.nfo", "nfo")
	s.put(show+"Season 1/a.en.srt", "text")
	s.put(show+"Season 1/ab.srt", "not a's")
	s.put(show+"Season 1/same.mkv", "same")
	s.put(show+"Season 1/season.nfo", "2")
	dup := s.have(s.show, "Season 1/dup.mkv", "", s.ep(1)...)
	s.put(show+"Season 01/dup.mkv", "Season 1/dup.mkv") // not recorded, and the same
	m := s.merge("done", "")
	in := show + "Season 01/"
	s.holds(in+"a.mkv", "good")
	s.holds(in+"a (2).mkv", "other")
	s.holds(in+"a (2).en.srt", "text")
	s.holds(in+"a (2).nfo", "nfo")
	s.holds(in+"ab.srt", "not a's")
	s.holds(in+"season.nfo", "1")
	s.holds(in+"season (2).nfo", "2")
	s.tree(s.tv, in+"a.mkv", in+"a (2).mkv", in+"a.nfo", in+"a (2).nfo", in+"a (2).en.srt", in+"ab.srt", in+"same.mkv", in+"season.nfo", in+"season (2).nfo", in+"dup.mkv",
		recycle+"/…/same.mkv", recycle+"/…/dup.mkv")
	s.records(s.show, "dup.mkv adopted S01E01")
	fs, _ := s.lib.Files(s.ctx, s.show.ID)
	if fs[0].ID != dup {
		t.Error("the record didn't go to the file that stays")
	}
	s.must(s.UndoMerge(s.ctx, m.ID))
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	s.holds(show+"Season 1/a.mkv", "other")
	s.holds(show+"Season 1/same.mkv", "same")
	s.holds(show+"Season 1/season.nfo", "2")
}

func TestMergeSeasonsLeftAlone(t *testing.T) {
	for name, x := range map[string]struct {
		do  func(s *shelf)
		why string
	}{
		"link": {func(s *shelf) { s.must(os.Symlink("/etc", filepath.Join(s.show.Path, "Season 1/l"))) }, "link"},
		"another title": {func(s *shelf) {
			s.exec("UPDATE media_files SET title_id = ? WHERE path LIKE '%/b.mkv'", s.film.ID)
		}, "another title"},
		"another title, where all goes": {func(s *shelf) {
			s.have(s.show, "Season 01/d.mkv", "")
			s.exec("UPDATE media_files SET title_id = ? WHERE path LIKE '%/d.mkv'", s.film.ID)
		}, "another title"},
		"unfinished import": {func(s *shelf) {
			d := s.grab(s.show, rel("S01E03", "WEB-DL"), s.ep(3), "x.mkv")
			s.must(s.lay(s.ctx, d, s.plan(d), "move"))
		}, "import"},
		"in use, one of its folders": {func(s *shelf) {
			d := s.grab(s.show, "L", s.ep(3), "x.mkv")
			s.exec("UPDATE downloads SET state = 'seeding', path = ? WHERE id = ?", filepath.Join(s.show.Path, "Season 1/L"), d.ID)
		}, "download"},
		"a file where a folder goes": {func(s *shelf) {
			s.put(show+"Season 1/extras/x.txt", "x")
			s.put(show+"Season 01/extras", "a file")
		}, "is a file"},
		"in use by a client": {func(s *shelf) {
			d := s.grab(s.show, "L", s.ep(3), "x.mkv")
			s.exec("UPDATE downloads SET state = 'seeding', path = ? WHERE id = ?", filepath.Join(s.show.Path, "Season 1"), d.ID)
		}, "download"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			s.have(s.show, "Season 1/a.mkv", "", s.ep(1)...)
			s.have(s.show, "Season 1/b.mkv", "")
			s.have(s.show, "Season 01/c.mkv", "", s.ep(2)...)
			x.do(s)
			s.merge("stopped", x.why)
			s.merge("stopped", x.why)
			if n := len(s.merges()); n != 1 {
				t.Errorf("%d entries for one problem", n)
			}
			s.holds(show+"Season 1/a.mkv", "Season 1/a.mkv")
		})
	}
	s := newShelf(t)
	s.put(show+"Season 01/a.mkv", "a")
	s.must(os.Symlink(filepath.Join(s.show.Path, "Season 01"), filepath.Join(s.show.Path, "Season 1")))
	s.merge("", "") // a link isn't a second folder
}

// Stopped anywhere, a merge is finished by the next run.
func TestMergeInterrupted(t *testing.T) {
	for name, stop := range map[string]func(s *shelf){
		"planned": func(*shelf) {},
		"moved on disk": func(s *shelf) {
			s.must(os.Rename(filepath.Join(s.show.Path, "Season 1/a.mkv"), filepath.Join(s.show.Path, "Season 01/a.mkv")))
		},
		"scanned": func(s *shelf) {
			s.must(os.Rename(filepath.Join(s.show.Path, "Season 1/a.mkv"), filepath.Join(s.show.Path, "Season 01/a.mkv")))
			s.exec("UPDATE media_files SET missing_since = now() WHERE path LIKE '%/Season 1/a.mkv'")
			p := filepath.Join(s.show.Path, "Season 01/a.mkv")
			st, err := os.Stat(p)
			s.must(err)
			_, err = s.lib.AddFile(s.ctx, library.NewFile{TitleID: s.show.ID, Path: p, Size: st.Size(), ModifiedAt: st.ModTime(), Method: library.ImportAdopted, Episodes: s.ep(1)})
			s.must(err)
		},
		"the user deleted one": func(s *shelf) { s.must(os.Remove(filepath.Join(s.show.Path, "Season 1/n.txt"))) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			id := s.have(s.show, "Season 1/a.mkv", "", s.ep(1)...)
			s.put(show+"Season 1/n.txt", "n")
			s.put(show+"Season 01/b.txt", "b")
			m, err := s.planMerge(s.ctx, s.show, 1)
			s.must(err)
			if m == nil || m.State != "moving" {
				t.Fatal(m)
			}
			stop(s)
			s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
			if ms := s.merges(); len(ms) != 1 || ms[0].State != "done" {
				t.Fatalf("%+v", ms)
			}
			if name != "the user deleted one" {
				s.holds(show+"Season 01/n.txt", "n")
			}
			s.holds(show+"Season 01/a.mkv", "Season 1/a.mkv")
			fs, err := s.lib.Files(s.ctx, s.show.ID)
			s.must(err)
			if len(fs) != 1 || fs[0].ID != id || !fs[0].MissingSince.IsZero() || filepath.Dir(fs[0].Path) != filepath.Join(s.show.Path, "Season 01") || len(fs[0].EpisodeIDs) != 1 {
				t.Errorf("%+v", fs)
			}
		})
	}
}

func TestMergeStopsAtSurprises(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	_, err := s.planMerge(s.ctx, s.show, 1)
	s.must(err)
	s.put(show+"Season 01/a.mkv", "came meanwhile")
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	ms := s.merges()
	if ms[0].State != "stopped" || !strings.Contains(ms[0].Reason, "a.mkv") {
		t.Errorf("%+v", ms[0])
	}
	s.holds(show+"Season 1/a.mkv", "a")
	s.holds(show+"Season 01/a.mkv", "came meanwhile")
}

func TestUndoMergeRefused(t *testing.T) {
	for name, change := range map[string]func(s *shelf){
		"changed":  func(s *shelf) { s.put(show+"Season 01/a.mkv", "longer than before") },
		"gone":     func(s *shelf) { s.must(os.Remove(filepath.Join(s.show.Path, "Season 01/a.mkv"))) },
		"occupied": func(s *shelf) { s.put(show+"Season 1/a.mkv", "new") },
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			s.put(show+"Season 1/a.mkv", "a")
			s.put(show+"Season 1/z.mkv", "z")
			s.put(show+"Season 01/b.mkv", "b")
			m := s.merge("done", "")
			change(s)
			var refused *decision.Refused
			if err := s.UndoMerge(s.ctx, m.ID); !errors.As(err, &refused) || !strings.Contains(refused.Reason, "a.mkv") {
				t.Fatal(err)
			}
			s.holds(show+"Season 01/z.mkv", "z")
			if s.merges()[0].State != "done" {
				t.Error(s.merges()[0].State)
			}
		})
	}
}

// A hardlinked torrent is cleaned up only if its file is in the library, so
// the import has to know where that went.
func TestMergeThenTidy(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	s.have(s.show, "Season 1/one.mkv", "", s.ep(1)...)
	d := s.torrent(s.grab(s.show, r, s.ep(2), r+".mkv"), downloadclient.HardlinkNow)
	s.client.items[r] = downloadclient.Item{ID: r, State: downloadclient.Seeding, Path: d.Path}
	s.must(s.bring(s.ctx, d.ID))
	s.put(show+"Season 01/x.txt", "x")
	s.merge("done", "")
	s.exec("UPDATE downloads SET state = 'importing' WHERE id = ?", d.ID)
	s.client.items[r] = downloadclient.Item{ID: r, State: downloadclient.Completed, Path: d.Path}
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.removed(r + " with files")
	s.tree(s.tv, show+"Season 01/one.mkv", show+"Season 01/"+r+".mkv", show+"Season 01/x.txt")
}

// An import has the season that it filled looked at.
func TestImportQueuesMerge(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	s.have(s.show, "Season 1/one.mkv", "", s.ep(1)...)
	s.put(show+"Season 01/x.txt", "x")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.must(s.bring(s.ctx, d.ID))
	s.queued(`{"title": "` + s.show.ID.String() + `", "seasons": [1]}`)
}

// Waiting merges are tried again once an hour; those that stopped halfway, or
// that the user undid, aren't.
func TestQueueMerges(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	link := filepath.Join(s.show.Path, "Season 1/l")
	s.must(os.Symlink("/etc", link))
	s.merge("stopped", "link")
	s.must(s.queueMerges(s.ctx))
	s.queued()
	s.exec("UPDATE season_merges SET updated_at = now() - interval '2 hours'")
	s.must(s.queueMerges(s.ctx))
	s.queued(`{"title": "` + s.show.ID.String() + `", "seasons": [1]}`)
	s.exec("DELETE FROM jobs")
	s.merge("stopped", "link") // it was tried just now
	s.must(s.queueMerges(s.ctx))
	s.queued()
	s.must(os.Remove(link))
	m := s.merge("done", "")
	if len(s.merges()) != 1 || len(m.Moves) != 1 || !m.Moves[0].Moved {
		t.Errorf("%+v", s.merges())
	}
	s.exec("UPDATE season_merges SET updated_at = now() - interval '2 hours', state = 'stopped', reason = 'x', undo = true")
	s.must(s.queueMerges(s.ctx))
	s.queued()
	s.exec("UPDATE season_merges SET state = 'moving', reason = '', undo = false")
	s.must(s.queueMerges(s.ctx))
	s.queued(`{"title": "` + s.show.ID.String() + `", "seasons": [1]}`)
}

// Solved by hand, there's nothing left to say about it.
func TestMergeSolvedByHand(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 01/b.mkv", "b")
	s.must(os.MkdirAll(filepath.Join(s.show.Path, "Season 1"), 0o755))
	s.must(os.Symlink("/etc", filepath.Join(s.show.Path, "Season 1/l")))
	s.merge("stopped", "link")
	s.must(os.RemoveAll(filepath.Join(s.show.Path, "Season 1")))
	s.merge("", "")
}

func TestMergeIntoLink(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"S01/b.mkv", "b")
	s.put("elsewhere/c.mkv", "c")
	s.must(os.Symlink(filepath.Join(s.tv, "elsewhere"), filepath.Join(s.show.Path, "Season 01")))
	s.merge("stopped", "Season 01 isn't a folder")
	s.holds(show+"Season 1/a.mkv", "a")
}

// Both copies are recorded: the one that stays gets the other's episodes too.
func TestMergeIdenticalRecorded(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 1/x.mkv", "", s.ep(1)...)
	stays := s.have(s.show, "Season 01/x.mkv", "", s.ep(2)...)
	s.put(show+"Season 01/x.mkv", "Season 1/x.mkv")
	st, err := os.Stat(filepath.Join(s.show.Path, "Season 01/x.mkv"))
	s.must(err)
	s.exec("UPDATE media_files SET size = ?, modified_at = ? WHERE id = ?", st.Size(), st.ModTime(), stays)
	m := s.merge("done", "")
	s.records(s.show, "x.mkv adopted S01E01 S01E02")
	if fs, _ := s.lib.Files(s.ctx, s.show.ID); fs[0].ID != stays {
		t.Error("the record of the file that stays was replaced")
	}
	s.tree(s.tv, show+"Season 01/x.mkv", recycle+"/…/x.mkv")
	s.must(s.UndoMerge(s.ctx, m.ID))
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	s.tree(s.tv, show+"Season 1/x.mkv", show+"Season 01/x.mkv")
	if es, _ := os.ReadDir(filepath.Join(s.tv, recycle)); len(es) != 0 {
		t.Error("an empty folder is left in the recycle folder")
	}
}

// Stopped halfway, what was moved can still be undone.
func TestUndoStoppedMerge(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 1/b.mkv", "b")
	s.put(show+"Season 01/c.mkv", "c")
	m, err := s.planMerge(s.ctx, s.show, 1)
	s.must(err)
	s.put(show+"Season 01/b.mkv", "came meanwhile")
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	if got := s.merges()[0]; got.State != MergeStopped || len(got.Moves) != 1 {
		t.Fatalf("%+v", got)
	}
	s.must(s.UndoMerge(s.ctx, m.ID))
	s.must(s.mergeSeasons(s.ctx, s.show.ID, []int{1}))
	s.merge("undone", "")
	s.tree(s.tv, show+"Season 1/a.mkv", show+"Season 1/b.mkv", show+"Season 01/b.mkv", show+"Season 01/c.mkv")
}

// A title whose folder can't be seen has lost no files.
func TestMergeNotMounted(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	_, err := s.planMerge(s.ctx, s.show, 1)
	s.must(err)
	s.must(os.Rename(s.show.Path, s.show.Path+".away"))
	if s.mergeSeasons(s.ctx, s.show.ID, nil) == nil {
		t.Fatal("no error")
	}
	s.must(os.Rename(s.show.Path+".away", s.show.Path))
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	s.tree(s.tv, show+"Season 01/a.mkv", show+"Season 01/b.mkv")
}

// Files don't move while a scan looks at them.
func TestMergeWaitsForScan(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	done := make(chan error, 1)
	s.must(s.lib.HoldFiles(s.ctx, s.show.ID, func(context.Context) error {
		go func() { done <- s.mergeSeasons(s.ctx, s.show.ID, []int{1}) }()
		select {
		case err := <-done:
			t.Errorf("didn't wait: %v", err)
			done <- err
		case <-time.After(300 * time.Millisecond):
		}
		s.holds(show+"Season 1/a.mkv", "a")
		return nil
	}))
	s.must(<-done)
	s.holds(show+"Season 01/a.mkv", "a")
}

// Subtitles stay with the video they are named after, and all of a video's
// files get the same number.
func TestMergeCompanions(t *testing.T) {
	s := newShelf(t)
	in := show + "Season 01/"
	s.put(in+"a.mkv", "good")
	s.put(in+"a (2).en.srt", "someone's")
	s.put(show+"Season 1/a.mkv", "other")
	s.put(show+"Season 1/a.en.srt", "text")
	s.put(show+"Season 1/a.b.mkv", "b")
	s.put(show+"Season 1/a.b.srt", "b text")
	s.merge("done", "")
	s.tree(s.tv, in+"a.mkv", in+"a (2).en.srt", in+"a (3).mkv", in+"a (3).en.srt", in+"a.b.mkv", in+"a.b.srt")
}

// What changed since it was planned is left where it is.
func TestMergeChangedMeanwhile(t *testing.T) {
	for name, x := range map[string]struct {
		do  func(s *shelf)
		why string
	}{
		"the file":           {func(s *shelf) { s.put(show+"Season 1/a.mkv", "a, but longer") }, "a.mkv has changed"},
		"the one that stays": {func(s *shelf) { s.put(show+"Season 01/same.mkv", "SAME") }, "same.mkv has changed"},
		"the title's folder": {func(s *shelf) {
			to := filepath.Join(s.tv, "Elsewhere")
			s.must(os.Mkdir(to, 0o755))
			s.exec("UPDATE titles SET path = ? WHERE id = ?", to, s.show.ID)
		}, "folder of Dark Matter has changed"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			s.put(show+"Season 1/a.mkv", "a")
			s.put(show+"Season 1/same.mkv", "same")
			s.put(show+"Season 01/same.mkv", "same")
			_, err := s.planMerge(s.ctx, s.show, 1)
			s.must(err)
			x.do(s)
			s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
			if m := s.merges()[0]; m.State != MergeStopped || !strings.Contains(m.Reason, x.why) {
				t.Errorf("%s %q", m.State, m.Reason)
			}
			s.holds(show+"Season 1/same.mkv", "same")
		})
	}
}

// Stopped after an identical file went to the recycle folder: it only counts
// as a copy if it still is one.
func TestMergeInterruptedCopy(t *testing.T) {
	for name, content := range map[string]string{"same": "same", "changed": "SAME"} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			s.put(show+"Season 1/same.mkv", "same")
			s.put(show+"Season 01/same.mkv", "same")
			m, err := s.planMerge(s.ctx, s.show, 1)
			s.must(err)
			to := filepath.Join(s.tv, m.Moves[0].Path)
			s.must(os.MkdirAll(filepath.Dir(to), 0o755))
			s.must(os.Rename(filepath.Join(s.show.Path, "Season 1/same.mkv"), to))
			s.put(show+"Season 01/same.mkv", content)
			s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
			if got := s.merges()[0]; (got.State == Merged) != (content == "same") {
				t.Errorf("%s %q", got.State, got.Reason)
			}
		})
	}
}

// The records of an identical copy go with it: nothing waits for the user, and
// Curator doesn't claim to have written the sidecar that stays.
func TestMergeIdenticalRecords(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 1/x.mkv", "", s.ep(1)...)
	for _, dir := range []string{"Season 1/", "Season 01/"} {
		s.put(show+dir+"x.nfo", "nfo")
	}
	s.put(show+"Season 01/x.mkv", "Season 1/x.mkv")
	s.exec(`INSERT INTO library_nfo_sidecars (root_folder_id, path, title_path, scope, snapshot, document, exported_snapshot)
		VALUES (?, ?, ?, 'episodedetails', '{}', '{}', '{"Size":1}')`, s.show.RootFolderID, filepath.Join(s.show.Path, "Season 1/x.nfo"), s.show.Path)
	s.exec(`INSERT INTO unmatched (id, path, kind, library, root_folder_id, title_id, reason) VALUES (?, ?, 'file', 'tv', ?, ?, 'x')`,
		db.NewID(), filepath.Join(s.show.Path, "Season 01/x.mkv"), s.show.RootFolderID, s.show.ID)
	s.merge("done", "")
	s.records(s.show, "x.mkv adopted S01E01")
	var n int
	s.must(s.db.Bun.NewRaw("SELECT (SELECT count(*) FROM library_nfo_sidecars) + (SELECT count(*) FROM unmatched)").Scan(s.ctx, &n))
	if n != 0 {
		t.Errorf("%d records are left", n)
	}
}

// A name that a file gets isn't one that another file there has, or gets.
func TestMergeNumberedNames(t *testing.T) {
	s := newShelf(t)
	in := show + "Season 01/"
	s.put(in+"a.mkv", "1")
	s.put(in+"x.txt", "1")
	for _, f := range []string{"a.mkv", "a.srt", "a (2).mkv", "a (2).srt", "a (3).srt", "x.txt", "x (2).txt"} {
		s.put(show+"Season 1/"+f, "Season 1/"+f)
	}
	m := s.merge("done", "")
	s.holds(in+"a.mkv", "1")
	s.holds(in+"a (2).mkv", "Season 1/a (2).mkv")
	s.holds(in+"a (2).srt", "Season 1/a (2).srt")
	s.holds(in+"a (3).srt", "Season 1/a (3).srt")
	s.holds(in+"a (4).mkv", "Season 1/a.mkv")
	s.holds(in+"a (4).srt", "Season 1/a.srt")
	s.holds(in+"x (2).txt", "Season 1/x (2).txt")
	s.holds(in+"x (3).txt", "Season 1/x.txt")
	s.must(s.UndoMerge(s.ctx, m.ID))
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	s.holds(show+"Season 1/a.mkv", "Season 1/a.mkv")
}

// everything Curator knows about the title's files.
func (s *shelf) known() string {
	s.Helper()
	var out string
	s.must(s.db.Bun.NewRaw(`SELECT jsonb_pretty(jsonb_build_object(
		'files', (SELECT jsonb_agg(to_jsonb(f) ORDER BY path) FROM media_files f),
		'episodes', (SELECT jsonb_agg(to_jsonb(e) ORDER BY file_id, episode_id) FROM episode_files e),
		'unmatched', (SELECT jsonb_agg(to_jsonb(u) ORDER BY path) FROM unmatched u),
		'sidecars', (SELECT jsonb_agg(to_jsonb(n) ORDER BY path) FROM library_nfo_sidecars n),
		'imports', (SELECT jsonb_agg(to_jsonb(i) ORDER BY id) FROM import_files i)))`).Scan(s.ctx, &out))
	return out
}

// Undo brings back what was known about identical copies, whichever of the
// two files had a record.
func TestUndoIdentical(t *testing.T) {
	setup := func(t *testing.T, was, stays bool) *shelf {
		s := newShelf(t)
		d := s.grab(s.show, rel("S01E01", "WEB-DL"), s.ep(1), "i.mkv")
		s.must(s.lay(s.ctx, d, s.plan(d), "move"))
		s.exec("UPDATE import_files SET state = 'recorded', target = ?", show+"Season 1/x.mkv")
		s.exec("UPDATE downloads SET state = 'imported'")
		for _, x := range []struct {
			dir      string
			recorded bool
			ep       int
		}{{"Season 1/", was, 1}, {"S01/", was, 3}, {"Season 01/", stays, 2}} {
			p := filepath.Join(s.show.Path, x.dir, "x.mkv")
			if x.recorded {
				id := s.have(s.show, x.dir+"x.mkv", "", s.ep(x.ep)...)
				s.put(show+x.dir+"x.mkv", "same")
				s.must(os.Chtimes(p, time.Time{}, time.Date(2026, 1, x.ep, 0, 0, 0, 0, time.UTC)))
				st, err := os.Stat(p)
				s.must(err)
				s.exec("UPDATE media_files SET size = ?, modified_at = ? WHERE id = ?", st.Size(), st.ModTime(), id)
			} else {
				s.put(show+x.dir+"x.mkv", "same")
				s.exec(`INSERT INTO unmatched (id, path, kind, library, root_folder_id, title_id, reason) VALUES (?, ?, 'file', 'tv', ?, ?, 'x')`,
					db.NewID(), p, s.show.RootFolderID, s.show.ID)
			}
			s.put(show+x.dir+"x.nfo", "nfo")
			s.exec(`INSERT INTO library_nfo_sidecars (root_folder_id, path, title_path, scope, snapshot, document, exported_snapshot)
				VALUES (?, ?, ?, 'episodedetails', '{}', '{}', '{"Size":1}')`, s.show.RootFolderID, filepath.Join(s.show.Path, x.dir, "x.nfo"), s.show.Path)
		}
		return s
	}
	for name, x := range map[string][2]bool{"both": {true, true}, "the copy": {true, false}, "the one that stays": {false, true}, "neither": {false, false}} {
		t.Run(name, func(t *testing.T) {
			s := setup(t, x[0], x[1])
			before := s.known()
			m := s.merge("done", "")
			if s.known() == before {
				t.Fatal("nothing changed")
			}
			s.must(s.UndoMerge(s.ctx, m.ID))
			s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
			if m := s.merges()[0]; m.State != MergeUndone {
				t.Fatalf("%s %s", m.State, m.Reason)
			}
			if after := s.known(); after != before {
				t.Errorf("before %s\nafter %s", before, after)
			}
		})
	}
	t.Run("kept file was marked missing", func(t *testing.T) {
		s := setup(t, true, true)
		path := filepath.Join(s.show.Path, "Season 01/x.mkv")
		old := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
		s.exec("UPDATE media_files SET modified_at = ? WHERE path = ?", old, path)
		before := s.known()
		s.exec("UPDATE media_files SET missing_since = now() WHERE path = ?", path)
		m := s.merge("done", "")
		var present bool
		s.must(s.db.Bun.NewRaw("SELECT missing_since IS NULL AND modified_at = ? FROM media_files WHERE path = ?",
			old, path).Scan(s.ctx, &present))
		if !present {
			t.Fatal("kept file still missing or its previous probe timestamp was lost")
		}
		s.must(s.UndoMerge(s.ctx, m.ID))
		s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
		if after := s.known(); after != before {
			t.Errorf("before %s\nafter %s", before, after)
		}
	})
	// What the user changed since is kept.
	t.Run("other content", func(t *testing.T) {
		s := setup(t, true, false)
		m := s.merge("done", "")
		s.exec("UPDATE media_files SET size = 99 WHERE path LIKE '%/Season 01/x.mkv'") // an upgrade, say
		s.must(s.UndoMerge(s.ctx, m.ID))
		s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
		if m := s.merges()[0]; m.State != MergeUndone {
			t.Fatalf("%s %s", m.State, m.Reason)
		}
		var got []string
		s.must(s.db.Bun.NewRaw(`SELECT split_part(path, '/', -2) || ' ' || size FROM media_files
			UNION ALL SELECT 'unmatched ' || path FROM unmatched ORDER BY 1`).Scan(s.ctx, &got))
		if strings.Join(got, ", ") != "S01 4, Season 01 99, Season 1 4" {
			t.Errorf("%q", got)
		}
	})
	t.Run("episodes changed", func(t *testing.T) {
		s := setup(t, true, true)
		m := s.merge("done", "")
		s.exec("DELETE FROM episode_files WHERE episode_id = ?", s.ep(2)[0])
		s.must(s.UndoMerge(s.ctx, m.ID))
		s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
		var stays []string
		s.must(s.db.Bun.NewRaw(`SELECT e.number::text FROM episode_files l JOIN media_files f ON f.id = l.file_id JOIN episodes e ON e.id = l.episode_id
			WHERE f.path LIKE '%/Season 01/x.mkv' ORDER BY 1`).Scan(s.ctx, &stays))
		if strings.Join(stays, " ") != "1 3" {
			t.Errorf("the file that stayed has episodes %q", stays)
		}
	})
}

// Only what moves mustn't be in use; what stays may be.
func TestMergeWhileSeedingFromTarget(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	d := s.grab(s.show, "L", s.ep(3), "x.mkv")
	s.exec("UPDATE downloads SET state = 'seeding', path = ? WHERE id = ?", filepath.Join(s.show.Path, "Season 01/b.mkv"), d.ID)
	s.merge("done", "")
	s.holds(show+"Season 01/a.mkv", "a")
}

// What is written into a folder while a merge waits for its turn goes along.
func TestMergePlansAfterWaiting(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 1/old.nfo", "old")
	s.put(show+"Season 01/b.mkv", "b")
	done := make(chan error, 1)
	s.must(s.lib.HoldFiles(s.ctx, s.show.ID, func(context.Context) error {
		go func() { done <- s.mergeSeasons(s.ctx, s.show.ID, []int{1}) }()
		time.Sleep(300 * time.Millisecond)
		s.put(show+"Season 1/new.nfo", "new")
		s.put(show+"Season 1/old.nfo", "changed")
		return nil
	}))
	s.must(<-done)
	if m := s.merges()[0]; m.State != Merged {
		t.Errorf("%s %s", m.State, m.Reason)
	}
	s.tree(s.tv, show+"Season 01/a.mkv", show+"Season 01/b.mkv", show+"Season 01/new.nfo", show+"Season 01/old.nfo")
}

// A title's folder that's gone doesn't mean that the user deleted its files.
func TestMergeFolderGoneMeanwhile(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	m, err := s.planMerge(s.ctx, s.show, 1)
	s.must(err)
	s.must(os.Rename(s.show.Path, s.show.Path+" x"))
	if err := s.moveOne(s.ctx, m, &m.Moves[0]); err == nil {
		t.Error("the file counts as deleted")
	}
	if n := len(s.merges()[0].Moves); n != 1 {
		t.Errorf("%d moves are left", n)
	}
}

// What another try can't solve stops a merge, with the reason.
func TestMergeNamesThatCannotBe(t *testing.T) {
	long := strings.Repeat("a", 250) + ".mkv"
	for name, x := range map[string]struct {
		files []string
		why   string
	}{
		"too long":  {[]string{"Season 1/" + long, "Season 01/" + long}, "too long"},
		"not UTF-8": {[]string{"Season 1/caf\xe9.srt", "Season 01/b.mkv"}, "UTF-8"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			for _, f := range x.files {
				p := filepath.Join(s.show.Path, f)
				s.must(os.MkdirAll(filepath.Dir(p), 0o755))
				if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
					t.Skip("this filesystem refuses the name:", err)
				}
			}
			s.merge("stopped", x.why)
			s.holds(show+x.files[0], x.files[0])
		})
	}
}

func TestUndoTwoMerges(t *testing.T) {
	s := newShelf(t)
	for _, f := range []string{"Season 1/a.mkv", "Season 01/b.mkv", "Season 2/c.mkv", "Season 02/d.mkv"} {
		s.put(show+f, f)
	}
	s.must(s.mergeSeasons(s.ctx, s.show.ID, []int{1, 2}))
	for _, m := range s.merges() {
		s.must(s.UndoMerge(s.ctx, m.ID))
	}
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	for _, f := range []string{"Season 1/a.mkv", "Season 01/b.mkv", "Season 2/c.mkv", "Season 02/d.mkv"} {
		s.holds(show+f, f)
	}
}

func TestUndoOlderMerge(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	first := s.merge("done", "")
	s.put(show+"Season 1/c.mkv", "c")
	s.merge("done", "")
	s.must(s.UndoMerge(s.ctx, first.ID))
	s.must(s.mergeSeasons(s.ctx, s.show.ID, []int{1}))
	s.tree(s.tv, show+"Season 1/a.mkv", show+"Season 01/b.mkv", show+"Season 01/c.mkv")
}

func TestUndoAfterFolderChanged(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	m := s.merge("done", "")
	s.must(os.Rename(s.show.Path, s.show.Path+" x"))
	s.exec("UPDATE titles SET path = path || ' x' WHERE id = ?", s.show.ID)
	var no *decision.Refused
	if err := s.UndoMerge(s.ctx, m.ID); !errors.As(err, &no) || !strings.Contains(no.Reason, "folder") {
		t.Error(err)
	}
}

// The user may correct a file after its record went to the identical one.
func TestUndoKeepsCorrection(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 1/x.mkv", "", s.ep(1)...)
	s.put(show+"Season 01/x.mkv", "Season 1/x.mkv")
	m := s.merge("done", "")
	s.exec("UPDATE episode_files SET episode_id = ?", s.ep(3)[0])
	s.exec("UPDATE media_files SET release_name = 'corrected'")
	s.must(s.UndoMerge(s.ctx, m.ID))
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	s.records(s.show, "x.mkv adopted S01E03")
	if fs, _ := s.lib.Files(s.ctx, s.show.ID); fs[0].Path != filepath.Join(s.show.Path, "Season 1/x.mkv") || fs[0].ReleaseName != "corrected" {
		t.Errorf("%+v", fs[0])
	}
}

// Stopped before the records followed, a scan may list the file as unknown.
func TestMergeResumedAfterScan(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 1/x.mkv", "", s.ep(1)...)
	s.put(show+"Season 01/b.mkv", "b")
	_, err := s.planMerge(s.ctx, s.show, 1)
	s.must(err)
	at := filepath.Join(s.show.Path, "Season 01/x.mkv")
	s.must(os.Rename(filepath.Join(s.show.Path, "Season 1/x.mkv"), at))
	s.exec(`INSERT INTO unmatched (id, path, kind, library, root_folder_id, title_id, reason) VALUES (?, ?, 'file', 'tv', ?, ?, 'x')`,
		db.NewID(), at, s.show.RootFolderID, s.show.ID)
	s.merge("done", "")
	s.records(s.show, "x.mkv adopted S01E01")
	var n int
	s.must(s.db.Bun.NewRaw("SELECT count(*) FROM unmatched").Scan(s.ctx, &n))
	if n != 0 {
		t.Error("a recorded file still waits for the user")
	}
}

// A video doesn't end up beside another one's subtitles.
func TestMergeBesideOrphan(t *testing.T) {
	s := newShelf(t)
	in := show + "Season 01/"
	s.put(in+"a.en.srt", "orphan")
	s.put(in+"a.ass", "same")
	s.put(in+"b.nfo", "same")
	for f, c := range map[string]string{"a.mkv": "a", "a.en.srt": "a's", "a.nfo": "a's", "a.ass": "same", "b.mkv": "b", "b.nfo": "same"} {
		s.put(show+"Season 1/"+f, c)
	}
	s.merge("done", "")
	s.holds(in+"a.en.srt", "orphan")
	s.holds(in+"a (2).mkv", "a")
	s.holds(in+"a (2).en.srt", "a's")
	s.holds(in+"a (2).nfo", "a's")
	s.holds(in+"a (2).ass", "same")
	s.holds(in+"b.mkv", "b") // an identical one isn't in the way
	s.holds(in+"b.nfo", "same")
}

// Work that keeps failing is tried hourly, not each time that the clients are
// asked, and what a surprise stopped halfway is tried too.
func TestQueueMergesHourly(t *testing.T) {
	s := newShelf(t)
	id := db.NewID()
	s.exec("INSERT INTO season_merges (id, title_id, season, root, folder, state, updated_at) VALUES (?, ?, 1, '/x', 'a/b', 'moving', now() - interval '2 hours')", id, s.show.ID)
	s.must(s.queueMerges(s.ctx))
	s.queued(`{"title":"` + s.show.ID.String() + `","seasons":[1]}`)
	s.exec("DELETE FROM jobs")
	s.must(s.queueMerges(s.ctx))
	s.queued()
	s.exec("UPDATE season_merges SET state = 'stopped', reason = 'x', updated_at = now() - interval '2 hours'")
	s.exec("INSERT INTO season_moves (id, merge_id, was, path, size, modified_at, moved) VALUES (?, ?, 'a', 'b', 1, now(), true)", db.NewID(), id)
	s.must(s.queueMerges(s.ctx))
	s.queued(`{"title":"` + s.show.ID.String() + `","seasons":[1]}`)
	// Once there's a newer one, that one counts.
	s.exec("DELETE FROM jobs")
	s.exec("UPDATE season_merges SET updated_at = now() - interval '2 hours'")
	s.exec("INSERT INTO season_merges (id, title_id, season, root, folder, state) VALUES (?, ?, 1, '/x', 'a/b', 'done')", db.NewID(), s.show.ID)
	s.must(s.queueMerges(s.ctx))
	s.queued()
}

// recorded are the title's files by folder, with their episodes.
func (s *shelf) recorded() string {
	s.Helper()
	var out []string
	s.must(s.db.Bun.NewRaw(`SELECT split_part(f.path, '/', -2) || ' ' || coalesce((SELECT string_agg(e.number::text, '+' ORDER BY e.number)
		FROM episode_files l JOIN episodes e ON e.id = l.episode_id WHERE l.file_id = f.id), '-') FROM media_files f
		UNION ALL SELECT 'unmatched ' || split_part(path, '/', -2) FROM unmatched ORDER BY 1`).Scan(s.ctx, &out))
	return strings.Join(out, ", ")
}

func TestUndoResumedAfterScan(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 1/x.mkv", "", s.ep(1)...)
	s.put(show+"Season 01/x.mkv", "Season 1/x.mkv")
	m := s.merge("done", "")
	s.must(s.UndoMerge(s.ctx, m.ID))
	was := filepath.Join(s.show.Path, "Season 1/x.mkv")
	s.must(os.MkdirAll(filepath.Dir(was), 0o755))
	s.must(os.Rename(filepath.Join(s.tv, m.Moves[0].Path), was))
	s.exec(`INSERT INTO unmatched (id, path, kind, library, root_folder_id, title_id, reason) VALUES (?, ?, 'file', 'tv', ?, ?, 'x')`,
		db.NewID(), was, s.show.RootFolderID, s.show.ID)
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	if got := s.recorded(); got != "Season 1 1" {
		t.Error(got)
	}
}

// The file that stayed may have moved since: it's found by its record.
func TestUndoOldestFirst(t *testing.T) {
	for name, both := range map[string]bool{"both recorded": true, "only the copy": false} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			record := func(dir string, ep int) {
				id := s.have(s.show, dir+"/x.mkv", "", s.ep(ep)...)
				s.put(show+dir+"/x.mkv", "same")
				st, err := os.Stat(filepath.Join(s.show.Path, dir, "x.mkv"))
				s.must(err)
				s.exec("UPDATE media_files SET size = ?, modified_at = ? WHERE id = ?", st.Size(), st.ModTime(), id)
			}
			s.put(show+"Season 01/b.txt", "b")
			want := "S01 2"
			if both {
				record("Season 1", 1)
				want = "S01 2, Season 1 1"
			} else {
				s.put(show+"Season 1/x.mkv", "same")
			}
			one := s.merge("done", "")
			record("S01", 2)
			two := s.merge("done", "")
			for _, m := range []SeasonMerge{one, two} {
				s.must(s.UndoMerge(s.ctx, m.ID))
				s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
			}
			if got := s.recorded(); got != want {
				t.Errorf("%s, want %s", got, want)
			}
		})
	}
}

// Another program may write a file while the others move.
func TestMergeFileAddedMeanwhile(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	_, err := s.planMerge(s.ctx, s.show, 1)
	s.must(err)
	s.put(show+"Season 1/a.en.srt", "new")
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	s.tree(s.tv, show+"Season 01/a.mkv", show+"Season 01/a.en.srt", show+"Season 01/b.mkv")
}

func TestMergeFileAddedWhileMoving(t *testing.T) {
	s := newShelf(t)
	for i := range 200 {
		s.put(fmt.Sprintf(show+"Season 1/%03d.txt", i), "x")
	}
	s.put(show+"Season 01/b.mkv", "b")
	added := make(chan error, 1)
	go func() {
		for range 5000 {
			if _, err := os.Stat(filepath.Join(s.show.Path, "Season 01/000.txt")); err == nil {
				added <- os.WriteFile(filepath.Join(s.show.Path, "Season 1/late.srt"), []byte("late"), 0o644)
				return
			}
			time.Sleep(time.Millisecond)
		}
		added <- errors.New("nothing moved")
	}()
	s.must(s.mergeSeasons(s.ctx, s.show.ID, []int{1}))
	s.must(<-added)
	s.holds(show+"Season 01/late.srt", "late")
}

func TestMergeRefusedLeavesNoFolders(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write anywhere")
	}
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "same")
	s.put(show+"Season 01/a.mkv", "same")
	dir := filepath.Join(s.show.Path, "Season 1")
	s.must(os.Chmod(dir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	s.merge("stopped", "can't be moved")
	if es, _ := os.ReadDir(filepath.Join(s.tv, recycle)); len(es) != 0 {
		t.Error("empty folders are left in the recycle folder")
	}
}

func TestUndoFileInTheWay(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	m := s.merge("done", "")
	at := filepath.Join(s.show.Path, "Season 1")
	s.must(os.WriteFile(at, []byte("x"), 0o644))
	var no *decision.Refused
	if err := s.UndoMerge(s.ctx, m.ID); !errors.As(err, &no) {
		t.Error(err)
	}
	s.must(os.Remove(at))
	s.must(s.UndoMerge(s.ctx, m.ID))
	s.must(os.WriteFile(at, []byte("x"), 0o644))
	s.must(s.mergeSeasons(s.ctx, s.show.ID, nil))
	if m := s.merges()[0]; m.State != MergeStopped || !strings.Contains(m.Reason, "Season 1") {
		t.Errorf("%s %q", m.State, m.Reason)
	}
}

// A merge that stopped halfway, and that the user finished by hand, is done.
func TestMergeFinishedByHand(t *testing.T) {
	s := newShelf(t)
	s.put(show+"Season 1/a.mkv", "a")
	s.put(show+"Season 01/b.mkv", "b")
	s.merge("done", "")
	s.exec("UPDATE season_merges SET state = 'stopped', reason = 'x'")
	s.merge("done", "")
}

// The library's format says what a season's folder is called, for a merge and
// for the first import of a season.
func TestSeasonFolderByFormat(t *testing.T) {
	s := newShelf(t)
	s.seasonName = func(_ context.Context, t library.Title, n int) (string, error) {
		return fmt.Sprintf("Season %d", n), nil
	}
	s.have(s.show, "Season 1/one.mkv", "", s.ep(1)...)
	s.have(s.show, "Season 01/two.mkv", "", s.ep(2)...)
	s.merge("done", "")
	s.tree(s.tv, show+"Season 1/one.mkv", show+"Season 1/two.mkv")

	s = newShelf(t)
	s.seasonName = func(context.Context, library.Title, int) (string, error) { return "S1", nil }
	if p := s.plan(s.grab(s.show, rel("S01E01", "WEB-DL"), s.ep(1), rel("S01E01", "WEB-DL")+".mkv")); p.Problem != "" || !strings.Contains(p.Files[0].Target, "/S1/") {
		t.Errorf("%+v", p)
	}
	for _, bad := range []string{"", "a/b", ".", ".."} {
		s.seasonName = func(context.Context, library.Title, int) (string, error) { return bad, nil }
		if got := s.seasonFolder(s.ctx, s.show, 1); got != "Season 01" {
			t.Errorf("%q gives %q", bad, got)
		}
	}
}

// While a title's names change, no import goes into its folder.
func TestImportWaitsForRename(t *testing.T) {
	s := newShelf(t)
	d := s.grab(s.show, rel("S01E01", "WEB-DL"), s.ep(1), rel("S01E01", "WEB-DL")+".mkv")
	s.exec("INSERT INTO renames (id, library, state, formats) VALUES (?, 'tv', 'renaming', '{}')", d.ID)
	s.exec("INSERT INTO rename_titles (id, rename_id, title_id, root, folder, new_folder, state) VALUES (?, ?, ?, ?, ?, ?, 'moving')", d.ID, d.ID, s.show.ID, s.tv, s.show.Path, s.show.Path+" new")
	s.must(s.bring(s.ctx, d.ID))
	if got := s.get(d.ID); got.State != search.Importing || got.InLibrary {
		t.Errorf("%+v", got)
	}
	s.tree(s.tv)
	if err := s.mergeSeasons(s.ctx, s.show.ID, []int{1}); err == nil {
		t.Error("season folders were merged meanwhile")
	}
	s.exec("UPDATE rename_titles SET state = 'done'")
	s.must(s.bring(s.ctx, d.ID))
	if got := s.get(d.ID); !got.InLibrary {
		t.Errorf("%+v", got)
	}
}
