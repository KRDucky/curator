// Package search looks for releases at the indexers, lets the decision engine
// judge them, and hands the best to a download client. Whatever it doesn't
// take is explained.
package search

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/secrets"
)

// Trigger is what started a search.
type Trigger string

const (
	ByUser  Trigger = "user"    // takes the best release
	Choose  Trigger = "choose"  // offers what it finds, for the user to pick
	Missing Trigger = "missing" // the regular search for what isn't there
)

// State is how far a search is.
type State string

const (
	Queued  State = "queued"
	Running State = "running"
	Done    State = "done"
	Failed  State = "failed"
)

// Search is a search for a title's releases.
type Search struct {
	bun.BaseModel `bun:"table:searches"`

	ID      uuid.UUID   `bun:"id,pk,type:uuid"`
	TitleID uuid.UUID   `bun:"title_id,type:uuid"`
	Trigger Trigger     `bun:"trigger"`
	Season  *int        `bun:"season"`                   // nil: any
	Want    []uuid.UUID `bun:"want,type:jsonb,nullzero"` // these episodes; none: what is missing
	State   State       `bun:"state"`
	Summary string      `bun:"summary"` // set once it's finished
	Report  Report      `bun:"report,type:jsonb"`

	CreatedAt  time.Time  `bun:"created_at,nullzero,default:current_timestamp"`
	FinishedAt *time.Time `bun:"finished_at"`
}

// Report says what a search came across.
type Report struct {
	Indexers []Asked  `json:"indexers,omitempty"`
	Found    int      `json:"found"`             // releases, each counted once per indexer
	Others   int      `json:"others"`            // of them, those that are another title or episode
	Samples  []string `json:"samples,omitempty"` // of the others, with the reason
	Taken    []string `json:"taken,omitempty"`
	Problems []string `json:"problems,omitempty"` // why a release that passed wasn't taken
}

// Asked is what one indexer contributed.
type Asked struct {
	Name     string `json:"name"`
	Requests int    `json:"requests"`
	Found    int    `json:"found"`
	Problem  string `json:"problem,omitempty"`
}

// DownloadState is how far a download is.
type DownloadState string

const (
	Sending     DownloadState = "sending"
	Downloading DownloadState = "downloading"
	// Unclear means the client's answer was lost: it may have the release.
	Unclear DownloadState = "unclear"
	// Seeding means it's finished, and its files wait until the goal is met.
	Seeding   DownloadState = "seeding"
	Importing DownloadState = "importing"
	// Blocked means the user has to decide; Reason says what.
	Blocked        DownloadState = "blocked"
	DownloadFailed DownloadState = "failed"
	Imported       DownloadState = "imported"
	Removed        DownloadState = "removed"
)

var active = []DownloadState{Sending, Downloading, Unclear, Seeding, Importing, Blocked}

// Download is a release that was taken.
type Download struct {
	bun.BaseModel `bun:"table:downloads"`

	ID          uuid.UUID        `bun:"id,pk,type:uuid"`
	TitleID     *uuid.UUID       `bun:"title_id,type:uuid"` // nil once the title is deleted
	Title       string           `bun:"title_name"`
	Library     metadata.Library `bun:"library"`
	Episodes    []uuid.UUID      `bun:"episodes,type:jsonb,nullzero"`
	DecisionID  *uuid.UUID       `bun:"decision_id,type:uuid"`
	ReleaseName string           `bun:"release_name"`
	Size        int64            `bun:"size"`
	Hash        string           `bun:"hash"`
	Protocol    profile.Protocol `bun:"protocol"`
	IndexerID   *uuid.UUID       `bun:"indexer_id,type:uuid"`
	Indexer     string           `bun:"indexer"`
	ClientID    *uuid.UUID       `bun:"client_id,type:uuid"`
	Client      string           `bun:"client"`
	ItemID      string           `bun:"item_id"` // the client's
	State       DownloadState    `bun:"state"`
	Reason      string           `bun:"reason"`
	NeverAgain  bool             `bun:"never_again"`

	// What the client said last.
	ClientState downloadclient.State `bun:"client_state"`
	Left        int64                `bun:"remaining"` // bytes
	Note        string               `bun:"note"`      // the client's, such as why it's paused
	Path        string               `bun:"path"`      // where Curator sees its files
	GoneSince   *time.Time           `bun:"gone_since"`
	ImportNow   bool                 `bun:"import_now"` // the user won't wait for seeding
	InLibrary   bool                 `bun:"in_library"` // its files are in the library; only the client is left to do
	NoLink      bool                 `bun:"no_link"`    // can't be hardlinked, so it moves after seeding

	CreatedAt time.Time `bun:"created_at,nullzero,default:current_timestamp"`
	UpdatedAt time.Time `bun:"updated_at,nullzero,default:current_timestamp"`
}

