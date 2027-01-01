package search

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

func (w *world) stage() { w.exec("UPDATE titles SET staged = true") }

func (w *world) staged(what string, err error) {
	w.Helper()
	if !library.IsStaged(err) {
		w.Errorf("%s: %v; want it refused as staged", what, err)
	}
}

// Nothing is looked for or taken by itself for a staged title.
func TestStagedIsPassedOver(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.must(w.store.SetAutomatic(w.ctx, true))
	w.stage()
	w.must(w.rss(w.ctx))
	if len(w.downloads()) != 0 || len(w.verdicts()) != 0 {
		t.Error(w.downloads(), w.verdicts())
	}
	if got, err := w.store.overdue(w.ctx, 5); err != nil || len(got) != 0 {
		t.Error(got, err)
	}
}

// The user may look, but not take.
func TestStagedTake(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.stage()
	_, err := w.Start(w.ctx, Ask{Title: w.show.ID})
	w.staged("search and take", err)
	q := w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}, Choose: true})
	offers, err := w.store.Offers(w.ctx, q.ID)
	if err != nil || len(offers) != 1 {
		t.Fatal(offers, err)
	}
	fetched := len(w.site.fetched)
	_, err = w.Take(w.ctx, offers[0].ID, "")
	w.staged("take", err)
	if len(w.site.fetched) != fetched || len(w.downloads()) != 0 {
		t.Error("it was fetched", w.downloads())
	}
}

// A search that was queued before, and a release that waits, take nothing.
func TestStagedMeanwhile(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	id, err := w.Start(w.ctx, Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	w.must(err)
	w.stage()
	w.must(w.run(w.ctx, id))
	if len(w.downloads()) != 0 || len(w.site.fetched) != 0 {
		t.Error("queued search took", w.downloads())
	}
	w.has("decisions", w.verdicts(), "is still staged")

	w = newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.exec("UPDATE download_clients SET failures = 1, fail_kind = 'unavailable', fail_reason = 'no answer', retry_at = ?", w.now.Add(5*time.Minute))
	w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	if w.waits() != 1 {
		t.Fatal(w.waits(), w.verdicts())
	}
	w.stage()
	w.now = w.now.Add(time.Hour)
	w.exec("UPDATE download_clients SET retry_at = now() - interval '1 minute'")
	w.must(w.waiting(w.ctx))
	if len(w.downloads()) != 0 || w.waits() != 0 {
		t.Error("waiting release", w.downloads(), w.waits())
	}
}

// One queued by Curator itself doesn't even ask the indexers.
func TestStagedAsksNobody(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.must(w.store.SetAutomatic(w.ctx, true))
	id, err := w.store.start(w.ctx, Search{TitleID: w.show.ID, Trigger: Missing})
	w.must(err)
	w.stage()
	w.must(w.run(w.ctx, id))
	if len(w.site.asked) != 0 {
		t.Error("asked", w.site.asked)
	}
	q, err := w.store.Get(w.ctx, id)
	if err != nil || !strings.Contains(q.Summary, "is still staged") {
		t.Errorf("%q %v", q.Summary, err)
	}
}

func TestStagedMovieIsNotOverdue(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE titles SET tracked = false")
	w.title(metadata.LibraryMovies, "Lacking", metadata.ID{Provider: metadata.IMDb, Value: "tt2"})
	if got, err := w.store.overdue(w.ctx, 5); err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	w.stage()
	if got, err := w.store.overdue(w.ctx, 5); err != nil || len(got) != 0 {
		t.Error(got, err)
	}
}
