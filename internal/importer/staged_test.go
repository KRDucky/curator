package importer

import (
	"testing"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/search"
)

func (s *shelf) staged(what string, err error) {
	s.Helper()
	if !library.IsStaged(err) {
		s.Errorf("%s: %v; want it refused as staged", what, err)
	}
}

func (s *shelf) stage(on bool) { s.exec("UPDATE titles SET staged = ?", on) }

func TestImportIntoStaged(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 01/old.mkv", rel("S01E02", "WEB-DL"), s.ep(2)...)
	r := rel("S01E02", "BluRay")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.stage(true)
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Blocked, "is still staged")
	s.tree(s.tv, season1+"old.mkv")
	s.tree(s.drop, r+"/"+r+".mkv")
	s.removed()
	s.staged("retry", s.Retry(s.ctx, d.ID))
	s.staged("remove with files", s.Remove(s.ctx, d.ID, RemoveOptions{Files: true}))
	s.is(d.ID, search.Blocked, "is still staged")
	s.tree(s.drop, r+"/"+r+".mkv")

	s.stage(false)
	s.must(s.Retry(s.ctx, d.ID))
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Imported, "")
	s.records(s.show, r+".mkv move S01E02")
}

// What is in the library already isn't tidied up after either, but it needs
// nobody: it goes on by itself.
func TestStagedKeepsImportedDownload(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.exec("UPDATE downloads SET in_library = true WHERE id = ?", d.ID)
	s.stage(true)
	s.must(s.bring(s.ctx, d.ID))
	s.is(d.ID, search.Importing, "")
	s.tree(s.drop, r+"/"+r+".mkv")
	s.removed()
}

func TestStagedRemoveWithoutFiles(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.exec("UPDATE downloads SET state = 'blocked', reason = 'x' WHERE id = ?", d.ID)
	s.stage(true)
	s.must(s.Remove(s.ctx, d.ID, RemoveOptions{}))
	s.is(d.ID, search.Removed, "You removed it")
}

func TestStagedSeasonsStay(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 1/one.mkv", "", s.ep(1)...)
	s.have(s.show, "Season 01/two.mkv", "", s.ep(2)...)
	s.stage(true)
	s.merge("", "")
	s.tree(s.tv, show+"Season 1/one.mkv", show+"Season 01/two.mkv")
	s.stage(false)
	m := s.merge("done", "")
	s.stage(true)
	s.staged("undo", s.UndoMerge(s.ctx, m.ID))
	s.tree(s.tv, show+"Season 01/one.mkv", show+"Season 01/two.mkv")
}