// offer is a release kept for later, with its link sealed.
type offer struct {
	bun.BaseModel `bun:"table:offers"`

	ID         uuid.UUID  `bun:"id,pk,type:uuid"`
	SearchID   *uuid.UUID `bun:"search_id,type:uuid"` // nil: taken once the wait is over
	TitleID    uuid.UUID  `bun:"title_id,type:uuid"`
	DecisionID uuid.UUID  `bun:"decision_id,type:uuid"`
	IndexerID  uuid.UUID  `bun:"indexer_id,type:uuid"`
	Key        []byte     `bun:"release_key"`
	Link       []byte     `bun:"link"`
	Seeders    *int       `bun:"seeders"`
	WaitUntil  *time.Time `bun:"wait_until"`
	Asked      bool       `bun:"asked"`
	CreatedAt  time.Time  `bun:"created_at,nullzero,default:current_timestamp"`
}

// Offer is a release the user may pick. The link stays here: it may hold a key.
type Offer struct {
	ID       uuid.UUID
	Seeders  *int
	Decision decision.Record
}

// ErrNotFound means there's no such search, offer or download, or not any more.
var ErrNotFound = errors.New("not found")

// Taken means that another download has the episodes, or the movie, already.
type Taken struct{ By Download }

func (e *Taken) Error() string {
	switch e.By.State {
	case Unclear:
		return e.By.ReleaseName + " may be on its way already: " + e.By.Reason
	case Blocked:
		return e.By.ReleaseName + " was taken already, and needs you: " + e.By.Reason
	default:
		return e.By.ReleaseName + " is on its way already"
	}
}

// Store keeps searches, offers and downloads.
type Store struct {
	db        *bun.DB
	keys      *secrets.Store
	decisions *decision.Store
	now       func() time.Time
}

// NewStore returns a store on d. Links are sealed with keys.
func NewStore(d *db.DB, keys *secrets.Store) *Store {
	return &Store{db: d.Bun, keys: keys, decisions: decision.NewStore(d), now: time.Now}
}

// start queues a search and its job, or returns the same one still waiting.
func (s *Store) start(ctx context.Context, q Search) (id uuid.UUID, err error) {
	want := q.Want
	if want == nil {
		want = []uuid.UUID{}
	}
	raw, err := json.Marshal(want)
	if err != nil {
		return uuid.Nil, err
	}
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockTitle(ctx, tx, q.TitleID); err != nil {
			return err
		}
		err := tx.NewRaw(`SELECT id FROM searches WHERE title_id = ? AND trigger = ? AND season IS NOT DISTINCT FROM ? AND want = ?::jsonb
			AND state = 'queued' LIMIT 1`, q.TitleID, q.Trigger, q.Season, string(raw)).Scan(ctx, &id)
		if err == nil || !db.IsNoRows(err) {
			return err
		}
		id = db.NewID()
		if _, err := tx.ExecContext(ctx, "INSERT INTO searches (id, title_id, trigger, season, want, created_at) VALUES (?, ?, ?, ?, ?::jsonb, ?)",
			id, q.TitleID, q.Trigger, q.Season, string(raw), s.now()); err != nil {
			return err
		}
		_, err = jobs.Enqueue(ctx, tx, JobRun, runPayload{id}, jobs.MaxAttempts(3))
		return err
	})
	return id, err
}

