package anidb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
)

// The limits (Ian, 2026-12-31 and 2027-01-01). AniDB doesn't say what it
// allows. 37 requests four seconds apart got an address banned, so what
// nobody is waiting for goes out slowly.
const (
	openedGap     = 30 * time.Second // after any request
	restGap       = 5 * time.Minute  // before one for a title nobody opened
	openedPerHour = 10

	day       = 24 * time.Hour
	MaxPerDay = 200 // users can only go lower; the table checks it too

	banWait     = day
	maxBanWait  = 7 * day
	failWait    = 30 * time.Minute
	maxFailWait = day

	// lease is how long a request counts as running if Curator dies.
	lease = 2 * time.Minute
	idle  = time.Minute
)

// Priority orders the queue.
type Priority int

const (
	Opened Priority = iota // a title the user opened
	Airing
	Rest
)

// titleListID is the title list's place in the queue and the request log.
const titleListID = 0

// double is first, doubled for every further time in a row, up to most.
func double(first, most time.Duration, times int) time.Duration {
	d := first
	for ; times > 1 && d < most; times-- {
		d *= 2
	}
	return min(d, most)
}

type state struct {
	Enabled     bool       `bun:"enabled"`
	DailyCap    int        `bun:"daily_cap"`
	BusyUntil   *time.Time `bun:"busy_until"`
	NextAt      *time.Time `bun:"next_at"`
	Bans        int        `bun:"bans"`
	Failures    int        `bun:"failures"`
	PausedUntil *time.Time `bun:"paused_until"`
	PauseReason string     `bun:"pause_reason"`

	Client        string `bun:"client"`
	ClientVersion int    `bun:"client_version"`
}

const stateColumns = "enabled, daily_cap, busy_until, next_at, bans, failures, paused_until, pause_reason, client, client_version"

// request is one request that may be sent now.
type request struct {
	id      uuid.UUID
	aid     int
	client  string
	version int
}

// enqueue adds an anime to the queue, or moves it forward in it.
func (s *Service) enqueue(ctx context.Context, aid int, p Priority) error {
	_, err := s.db.NewRaw(`INSERT INTO anidb_queue AS q (aid, priority, queued_at) VALUES (?, ?, ?)
		ON CONFLICT (aid) DO UPDATE SET priority = LEAST(q.priority, EXCLUDED.priority)`, aid, int(p), s.now()).Exec(ctx)
	if err != nil {
		return fmt.Errorf("queue AniDB request: %w", err)
	}
	return nil
}

// reserve takes the next request if the limits allow one now. Its time is
// saved before it returns. Without one, wait says when to look again.
func (s *Service) reserve(ctx context.Context) (r *request, wait time.Duration, err error) {
	err = s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		r, wait = nil, idle
		var st state
		// The lock makes every process take its turn here.
		if err := tx.NewRaw("SELECT "+stateColumns+" FROM anidb_state FOR UPDATE").Scan(ctx, &st); err != nil {
			return err
		}
		now := s.now()
		client, version := s.clientOf(st)
		if !st.Enabled || client == "" {
			return nil
		}
		for _, until := range []*time.Time{st.BusyUntil, st.PausedUntil, st.NextAt} {
			if until != nil && until.After(now) {
				wait = until.Sub(now)
				return nil
			}
		}
		free, err := capFreeAt(ctx, tx, now, st.DailyCap)
		if err != nil {
			return err
		}
		if free.After(now) {
			wait = free.Sub(now)
			return nil
		}
		// NextAt is when an opened title may go; the rest wait longer.
		slow := st.NextAt == nil || !st.NextAt.Add(s.restGap-s.openedGap).After(now)
		var aid int
		var opened bool
		err = tx.NewRaw(`SELECT aid, priority = ?0 FROM anidb_queue q
			WHERE NOT EXISTS (SELECT 1 FROM anidb_requests r WHERE r.aid = q.aid AND r.sent_at > ?1)
			AND CASE WHEN priority = ?0 THEN (SELECT count(*) FROM anidb_requests WHERE opened AND sent_at > ?2) < ?3 ELSE ?4 END
			ORDER BY priority, queued_at, aid LIMIT 1`,
			int(Opened), now.Add(-day), now.Add(-time.Hour), openedPerHour, slow).Scan(ctx, &aid, &opened)
		if db.IsNoRows(err) {
			if !slow {
				wait = min(idle, st.NextAt.Add(s.restGap-s.openedGap).Sub(now))
			}
			return nil
		}
		if err != nil {
			return err
		}
		id := db.NewID()
		if _, err := tx.NewRaw("INSERT INTO anidb_requests (id, aid, sent_at, opened) VALUES (?, ?, ?, ?)", id, aid, now, opened).Exec(ctx); err != nil {
			return err
		}
		// After a ban or a failure this is the one try. The pause goes back on
		// first and only an answer lifts it, so a crash now can't win another.
		paused := st.PausedUntil
		switch {
		case st.Bans > 0:
			t := now.Add(double(banWait, maxBanWait, st.Bans))
			paused = &t
		case st.Failures > 0:
			t := now.Add(double(failWait, maxFailWait, st.Failures))
			paused = &t
		}
		if _, err := tx.NewRaw("UPDATE anidb_state SET busy = ?, busy_until = ?, next_at = ?, paused_until = ?",
			id, now.Add(lease), now.Add(s.openedGap), paused).Exec(ctx); err != nil {
			return err
		}
		r, wait = &request{id, aid, client, version}, 0
		return nil
	})
	if err != nil {
		return nil, idle, fmt.Errorf("AniDB queue: %w", err)
	}
	return r, wait, nil
}

