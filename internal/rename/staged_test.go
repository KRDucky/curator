package rename

import (
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/metadata"
)

// The names of a staged title are changed by applying it, not with the rest
// of the library.
func TestRenameLeavesStagedAlone(t *testing.T) {
	h := newHouse(t)
	h.have(h.show, "a.mkv", "webdl-1080p", "S01E01")
	was := tree(t, h.tv)
	id, err := h.Preview(h.ctx, metadata.LibraryTV, plainNames)
	h.must(err)
	h.must(h.run(h.ctx, id))
	r, err := h.Report(h.ctx, metadata.LibraryTV, id, 0)
	h.must(err)
	if r.Changes == 0 {
		t.Fatalf("%+v", r)
	}
	// Staged after the preview.
	h.exec("UPDATE titles SET staged = true")
	id, err = h.Apply(h.ctx, metadata.LibraryTV, plainNames, r.Revision)
	h.must(err)
	h.must(h.run(h.ctx, id))
	if got := tree(t, h.tv); got != was {
		t.Errorf("renamed:\n%s", got)
	}
	var problem string
	h.must(h.db.Bun.NewRaw("SELECT problem FROM rename_titles WHERE rename_id = ?", id).Scan(h.ctx, &problem))
	if !strings.Contains(problem, "is still staged") {
		t.Errorf("reason %q", problem)
	}
	id, err = h.Preview(h.ctx, metadata.LibraryTV, plainNames)
	h.must(err)
	h.must(h.run(h.ctx, id))
	if r, err = h.Report(h.ctx, metadata.LibraryTV, id, 0); err != nil || len(r.Rows) != 0 {
		t.Errorf("%+v %v", r, err)
	}
}

// Nor does undoing an earlier rename touch a title that was staged since.
func TestUndoLeavesStagedAlone(t *testing.T) {
	h := newHouse(t)
	h.have(h.show, "a.mkv", "webdl-1080p", "S01E01")
	id, err := h.Preview(h.ctx, metadata.LibraryTV, plainNames)
	h.must(err)
	h.must(h.run(h.ctx, id))
	r, err := h.Report(h.ctx, metadata.LibraryTV, id, 0)
	h.must(err)
	_, err = h.Apply(h.ctx, metadata.LibraryTV, plainNames, r.Revision)
	h.must(err)
	h.must(h.run(h.ctx, id))
	now := tree(t, h.tv)
	h.exec("UPDATE titles SET staged = true")
	h.must(h.Undo(h.ctx, metadata.LibraryTV, id))
	h.must(h.run(h.ctx, id))
	if got := tree(t, h.tv); got != now {
		t.Errorf("undone:\n%s", got)
	}
}