func lockTitle(ctx context.Context, tx bun.Tx, id uuid.UUID) error {
	var got uuid.UUID
	err := tx.NewRaw("SELECT id FROM titles WHERE id = ? FOR UPDATE", id).Scan(ctx, &got)
	if db.IsNoRows(err) {
		return library.ErrNoTitle
	}
	return err
}

// Get returns a search.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (Search, error) {
	var out Search
	err := s.db.NewSelect().Model(&out).Where("id = ?", id).Scan(ctx)
	if db.IsNoRows(err) {
		return Search{}, ErrNotFound
	}
	return out, err
}

func (s *Store) running(ctx context.Context, id uuid.UUID) error {
	_, err := s.db.ExecContext(ctx, "UPDATE searches SET state = 'running' WHERE id = ? AND finished_at IS NULL", id)
	return err
}

func (s *Store) finish(ctx context.Context, id uuid.UUID, state State, summary string, r Report) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "UPDATE searches SET state = ?, summary = ?, report = ?::jsonb, finished_at = ? WHERE id = ? AND finished_at IS NULL",
		state, summary, string(raw), s.now(), id)
	return err
}

// releaseKey tells an indexer's releases apart without keeping the GUID.
func releaseKey(guid string) string {
	sum := sha256.Sum256([]byte(guid))
	return string(sum[:])
}

// offer keeps candidates with their stored decisions: for the user to pick
// from a search, or without one until their wait is over.
func (s *Store) offer(ctx context.Context, idb bun.IDB, search *uuid.UUID, title uuid.UUID, cs []candidate, rs []decision.Record) error {
	if len(cs) == 0 {
		return nil
	}
	rows := make([]offer, len(cs))
	for i, c := range cs {
		id := db.NewID()
		rows[i] = offer{ID: id, SearchID: search, TitleID: title, DecisionID: rs[i].ID, IndexerID: c.indexer, Key: []byte(c.key),
			Link: s.keys.Seal(id, c.link), Seeders: c.seeders, Asked: c.asked, CreatedAt: s.now()}
		if search == nil {
			rows[i].WaitUntil = rs[i].WaitUntil
		}
	}
	q := idb.NewInsert().Model(&rows)
	if search == nil {
		// Its link is sealed for its ID, so both change.
		q = q.On("CONFLICT (title_id, indexer_id, release_key) WHERE search_id IS NULL DO UPDATE").
			Set("id = EXCLUDED.id, decision_id = EXCLUDED.decision_id, link = EXCLUDED.link, seeders = EXCLUDED.seeders, wait_until = EXCLUDED.wait_until, asked = offer.asked OR EXCLUDED.asked")
	}
	_, err := q.Exec(ctx)
	return err
}

// Offers lists what a search found for the user to pick from, best first.
func (s *Store) Offers(ctx context.Context, search uuid.UUID) ([]Offer, error) {
	var rows []offer
	if err := s.db.NewSelect().Model(&rows).Where("search_id = ?", search).Order("id").Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]Offer, 0, len(rows))
	for _, r := range rows {
		d, err := s.decisions.Get(ctx, r.DecisionID)
		if errors.Is(err, decision.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, Offer{ID: r.ID, Seeders: r.Seeders, Decision: d})
	}
	return out, nil
}

// candidate is the release of an offer, with the decision made then.
func (s *Store) candidate(ctx context.Context, o offer) (candidate, error) {
	d, err := s.decisions.Get(ctx, o.DecisionID)
	if errors.Is(err, decision.ErrNotFound) {
		return candidate{}, ErrNotFound
	}
	if err != nil {
		return candidate{}, err
	}
	link, err := s.keys.Unseal(o.ID, o.Link)
	if err != nil {
		return candidate{}, fmt.Errorf("the saved link of %s: %w", d.Release.Name, err)
	}
	c := candidate{Decision: d.Decision, indexer: o.IndexerID, key: string(o.Key), link: link, seeders: o.Seeders, asked: o.Asked, offer: o.ID}
	if d.Verdict == decision.Waiting {
		c.waited = d.Reason
	}
	err = s.db.NewRaw("SELECT COALESCE((settings->>'priority')::int, 0) FROM indexers WHERE id = ?", o.IndexerID).Scan(ctx, &c.priority)
	if db.IsNoRows(err) {
		return candidate{}, ErrNotFound
	}
	return c, err
}