// capFreeAt is when the rolling 24 hours have room for a request.
func capFreeAt(ctx context.Context, idb bun.IDB, now time.Time, limit int) (time.Time, error) {
	var at time.Time
	err := idb.NewRaw("SELECT sent_at FROM anidb_requests WHERE sent_at > ? ORDER BY sent_at DESC OFFSET ? LIMIT 1",
		now.Add(-day), limit-1).Scan(ctx, &at)
	if db.IsNoRows(err) {
		return now, nil
	}
	return at.Add(day), err
}

// finish records how a request ended and lifts or sets the pause.
func (s *Service) finish(ctx context.Context, r *request, result error) error {
	err := s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		var st state
		if err := tx.NewRaw("SELECT "+stateColumns+" FROM anidb_state FOR UPDATE").Scan(ctx, &st); err != nil {
			return err
		}
		now := s.now()
		outcome, reason := "ok", ""
		bans, failures := 0, 0
		var until *time.Time
		pause := ""
		switch {
		case result == nil:
		case errors.Is(result, errMissing):
			outcome, reason = "missing", result.Error()
		case errors.Is(result, context.Canceled):
			// Curator is stopping. That says nothing about AniDB, so an
			// earlier pause stays as it is.
			outcome, reason = "failed", "Curator stopped before AniDB answered"
			bans, failures, until, pause = st.Bans, st.Failures, st.PausedUntil, st.PauseReason
		case errors.Is(result, errBanned):
			outcome, reason = "banned", result.Error()
			bans = st.Bans + 1
			t := now.Add(double(banWait, maxBanWait, bans))
			until, pause = &t, reason
		default:
			outcome, reason = "failed", result.Error()
			bans, failures = st.Bans, st.Failures+1
			t := now.Add(double(failWait, maxFailWait, failures))
			// A failure in between doesn't shorten a ban.
			if bans > 0 {
				if b := now.Add(double(banWait, maxBanWait, bans)); b.After(t) {
					t = b
				}
			}
			until, pause = &t, reason
		}
		if _, err := tx.NewRaw("UPDATE anidb_requests SET outcome = ?, reason = ? WHERE id = ?", outcome, reason, r.id).Exec(ctx); err != nil {
			return err
		}
		if outcome == "ok" || outcome == "missing" {
			if _, err := tx.NewRaw("DELETE FROM anidb_queue WHERE aid = ?", r.aid).Exec(ctx); err != nil {
				return err
			}
		}
		_, err := tx.NewRaw(`UPDATE anidb_state SET busy = NULL, busy_until = NULL, next_at = ?, bans = ?, failures = ?,
			paused_until = ?, pause_reason = ? WHERE busy = ?`, now.Add(s.openedGap), bans, failures, until, pause, r.id).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("record AniDB answer: %w", err)
	}
	return nil
}

// Step sends at most one request and returns how long to wait before the
// next step. What AniDB answered, a ban included, isn't an error of Step.
func (s *Service) Step(ctx context.Context) (time.Duration, error) {
	r, wait, err := s.reserve(ctx)
	if err != nil || r == nil {
		return wait, err
	}
	result := s.ask(ctx, r)
	// Shutting down mustn't lose the answer.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.finish(wctx, r, result); err != nil {
		return s.openedGap, err
	}
	switch {
	case result == nil:
		s.log.Info("AniDB answered", "aid", r.aid)
	case errors.Is(result, errMissing):
		s.log.Info("AniDB has no such anime", "aid", r.aid)
	default:
		s.log.Warn("AniDB request failed", "aid", r.aid, "reason", result)
	}
	if result == nil && r.aid != titleListID && s.answered != nil {
		if err := s.answered(wctx, anidbID(r.aid)); err != nil {
			return s.openedGap, err
		}
	}
	return s.openedGap, nil
}

