package decision

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

// world is a database with the test anime and the test profile in it.
type world struct {
	*testing.T
	ctx   context.Context
	db    *db.DB
	store *Store
	lib   *library.Store
	meta  *metadata.Store
	title library.Title
	eps   []library.Episode
	info  *metadata.Title                // what the cache holds; nil for nothing
	more  map[metadata.ID]metadata.Title // and from other providers
	block []Blocked
	now   time.Time
}

func (w *world) Stored(_ context.Context, _ metadata.Kind, id metadata.ID) (metadata.Title, bool, error) {
	if m, ok := w.more[id]; ok {
		return m, true, nil
	}
	if w.info == nil || id != w.title.Source() {
		return metadata.Title{}, false, nil
	}
	return *w.info, true, nil
}

func (w *world) must(err error) {
	w.Helper()
	if err != nil {
		w.Fatal(err)
	}
}

func newWorld(t *testing.T) *world {
	d := dbtest.Migrated(t)
	w := &world{T: t, ctx: context.Background(), db: d, store: NewStore(d), lib: library.NewStore(d), meta: metadata.NewStore(d), now: testNow}
	src := frieren()
	item, err := w.meta.Resolve(w.ctx, metadata.Series, src.IDs, "tvdb")
	w.must(err)
	w.exec("INSERT INTO root_folders (id, library, path) VALUES (?, 'anime', '/data/anime')", db.NewID())
	w.title, err = w.lib.AddTitle(w.ctx, library.NewTitle{Library: metadata.LibraryAnime, Item: item, Source: src.Source(), Name: src.Name, Year: 2023, Path: "/data/anime/Frieren"})
	w.must(err)
	seasons := []metadata.Season{{Number: 1}, {Number: 2}}
	for _, e := range src.Episodes {
		s := &seasons[e.Season-1]
		s.Episodes = append(s.Episodes, metadata.Episode{SourceID: e.SourceID, Season: e.Season, Number: e.Number, Absolute: e.Absolute, Name: e.Name, Aired: e.Aired, Runtime: e.Runtime})
	}
	_, err = w.lib.SyncEpisodes(w.ctx, w.title, seasons, library.TrackAll, testNow)
	w.must(err)
	w.eps, err = w.lib.Episodes(w.ctx, w.title.ID)
	w.must(err)
	w.info = &src.Info
	return w
}

func (w *world) exec(q string, args ...any) {
	w.Helper()
	_, err := w.db.Bun.ExecContext(w.ctx, q, args...)
	w.must(err)
}

// profile stores the test profile with these formats as the anime default.
func (w *world) profile(formats ...scored) profile.Profile {
	w.Helper()
	p := testRules().Profile
	p.ID, p.Revision = uuid.Nil, 0
	for i, s := range formats {
		f := s.format(byte(100+i), customformat.User)
		_, err := w.db.Bun.NewInsert().Model(&f).Exec(w.ctx)
		w.must(err)
		p.Scores = append(p.Scores, profile.Score{FormatID: f.ID, User: ptr(s.score)})
	}
	ps := profile.NewStore(w.db, func(context.Context) (customformat.Origin, string, error) { return customformat.TRaSH, "", nil })
	p, err := ps.Create(w.ctx, p)
	w.must(err)
	w.must(ps.SetLibraryDefault(w.ctx, metadata.LibraryAnime, &p.ID))
	return p
}

// decision is one the engine made, for the stored title.
func (w *world) decision(r Rules, name string, at time.Time) Decision {
	w.Helper()
	in := offer(name)
	in.Now = at
	in.Title.Title, in.Title.Episodes = w.title, w.eps
	return decide(w.T, r, in)
}

func TestDecisionTraceRoundTrip(t *testing.T) {
	w := newWorld(t)
	r := overlapRules(t, 100, 70, false)
	r.Sizes = sizeRules().Sizes
	r.Profile.Delay = profile.Delay{Prefer: profile.Usenet, TorrentMinutes: 90}
	in := offer(av1Name)
	in.Title.Title, in.Title.Episodes = w.title, w.eps
	in.Want = []uuid.UUID{w.eps[0].ID, w.eps[1].ID}
	in.Release.IDs = []metadata.ID{pid(metadata.TVDB, "424536")}
	in.Release.Flags = []customformat.Flag{customformat.FlagFreeleech}
	in.Now = testNow.In(time.FixedZone("x", 7200))
	file := fileOf("hdtv-1080p", av1Name)
	file.Episodes, file.Probe = []uuid.UUID{w.eps[0].ID}, &Probe{Width: 1920, Height: 1080, Codec: "av1"}
	file.Processed = &Processed{By: "FileFlows", Release: goodName, Quality: "hdtv-1080p"}
	in.Files = []File{file}
	d := decide(t, r, in)
	if d.Verdict != Waiting || d.WaitUntil == nil || len(d.Files) != 1 || d.Files[0].CodecCredit == 0 || len(d.Overlaps) != 1 || len(d.Formats) != 2 {
		t.Fatalf("fixture leaves parts of the trace empty: %+v", d)
	}
	saved, err := w.store.Save(w.ctx, d)
	w.must(err)
	got, err := w.store.Get(w.ctx, saved[0].ID)
	w.must(err)
	if !reflect.DeepEqual(got.Decision, d) {
		t.Errorf("read back\n%+v\nwant\n%+v", got.Decision, d)
	}
	if got.ID.Version() != 7 {
		t.Errorf("ID %s isn't a UUIDv7", got.ID)
	}

	// Text no database would take as it is still gets its trace.
	for _, name := range []string{"bad\x00name S01E01", "bad\xffname S01E01", strings.Repeat("x", 1<<20)} {
		if _, err := w.store.Save(w.ctx, w.decision(testRules(), name, testNow)); err != nil {
			t.Errorf("%.20q: %v", name, err)
		}
	}
	if _, err := w.store.Get(w.ctx, db.NewID()); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing decision: %v", err)
	}
}