// claim stores the decision to take a release together with its download, so
// that nothing else takes the same episodes. *Taken if something has.
func (s *Store) claim(ctx context.Context, c candidate) (Download, error) {
	title := c.TitleID
	d := Download{ID: db.NewID(), TitleID: &title, Title: c.Title, Library: c.Library, Episodes: c.episodes(), ReleaseName: c.Release.Name,
		Size: c.Release.Size, Hash: c.Release.Hash, Protocol: c.Release.Protocol, IndexerID: &c.indexer, Indexer: c.Release.Indexer,
		State: Sending, CreatedAt: s.now(), UpdatedAt: s.now()}
	if d.Episodes == nil {
		d.Episodes = []uuid.UUID{}
	}
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockTitle(ctx, tx, title); err != nil {
			return err
		}
		on, err := s.active(ctx, tx, title)
		if err != nil {
			return err
		}
		if by := holds(on, d.Episodes); by != nil {
			return &Taken{*by}
		}
		rs, err := s.decisions.With(tx).Save(ctx, c.Decision)
		if err != nil {
			return err
		}
		d.DecisionID = &rs[0].ID
		if c.offer != uuid.Nil {
			// A waiting offer is used up; a search's stays to pick from again.
			if _, err := tx.ExecContext(ctx, "DELETE FROM offers WHERE id = ? AND search_id IS NULL", c.offer); err != nil {
				return err
			}
		}
		_, err = tx.NewInsert().Model(&d).Exec(ctx)
		return err
	})
	if err != nil {
		return Download{}, err
	}
	return d, nil
}

// keep stores decisions on releases that weren't taken, and offers for those
// to come back to: in a search all of them, otherwise those that wait.
// Decisions that only repeat an earlier one are left out. Waiting offers that
// were judged once more are moved on or used up.
func (s *Store) keep(ctx context.Context, search *uuid.UUID, title uuid.UUID, cs []candidate) error {
	said := map[string]bool{}
	line := func(name string, v decision.Verdict, reason string) string {
		return string(v) + "\x00" + name + "\x00" + reason
	}
	if search == nil {
		var old []struct {
			ReleaseName, Reason string
			Verdict             decision.Verdict
		}
		if err := s.db.NewRaw("SELECT release_name, verdict, reason FROM decisions WHERE title_id = ? AND decided_at > ?",
			title, s.now().Add(-searchesKept)).Scan(ctx, &old); err != nil {
			return err
		}
		for _, o := range old {
			said[line(o.ReleaseName, o.Verdict, o.Reason)] = true
		}
	}
	var ds []decision.Decision
	var offers []candidate
	var of []int                       // the ds they come with
	again := map[uuid.UUID]time.Time{} // offers that wait on for the same reason
	var used []uuid.UUID               // offers that don't
	for _, c := range cs {
		waits := c.Verdict == decision.Waiting
		if search == nil && c.offer != uuid.Nil {
			if waits && c.Reason == c.waited && c.WaitUntil != nil {
				again[c.offer] = *c.WaitUntil
				continue
			}
			used = append(used, c.offer)
		}
		switch {
		case search != nil || waits && c.link != "":
			offers, of = append(offers, c), append(of, len(ds))
		case said[line(c.Release.Name, c.Verdict, c.Reason)]:
			continue
		}
		ds = append(ds, c.Decision)
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for id, until := range again {
			if _, err := tx.ExecContext(ctx, "UPDATE offers SET wait_until = ? WHERE id = ?", until, id); err != nil {
				return err
			}
		}
		if err := dropOffers(ctx, tx, used); err != nil {
			return err
		}
		rs, err := s.decisions.With(tx).Save(ctx, ds...)
		if err != nil {
			return err
		}
		records := make([]decision.Record, len(of))
		for i, n := range of {
			records[i] = rs[n]
		}
		return s.offer(ctx, tx, search, title, offers, records)
	})
}

