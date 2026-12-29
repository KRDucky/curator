package importer

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/search"
)

// From a finished download at the client to a file in the library, by the
// jobs alone.
func TestJobs(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	s.put(show+"Season 1/a.txt", "a")
	s.put(show+"Season 01/b.txt", "b")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.exec("UPDATE downloads SET state = 'downloading', path = '' WHERE id = ?", d.ID)
	runner := jobs.NewRunner(s.db, slog.New(slog.DiscardHandler), jobs.Config{Poll: 20 * time.Millisecond})
	s.RegisterJobs(runner)
	s.must(s.ScheduleJobs(s.ctx))
	ctx, stop := context.WithCancel(s.ctx)
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()
	for end := time.Now().Add(20 * time.Second); (s.get(d.ID).State != search.Imported || len(s.merges()) == 0 || s.merges()[0].State != Merged) && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	s.must(<-done)
	s.is(d.ID, search.Imported, "")
	s.records(s.show, r+".mkv move S01E02")
	s.removed(r + " with files")
	s.tree(s.tv, season1+r+".mkv", season1+"a.txt", season1+"b.txt")
	var next int
	s.must(s.db.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind = ? AND state = 'pending' AND run_at > now()", JobFollow).Scan(s.ctx, &next))
	if next != 1 {
		t.Errorf("%d follow jobs are queued", next)
	}
}

// An import that keeps failing ends with the user, unless its files are in
// the library: then only the client is left behind.
func TestGiveUp(t *testing.T) {
	w := newWorld(t)
	a, b := w.add("a", profile.Usenet), w.add("b", profile.Usenet)
	w.exec("UPDATE downloads SET state = 'importing'")
	w.exec("UPDATE downloads SET in_library = true, note = 'the client is down' WHERE id = ?", b)
	w.must(w.giveUp(w.ctx, a, errors.New("no space left on device")))
	w.must(w.giveUp(w.ctx, b, &downloadclient.Error{Client: "sab", Reason: "no answer"}))
	w.is(a, search.Blocked, "no space left on device")
	w.is(b, search.Imported, "")
	if w.get(b).Note != "the client is down" {
		t.Error("the note is gone")
	}
}