func TestDecisionStoreRefuses(t *testing.T) {
	w := newWorld(t)
	good := w.decision(testRules(), goodName, testNow)
	lib := offer(goodName)
	lib.Title = nil
	bad := good
	bad.Checks = nil
	for name, d := range map[string]Decision{"one that explains nothing": bad, "a test against a library": decide(t, testRules(), lib)} {
		if _, err := w.store.Save(w.ctx, good, d); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
	if rs, err := w.store.List(w.ctx, w.title.ID, uuid.Nil, 10); err != nil || len(rs) != 0 {
		t.Errorf("%d stored beside a refused one (%v), want all or none", len(rs), err)
	}
	// The table holds the same rules.
	for name, q := range map[string]string{
		"an override without a reason": "INSERT INTO decisions (id, title_name, release_name, verdict, reason, score, decided_at, trace) VALUES (?, 'x', 'x', 'override', 'r', 0, now(), '{\"verdict\":\"override\"}')",
		"a reason without an override": "INSERT INTO decisions (id, title_name, release_name, verdict, reason, score, override_reason, decided_at, trace) VALUES (?, 'x', 'x', 'rejected', 'r', 0, 'why', now(), '{\"verdict\":\"rejected\"}')",
		"a trace of another verdict":   "INSERT INTO decisions (id, title_name, release_name, verdict, reason, score, decided_at, trace) VALUES (?, 'x', 'x', 'rejected', 'r', 0, now(), '{\"verdict\":\"grabbed\"}')",
		"a verdict without a reason":   "INSERT INTO decisions (id, title_name, release_name, verdict, reason, score, decided_at, trace) VALUES (?, 'x', 'x', 'rejected', '', 0, now(), '{\"verdict\":\"rejected\"}')",
	} {
		if _, err := w.db.Bun.ExecContext(w.ctx, q, db.NewID()); err == nil {
			t.Errorf("the table accepts %s", name)
		}
	}
}

func TestDecisionListPages(t *testing.T) {
	w := newWorld(t)
	var ids []uuid.UUID
	for range 5 {
		r, err := w.store.Save(w.ctx, w.decision(testRules(), goodName, testNow))
		w.must(err)
		ids = append([]uuid.UUID{r[0].ID}, ids...)
	}
	var got []uuid.UUID
	before := uuid.Nil
	for {
		page, err := w.store.List(w.ctx, w.title.ID, before, 2)
		w.must(err)
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			got = append(got, r.ID)
		}
		before = got[len(got)-1]
	}
	if !reflect.DeepEqual(got, ids) {
		t.Errorf("listed %v, want the newest first: %v", got, ids)
	}
	if other, err := w.store.List(w.ctx, db.NewID(), uuid.Nil, 10); err != nil || len(other) != 0 {
		t.Errorf("another title has %d (%v)", len(other), err)
	}
}

// history stores one decision of each verdict at a time, by verdict.
func (w *world) history(at time.Time) map[Verdict]uuid.UUID {
	w.Helper()
	delayed := testRules()
	delayed.Profile.Delay = profile.Delay{TorrentMinutes: 1 << 18}
	rejected := w.decision(testRules(noAV1), av1Name, at)
	override, err := Overrule(rejected, "fine by me", at)
	w.must(err)
	in := offer(goodName)
	in.Now, in.Title.Title, in.Title.Episodes = at, w.title, w.eps
	in.Files = []File{fileOf("bluray-1080p", "")}
	in.Files[0].Episodes = []uuid.UUID{w.eps[0].ID}
	out := map[Verdict]uuid.UUID{}
	for _, d := range []Decision{w.decision(testRules(), goodName, at), decide(w.T, testRules(), in), w.decision(delayed, goodName, at), rejected, override} {
		r, err := w.store.Save(w.ctx, d)
		w.must(err)
		out[d.Verdict] = r[0].ID
	}
	if len(out) != len(Verdicts) {
		w.Fatalf("fixture has only %v", out)
	}
	return out
}

func (w *world) kept(id uuid.UUID) bool {
	w.Helper()
	_, err := w.store.Get(w.ctx, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		w.Fatal(err)
	}
	return err == nil
}