// waiting lists the titles that have an offer whose wait is over.
func (s *Store) waiting(ctx context.Context) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.db.NewRaw("SELECT DISTINCT title_id FROM offers WHERE search_id IS NULL AND wait_until <= ?", s.now()).Scan(ctx, &out)
	return out, err
}

func (s *Store) waitingOffers(ctx context.Context, title uuid.UUID) ([]offer, error) {
	var out []offer
	err := s.db.NewSelect().Model(&out).Where("title_id = ? AND search_id IS NULL", title).Order("id").Scan(ctx)
	return out, err
}

func dropOffers(ctx context.Context, idb bun.IDB, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := idb.ExecContext(ctx, "DELETE FROM offers WHERE id IN (?)", bun.List(ids))
	return err
}

// overdue lists tracked titles with something missing whose last regular
// search is long enough ago: a day while it's new, two weeks after that.
func (s *Store) overdue(ctx context.Context, limit int) ([]uuid.UUID, error) {
	now := s.now()
	var out []uuid.UUID
	err := s.db.NewRaw(`WITH there AS (
		SELECT ef.episode_id FROM episode_files ef JOIN media_files f ON f.id = ef.file_id WHERE f.missing_since IS NULL
	), lacking AS (
		SELECT t.id, max(e.aired) > ? AS new FROM titles t JOIN episodes e ON e.title_id = t.id
		WHERE t.tracked AND NOT t.staged AND e.tracked AND NOT e.pending AND e.aired <= ?
			AND NOT EXISTS (SELECT 1 FROM there WHERE episode_id = e.id)
			AND NOT EXISTS (SELECT 1 FROM linked_films l WHERE l.episode_id = e.id AND l.linked)
		GROUP BY t.id
		UNION ALL
		SELECT t.id, t.added_at > ? FROM titles t WHERE t.tracked AND NOT t.staged AND t.kind = 'movie'
			AND NOT EXISTS (SELECT 1 FROM media_files f WHERE f.title_id = t.id AND f.missing_since IS NULL)
	), last AS (SELECT title_id, max(created_at) AS at FROM searches WHERE trigger = 'missing' GROUP BY title_id)
	SELECT l.id FROM lacking l LEFT JOIN last ON last.title_id = l.id
	WHERE last.at IS NULL OR last.at < CASE WHEN l.new THEN ?::timestamptz ELSE ? END
	ORDER BY last.at NULLS FIRST, l.new DESC, l.id LIMIT ?`,
		now.Add(-newFor), now, now.Add(-newFor), now.Add(-24*time.Hour), now.Add(-newFor), limit).Scan(ctx, &out)
	return out, err
}

const newFor = 14 * 24 * time.Hour

// holds returns the download that has one of the episodes, or the movie.
func holds(on []Download, eps []uuid.UUID) *Download {
	for i, d := range on {
		if len(eps) == 0 && len(d.Episodes) == 0 || overlap(d.Episodes, eps) {
			return &on[i]
		}
	}
	return nil
}

// active lists the title's downloads that are on their way.
func (s *Store) active(ctx context.Context, idb bun.IDB, title uuid.UUID) ([]Download, error) {
	var out []Download
	err := idb.NewSelect().Model(&out).Where("title_id = ? AND NOT in_library AND state IN (?)", title, bun.List(active)).Order("id").Scan(ctx)
	return out, err
}

// settle records what came of sending a download.
func (s *Store) settle(ctx context.Context, d Download) error {
	_, err := s.db.NewUpdate().Model(&d).Column("state", "reason", "never_again", "client_id", "client", "item_id").
		Set("updated_at = ?", s.now()).WherePK().Where("state = ?", Sending).Exec(ctx)
	return err
}

// Download returns a download.
func (s *Store) Download(ctx context.Context, id uuid.UUID) (Download, error) {
	var out Download
	err := s.db.NewSelect().Model(&out).Where("id = ?", id).Scan(ctx)
	if db.IsNoRows(err) {
		return Download{}, ErrNotFound
	}
	return out, err
}