// Status is what Settings shows.
type Status struct {
	// Ready is false when this build can't ask AniDB at all; Problem says why.
	Ready    bool
	Problem  string
	Enabled  bool
	DailyCap int
	MaxCap   int
	// Client and ClientVersion are the user's own AniDB client; empty means
	// Curator's.
	Client        string
	ClientVersion int
	// Used counts the requests of the last 24 hours, the title list included.
	Used    int
	Waiting int // anime in the queue
	// PausedUntil is set during a pause after a ban or a failure.
	PausedUntil *time.Time
	PauseReason string
	// FullUntil is set while the daily cap is used up.
	FullUntil *time.Time
	// Titles is when the title list was downloaded, and how many anime it has.
	Titles  *time.Time
	Entries int
}

// Status reads the queue's state.
func (s *Service) Status(ctx context.Context) (Status, error) {
	var st state
	out := Status{MaxCap: MaxPerDay}
	err := s.db.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(ctx context.Context, tx bun.Tx) error {
		if err := tx.NewRaw("SELECT "+stateColumns+" FROM anidb_state").Scan(ctx, &st); err != nil {
			return err
		}
		now := s.now()
		if err := tx.NewRaw(`SELECT (SELECT count(*) FROM anidb_requests WHERE sent_at > ?),
			(SELECT count(*) FROM anidb_queue WHERE aid <> ?)`, now.Add(-day), titleListID).Scan(ctx, &out.Used, &out.Waiting); err != nil {
			return err
		}
		if st.PausedUntil != nil && st.PausedUntil.After(now) {
			out.PausedUntil, out.PauseReason = st.PausedUntil, st.PauseReason
		}
		free, err := capFreeAt(ctx, tx, now, st.DailyCap)
		if err != nil {
			return err
		}
		if free.After(now) {
			out.FullUntil = &free
		}
		var at time.Time
		err = tx.NewRaw("SELECT fetched_at, entries FROM anidb_titles").Scan(ctx, &at, &out.Entries)
		if db.IsNoRows(err) {
			return nil
		}
		out.Titles = &at
		return err
	})
	if err != nil {
		return Status{}, fmt.Errorf("AniDB status: %w", err)
	}
	out.Enabled, out.DailyCap, out.Client, out.ClientVersion = st.Enabled, st.DailyCap, st.Client, st.ClientVersion
	out.Problem = s.notReady(st)
	out.Ready = out.Problem == ""
	return out, nil
}

// ErrCap means the daily cap isn't one a user can choose.
var ErrCap = fmt.Errorf("choose between 1 and %d requests a day", MaxPerDay)

// ErrClient means a user's own client can't be one of AniDB's.
var ErrClient = errors.New("an AniDB client has a name of 2 to 32 lower-case letters or digits, and a version from 1 up")

var clientRe = regexp.MustCompile(`^[a-z0-9]{2,32}$`)

// Settings are what a user can change; nil leaves one as it is. None of them
// touches a pause or what was already sent.
type Settings struct {
	Enabled  *bool
	DailyCap *int
	// Client is the user's own registration at AniDB, and goes with its
	// version. An empty name goes back to Curator's.
	Client        *string
	ClientVersion *int
}

// SetSettings saves all of them or none.
func (s *Service) SetSettings(ctx context.Context, in Settings) error {
	if in.DailyCap != nil && (*in.DailyCap < 1 || *in.DailyCap > MaxPerDay) {
		return ErrCap
	}
	if in.Client == nil && in.ClientVersion != nil {
		return ErrClient
	}
	if in.Client != nil {
		version := 0
		if in.ClientVersion != nil {
			version = *in.ClientVersion
		}
		if *in.Client == "" {
			version = 0
		} else if !clientRe.MatchString(*in.Client) || version < 1 || version > 1<<31-1 {
			return ErrClient
		}
		in.ClientVersion = &version
	}
	if _, err := s.db.NewRaw(`UPDATE anidb_state SET enabled = COALESCE(?, enabled), daily_cap = COALESCE(?, daily_cap),
		client = COALESCE(?, client), client_version = COALESCE(?, client_version)`,
		in.Enabled, in.DailyCap, in.Client, in.ClientVersion).Exec(ctx); err != nil {
		return fmt.Errorf("save AniDB settings: %w", err)
	}
	return nil
}