func TestDecisionRetentionPreservesGrabsAndOverrides(t *testing.T) {
	w := newWorld(t)
	old := w.history(testNow.AddDate(-5, 0, 0))
	_, err := w.store.Sweep(w.ctx, testNow)
	w.must(err)
	for _, v := range []Verdict{Grabbed, Override} {
		if !w.kept(old[v]) {
			t.Errorf("the old %s decision is gone", v)
		}
	}
	// Also once the title is.
	w.must(w.lib.DeleteTitle(w.ctx, w.title.ID))
	r, err := w.store.Get(w.ctx, old[Override])
	if err != nil || r.Title != w.title.Name || r.Overridden == nil || r.Overridden.Reason != "fine by me" {
		t.Errorf("after the title was deleted: %+v, %v", r.Overridden, err)
	}
}

func TestDecisionRetentionRemovesExpiredOrdinaryTraces(t *testing.T) {
	w := newWorld(t)
	expired := w.history(testNow.Add(-Retention - time.Second))
	recent := w.history(testNow.Add(-Retention))
	n, err := w.store.Sweep(w.ctx, testNow)
	w.must(err)
	if n != 3 {
		t.Errorf("removed %d, want 3", n)
	}
	for _, v := range []Verdict{NotNeeded, Waiting, Rejected} {
		if w.kept(expired[v]) || !w.kept(recent[v]) {
			t.Errorf("%s: expired one kept %v, recent one kept %v", v, w.kept(expired[v]), w.kept(recent[v]))
		}
	}
	if n, err := w.store.Sweep(w.ctx, testNow); n != 0 || err != nil {
		t.Errorf("a second run removed %d (%v)", n, err)
	}
}

// Several cleanups at once share the work, and decisions are saved meanwhile.
func TestDecisionSweepsRunTogether(t *testing.T) {
	w := newWorld(t)
	old := w.decision(testRules(noAV1), av1Name, testNow.Add(-2*Retention))
	const rows = 2*sweepBatch + 7
	many := make([]Decision, rows)
	for i := range many {
		many[i] = old
	}
	_, err := w.store.Save(w.ctx, many...)
	w.must(err)
	var wg sync.WaitGroup
	counts, errs := make([]int, 4), make([]error, 5)
	for i := range counts {
		wg.Go(func() { counts[i], errs[i] = w.store.Sweep(w.ctx, testNow) })
	}
	fresh := old
	fresh.At = testNow
	wg.Go(func() { _, errs[4] = w.store.Save(w.ctx, fresh) })
	wg.Wait()
	w.must(errors.Join(errs...))
	if total := counts[0] + counts[1] + counts[2] + counts[3]; total != rows {
		t.Errorf("removed %v, want %d between them", counts, rows)
	}
	if rs, err := w.store.List(w.ctx, w.title.ID, uuid.Nil, 10); err != nil || len(rs) != 1 {
		t.Errorf("%d left (%v), want the new one", len(rs), err)
	}
}

// A row someone else holds is left for the next run, not waited for.
func TestDecisionSweepSkipsLockedRows(t *testing.T) {
	w := newWorld(t)
	old := w.history(testNow.Add(-2 * Retention))
	tx, err := w.db.Bun.BeginTx(w.ctx, nil)
	w.must(err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(w.ctx, "SELECT 1 FROM decisions WHERE id = ? FOR UPDATE", old[Waiting])
	w.must(err)
	ctx, cancel := context.WithTimeout(w.ctx, 5*time.Second)
	defer cancel()
	if n, err := w.store.Sweep(ctx, testNow); n != 2 || err != nil {
		t.Errorf("removed %d (%v), want the 2 that aren't held", n, err)
	}
	w.must(tx.Rollback())
	if n, err := w.store.Sweep(w.ctx, testNow); n != 1 || err != nil {
		t.Errorf("the next run removed %d (%v), want 1", n, err)
	}
}

func TestDecisionSweepJob(t *testing.T) {
	w := newWorld(t)
	old := w.history(testNow.Add(-2 * Retention))
	w.must(w.store.ScheduleJobs(w.ctx))
	w.must(w.store.ScheduleJobs(w.ctx)) // a restart adds no second one
	pending := func() (n int) {
		w.must(w.db.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind = ? AND state = 'pending'", JobSweep).Scan(w.ctx, &n))
		return n
	}
	if n := pending(); n != 1 {
		t.Fatalf("%d jobs queued, want 1", n)
	}
	ctx, cancel := context.WithCancel(w.ctx)
	runner := jobs.NewRunner(w.db, slog.New(slog.DiscardHandler), jobs.Config{Poll: 10 * time.Millisecond})
	w.store.RegisterJobs(runner)
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()
	for deadline := time.Now().Add(10 * time.Second); w.kept(old[Rejected]) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	w.must(<-done)
	if w.kept(old[Rejected]) || !w.kept(old[Grabbed]) {
		t.Error("the job didn't clean up")
	}
	if n := pending(); n != 1 {
		t.Errorf("%d next runs queued, want 1", n)
	}
}