// Downloads lists downloads, newest first: a title's, or with uuid.Nil all.
func (s *Store) Downloads(ctx context.Context, title uuid.UUID, limit int) ([]Download, error) {
	var out []Download
	q := s.db.NewSelect().Model(&out).Order("id DESC").Limit(int64(min(max(limit, 1), 200)))
	if title != uuid.Nil {
		q = q.Where("title_id = ?", title)
	}
	err := q.Scan(ctx)
	return out, err
}

// Forget stops following a download, so that its episodes can be looked for
// again. The download client isn't asked anything. While Curator is sending or
// importing one, it can't be stopped: that is ErrNotFound.
func (s *Store) Forget(ctx context.Context, id uuid.UUID) error {
	res, err := s.db.ExecContext(ctx, "UPDATE downloads SET state = CASE WHEN in_library THEN 'imported' ELSE 'removed' END, reason = CASE WHEN in_library THEN '' ELSE 'You stopped following it' END, updated_at = ? WHERE id = ? AND state IN (?)",
		s.now(), id, bun.List([]DownloadState{Downloading, Unclear, Seeding, Blocked}))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Blocked lists the releases that failed by their own fault, for the decision
// engine's "Never grab" check.
func (s *Store) Blocked(ctx context.Context) ([]decision.Blocked, error) {
	var rows []Download
	if err := s.db.NewSelect().Model(&rows).Column("title_id", "release_name", "hash", "reason").Where("never_again AND title_id IS NOT NULL").Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]decision.Blocked, len(rows))
	for i, d := range rows {
		out[i] = decision.Blocked{Name: d.ReleaseName, Hash: d.Hash, TitleID: *d.TitleID, By: decision.BlockedByFailure, Reason: d.Reason}
	}
	return out, nil
}

// settingAutomatic is the settings key for searching without being asked.
const settingAutomatic = "search.automatic"

// Automatic reports whether Curator looks for releases by itself: new ones at
// the indexers, and what is missing. It's off until the user turns it on.
func (s *Store) Automatic(ctx context.Context) (bool, error) {
	var on bool
	err := s.db.NewRaw("SELECT value = 'true'::jsonb FROM settings WHERE key = ?", settingAutomatic).Scan(ctx, &on)
	if db.IsNoRows(err) {
		return false, nil
	}
	return on, err
}

// unwanted says why Curator shouldn't take anything for a title by itself, or
// "". The user may change that while a search is queued or running.
func (s *Store) unwanted(ctx context.Context, title uuid.UUID) (string, error) {
	on, err := s.Automatic(ctx)
	if err != nil {
		return "", err
	}
	if !on {
		return "Automatic searching was turned off", nil
	}
	err = library.Live(ctx, s.db, title)
	if library.IsStaged(err) {
		return err.Error(), nil
	}
	if err != nil {
		return "", err
	}
	var t struct {
		Name    string
		Tracked bool
	}
	err = s.db.NewRaw("SELECT name, tracked FROM titles WHERE id = ?", title).Scan(ctx, &t)
	if db.IsNoRows(err) {
		return "", library.ErrNoTitle
	}
	if err != nil || t.Tracked {
		return "", err
	}
	return t.Name + " isn't monitored any more", nil
}

// SetAutomatic turns searching without being asked on or off. Off, releases
// it left waiting aren't taken either.
func (s *Store) SetAutomatic(ctx context.Context, on bool) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, to_jsonb(?::boolean), now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, settingAutomatic, on)
	return err
}

// unseen returns the results the RSS check hasn't dealt with.
func (s *Store) unseen(ctx context.Context, indexer uuid.UUID, guids []string) (map[string]bool, error) {
	out := map[string]bool{}
	keys := make([][]byte, len(guids))
	for i, g := range guids {
		keys[i], out[g] = []byte(releaseKey(g)), true
	}
	if len(keys) == 0 {
		return out, nil
	}
	var seen [][]byte
	if err := s.db.NewRaw("SELECT release_key FROM feed_seen WHERE indexer_id = ? AND release_key IN (?)", indexer, bun.List(keys)).Scan(ctx, &seen); err != nil {
		return nil, err
	}
	for i, g := range guids {
		if slices.ContainsFunc(seen, func(k []byte) bool { return string(k) == string(keys[i]) }) {
			delete(out, g)
		}
	}
	return out, nil
}

// see marks results as dealt with, or as still listed.
func (s *Store) see(ctx context.Context, indexer uuid.UUID, guids []string) error {
	type row struct {
		bun.BaseModel `bun:"table:feed_seen"`
		IndexerID     uuid.UUID `bun:"indexer_id,type:uuid"`
		Key           []byte    `bun:"release_key"`
		SeenAt        time.Time `bun:"seen_at"`
	}
	var rows []row
	once := map[string]bool{}
	for _, g := range guids {
		if !once[g] {
			once[g] = true
			rows = append(rows, row{IndexerID: indexer, Key: []byte(releaseKey(g)), SeenAt: s.now()})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	_, err := s.db.NewInsert().Model(&rows).On("CONFLICT (indexer_id, release_key) DO UPDATE").Set("seen_at = EXCLUDED.seen_at").Exec(ctx)
	return err
}

const (
	searchesKept = 30 * 24 * time.Hour
	seenKept     = 30 * 24 * time.Hour // since it was last listed
	sendingFor   = 10 * time.Minute    // far longer than a client is waited for
	runningFor   = 24 * time.Hour
)

// sweep forgets what is over, and settles what was cut off.
func (s *Store) sweep(ctx context.Context) error {
	now := s.now()
	for _, q := range []struct {
		sql    string
		before time.Time
	}{
		{"DELETE FROM searches WHERE created_at < ?", now.Add(-searchesKept)},
		{"DELETE FROM feed_seen WHERE seen_at < ?", now.Add(-seenKept)},
		{"UPDATE searches SET state = 'failed', summary = 'It was cut off; search again', finished_at = now() WHERE finished_at IS NULL AND created_at < ?", now.Add(-runningFor)},
	} {
		if _, err := s.db.ExecContext(ctx, q.sql, q.before); err != nil {
			return fmt.Errorf("clean up searches: %w", err)
		}
	}
	return nil
}

// cutOff settles downloads that Curator was stopped in the middle of sending.
func (s *Store) cutOff(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE downloads SET state = 'unclear', reason = 'Curator was stopped while sending it; look in the download client', updated_at = ?
		WHERE state = 'sending' AND created_at < ?`, s.now(), s.now().Add(-sendingFor))
	return err
}

// Following lists the downloads that aren't over yet, oldest first.
func (s *Store) Following(ctx context.Context) ([]Download, error) {
	var out []Download
	err := s.db.NewSelect().Model(&out).Where("state IN (?)", bun.List(active)).Order("id").Scan(ctx)
	return out, err
}

// Advance records how a download is doing, provided that it's still in the
// state it was read in. False means that it isn't: the user may have stopped
// following it meanwhile, and that stands.
func (s *Store) Advance(ctx context.Context, d Download, was DownloadState) (bool, error) {
	return s.advance(ctx, s.db, d, was)
}

// RecordImport makes the transition and its notification jobs durable together.
// A stale worker must never enqueue another copy of a recorded import.
func (s *Store) RecordImport(ctx context.Context, d Download, notify func(context.Context, bun.Tx, uuid.UUID, uuid.UUID) error) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var done bool
		if err := tx.NewRaw("SELECT in_library FROM downloads WHERE id=? AND state=? FOR UPDATE", d.ID, Importing).Scan(ctx, &done); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("the download is no longer importing. Refresh the queue")
			}
			return err
		}
		if done {
			return nil
		}
		d.InLibrary = true
		ok, err := s.advance(ctx, tx, d, Importing)
		if err != nil {
			return err
		}
		if !ok {
			return sql.ErrNoRows
		}
		if notify != nil && d.TitleID != nil {
			return notify(ctx, tx, *d.TitleID, d.ID)
		}
		return nil
	})
}

func (s *Store) advance(ctx context.Context, db bun.IDB, d Download, was DownloadState) (bool, error) {
	res, err := db.NewUpdate().Model(&d).
		Column("state", "reason", "never_again", "size", "client_state", "remaining", "note", "path", "gone_since", "in_library", "no_link", "import_now").
		Set("updated_at = ?", s.now()).WherePK().Where("state = ?", was).Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
