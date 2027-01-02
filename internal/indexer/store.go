package indexer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/secrets"
)

// ErrNotFound means there is no such indexer or source, or not any more.
var ErrNotFound = errors.New("no such indexer")

// Settings are the user's for an indexer. A sync never changes them.
type Settings struct {
	Libraries []metadata.Library `json:"libraries"`
	// Categories to search in. None: the usual ones for the library.
	Categories  []int `json:"categories,omitempty"`
	RSS         bool  `json:"rss"`
	Automatic   bool  `json:"automatic"`
	Interactive bool  `json:"interactive"`
	Priority    int   `json:"priority"` // 1 to 50; lower is searched first
	// Limits are for any 24 hours; 0 is none.
	RequestLimit int `json:"request_limit,omitempty"`
	GrabLimit    int `json:"grab_limit,omitempty"`
	// For torrents. Without a goal the download client's own applies.
	MinSeeders  int     `json:"min_seeders,omitempty"`
	SeedRatio   float64 `json:"seed_ratio,omitempty"`
	SeedMinutes int     `json:"seed_minutes,omitempty"`
}

// DefaultSettings use an indexer for everything.
func DefaultSettings() Settings {
	return Settings{Libraries: slices.Clone(metadata.Libraries), RSS: true, Automatic: true, Interactive: true, Priority: 25}
}

func (s Settings) check(p profile.Protocol) error {
	if len(s.Libraries) == 0 {
		return refuse("pick at least one library; pause the indexer to stop using it")
	}
	for _, l := range s.Libraries {
		if !slices.Contains(metadata.Libraries, l) {
			return refuse("unknown library %q", l)
		}
	}
	if s.Priority < 1 || s.Priority > 50 {
		return refuse("the priority goes from 1 to 50")
	}
	if slices.ContainsFunc(s.Categories, func(c int) bool { return c <= 0 }) {
		return refuse("a category is a number above 0")
	}
	if s.RequestLimit < 0 || s.GrabLimit < 0 || s.MinSeeders < 0 || s.SeedMinutes < 0 || !(s.SeedRatio >= 0 && s.SeedRatio < 1000) {
		return refuse("limits and seed goals can't be below 0, and a ratio not above 999")
	}
	if p != profile.Torrent && (s.MinSeeders != 0 || s.SeedRatio != 0 || s.SeedMinutes != 0) {
		return refuse("seeders and seed goals are for torrents only")
	}
	return nil
}

// Indexer is one feed Curator searches.
type Indexer struct {
	bun.BaseModel `bun:"table:indexers,alias:i"`

	ID        uuid.UUID        `bun:"id,pk,type:uuid"`
	SourceID  *uuid.UUID       `bun:"source_id,type:uuid"` // nil: added by hand
	RemoteID  string           `bun:"remote_id"`
	Name      string           `bun:"name"`
	Protocol  profile.Protocol `bun:"protocol"`
	URL       string           `bun:"url"`
	Site      string           `bun:"site"`
	GoneSince *time.Time       `bun:"gone_since"`

	Settings  Settings `bun:"settings,type:jsonb"`
	Paused    bool     `bun:"paused"`
	Preferred bool     `bun:"preferred"`

	Caps       *Caps      `bun:"caps,type:jsonb"`
	Failures   int        `bun:"failures"` // of one kind in a row
	FailKind   Kind       `bun:"fail_kind"`
	FailReason string     `bun:"fail_reason"`
	RetryAt    *time.Time `bun:"retry_at"`
	GrabsAt    *time.Time `bun:"grabs_at"`
	CreatedAt  time.Time  `bun:"created_at"`
	UpdatedAt  time.Time  `bun:"updated_at"`
}

// Status is what an indexer is doing.
type Status string

const (
	Healthy    Status = "healthy"
	Paused     Status = "paused"      // by the user
	Gone       Status = "gone"        // its manager doesn't list it any more
	Duplicate  Status = "duplicate"   // another copy of the tracker is used
	BadKey     Status = "bad_key"     // the user has to act
	LimitHit   Status = "limit_hit"   // the indexer's or the user's
	BackingOff Status = "backing_off" // after failures
)

// Listed is an indexer with its state now.
type Listed struct {
	Indexer
	Status      Status
	Reason      string // why it isn't used, or what went wrong last; "" for nothing
	DuplicateOf uuid.UUID
	libraries   []metadata.Library // it's searched for; another copy has the rest
	// Requests and Grabs are those of the last 24 hours.
	Requests, Grabs int
}

// NotNow means an indexer isn't asked at the moment, and why.
type NotNow struct {
	Name   string
	Status Status
	Reason string
	Until  *time.Time // nil when the user has to act
}

func (e *NotNow) Error() string { return e.Name + ": " + e.Reason }

// Store keeps the indexers, their sources and what they were asked.
type Store struct {
	db   *bun.DB
	keys *secrets.Store
	now  func() time.Time
}

// NewStore returns a Store on d. API keys go to keys.
func NewStore(d *db.DB, keys *secrets.Store) *Store {
	return &Store{db: d.Bun, keys: keys, now: time.Now}
}

// New is an indexer the user adds by hand.
type New struct {
	Name     string
	Protocol profile.Protocol
	URL      string // the whole endpoint, API path included
	Key      string // "" for none
	Settings Settings
	Caps     *Caps // from a test, if there was one
}

// Create adds an indexer by hand.
func (s *Store) Create(ctx context.Context, n New) (Indexer, error) {
	ix := Indexer{ID: db.NewID(), Name: clean(n.Name), Protocol: n.Protocol, Settings: n.Settings, Caps: n.Caps, CreatedAt: s.now(), UpdatedAt: s.now()}
	var err error
	if ix.URL, err = endpoint(n.URL); err != nil {
		return Indexer{}, err
	}
	if ix.Name == "" {
		return Indexer{}, refuse("give the indexer a name")
	}
	if n.Protocol != profile.Usenet && n.Protocol != profile.Torrent {
		return Indexer{}, refuse("unknown protocol %q", n.Protocol)
	}
	if err := n.Settings.check(n.Protocol); err != nil {
		return Indexer{}, err
	}
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().Model(&ix).Exec(ctx); err != nil {
			return err
		}
		if n.Key == "" {
			return nil
		}
		return s.keys.With(tx).Set(ctx, secrets.IndexerKey(ix.ID), n.Key)
	})
	if err != nil {
		return Indexer{}, fmt.Errorf("add indexer: %w", err)
	}
	return ix, nil
}

// endpoint checks a URL the user gave and drops what doesn't belong.
func endpoint(s string) (string, error) {
	u, err := parseURL(s)
	if err != nil {
		return "", err
	}
	for k := range u.Query() {
		if k = strings.ToLower(k); k == "apikey" || k == "api_key" || k == "passkey" {
			return "", refuse("leave %s out of the URL and enter it as the API key, where it's kept encrypted", k)
		}
	}
	u.Fragment = ""
	return u.String(), nil
}

// Change is an edit of an indexer.
type Change struct {
	Name, URL string  // "" keeps it; both belong to the source of a synced one
	Key       *string // nil keeps it, "" removes it
	Settings  Settings
}

// Update applies the user's edit.
func (s *Store) Update(ctx context.Context, id uuid.UUID, c Change) error {
	return s.locked(ctx, id, func(tx bun.Tx, ix *Indexer) error {
		if err := c.Settings.check(ix.Protocol); err != nil {
			return err
		}
		ix.Settings = c.Settings
		name, to := cmp.Or(clean(c.Name), ix.Name), ix.URL
		if c.URL != "" {
			var err error
			if to, err = endpoint(c.URL); err != nil {
				return err
			}
		}
		if ix.SourceID != nil && (name != ix.Name || to != ix.URL || c.Key != nil) {
			return refuse("the name, URL and key of a synced indexer are changed where it comes from")
		}
		if to != ix.URL || c.Key != nil {
			ix.clearFailure()
		}
		if c.Key == nil && !sameServer(ix.URL, to) {
			if had, err := s.keys.With(tx).Status(ctx, secrets.IndexerKey(id)); err != nil {
				return err
			} else if had != secrets.NotSet {
				return refuse("the URL is another server: enter the API key again, so the saved one isn't sent there")
			}
		}
		ix.Name, ix.URL = name, to
		return setKey(ctx, s.keys.With(tx), secrets.IndexerKey(id), c.Key)
	})
}

func setKey(ctx context.Context, keys *secrets.Store, n secrets.Name, key *string) error {
	switch {
	case key == nil:
		return nil
	case *key == "":
		return keys.Delete(ctx, n)
	}
	return keys.Set(ctx, n, *key)
}

func sameServer(a, b string) bool {
	x, err1 := url.Parse(a)
	y, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && x.Scheme == y.Scheme && strings.EqualFold(x.Host, y.Host)
}

// locked reads an indexer, lets change edit it and saves it, with nobody else
// changing it meanwhile.
func (s *Store) locked(ctx context.Context, id uuid.UUID, change func(bun.Tx, *Indexer) error) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var ix Indexer
		if err := tx.NewSelect().Model(&ix).Where("id = ?", id).For("UPDATE").Scan(ctx); err != nil {
			return notFound(err)
		}
		if err := change(tx, &ix); err != nil {
			return err
		}
		ix.UpdatedAt = s.now()
		_, err := tx.NewUpdate().Model(&ix).WherePK().ExcludeColumn("created_at").Exec(ctx)
		return err
	})
}

func notFound(err error) error {
	if db.IsNoRows(err) {
		return ErrNotFound
	}
	return err
}

// SetPaused stops or resumes using an indexer.
func (s *Store) SetPaused(ctx context.Context, id uuid.UUID, paused bool) error {
	return s.locked(ctx, id, func(_ bun.Tx, ix *Indexer) error { ix.Paused = paused; return nil })
}

// RetryNow ends the wait after failures.
func (s *Store) RetryNow(ctx context.Context, id uuid.UUID) error {
	return s.locked(ctx, id, func(_ bun.Tx, ix *Indexer) error { ix.RetryAt = nil; return nil })
}

// Delete removes an indexer added by hand, and its key.
func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var ix Indexer
		if err := tx.NewSelect().Model(&ix).Where("id = ?", id).For("UPDATE").Scan(ctx); err != nil {
			return notFound(err)
		}
		if ix.SourceID != nil && ix.GoneSince == nil {
			return refuse("the next sync would add it again: remove it where it comes from, or pause it here")
		}
		if _, err := tx.NewDelete().Model(&ix).WherePK().Exec(ctx); err != nil {
			return err
		}
		return s.keys.With(tx).Delete(ctx, secrets.IndexerKey(id))
	})
}

// Feed is how to ask an indexer, with its key.
func (s *Store) Feed(ctx context.Context, id uuid.UUID) (Feed, error) {
	var ix Indexer
	if err := s.db.NewSelect().Model(&ix).Where("id = ?", id).Scan(ctx); err != nil {
		return Feed{}, notFound(err)
	}
	name := secrets.IndexerKey(id)
	if ix.SourceID != nil {
		name = secrets.IndexerSourceKey(*ix.SourceID)
	}
	key, _, err := s.keys.Get(ctx, name)
	if err != nil && !errors.Is(err, secrets.ErrNotSet) {
		return Feed{}, fmt.Errorf("%s: %w", ix.Name, err)
	}
	return Feed{Name: ix.Name, Protocol: ix.Protocol, URL: ix.URL, Key: key}, nil
}

type usage struct {
	IndexerID uuid.UUID `bun:"indexer_id"`
	Requests  int       `bun:"requests"`
	Grabs     int       `bun:"grabs"`
}

// used is what the indexers were asked in the last 24 hours. The hour that is
// partly in counts whole: rather a request too few than one too many.
func used(ctx context.Context, idb bun.IDB, now time.Time, ids ...uuid.UUID) (map[uuid.UUID]usage, error) {
	var rows []usage
	q := idb.NewSelect().Table("indexer_usage").ColumnExpr("indexer_id, sum(requests) AS requests, sum(grabs) AS grabs").
		Where("hour >= ?", now.Add(-24*time.Hour).UTC().Truncate(time.Hour)).Group("indexer_id")
	if len(ids) > 0 {
		q = q.Where("indexer_id IN (?)", bun.List(ids))
	}
	if err := q.Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("read indexer usage: %w", err)
	}
	out := map[uuid.UUID]usage{}
	for _, r := range rows {
		out[r.IndexerID] = r
	}
	return out, nil
}

// List returns every indexer, the first to be searched first.
func (s *Store) List(ctx context.Context) ([]Listed, error) { return s.list(ctx, s.db) }

func (s *Store) list(ctx context.Context, idb bun.IDB) ([]Listed, error) {
	var rows []Indexer
	if err := idb.NewSelect().Model(&rows).Scan(ctx); err != nil {
		return nil, fmt.Errorf("list indexers: %w", err)
	}
	now := s.now()
	use, err := used(ctx, idb, now)
	if err != nil {
		return nil, err
	}
	out := make([]Listed, len(rows))
	for i, ix := range rows {
		out[i] = Listed{Indexer: ix, libraries: ix.Settings.Libraries, Requests: use[ix.ID].Requests, Grabs: use[ix.ID].Grabs}
		if n := ix.notNow(out[i].Requests, now); n != nil {
			out[i].Status, out[i].Reason = n.Status, n.Reason
		} else {
			out[i].Status = Healthy
			if ix.Failures > 0 {
				out[i].Reason = "The last call failed: " + ix.FailReason + ". Curator tries again at the next search."
			}
		}
	}
	markCopies(out)
	slices.SortFunc(out, func(a, b Listed) int {
		return cmp.Or(cmp.Compare(a.Settings.Priority, b.Settings.Priority), strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), slices.Compare(a.ID[:], b.ID[:]))
	})
	return out, nil
}

// notNow says why the indexer can't be asked, or nil.
func (ix *Indexer) notNow(requests int, now time.Time) *NotNow {
	n := &NotNow{Name: ix.Name}
	waiting := ix.Failures > 0 && ix.RetryAt != nil && now.Before(*ix.RetryAt)
	limit := ix.Settings.RequestLimit
	switch {
	case ix.Paused:
		n.Status, n.Reason = Paused, "paused by you"
	case ix.GoneSince != nil:
		n.Status, n.Reason = Gone, "not listed any more where it came from, since "+ix.GoneSince.Format("2 Jan 2006")
	case waiting:
		n.Until, n.Reason = ix.RetryAt, ix.FailReason
		switch ix.FailKind {
		case KeyRefused:
			n.Status = BadKey
		case LimitReached:
			n.Status = LimitHit
		default:
			n.Status = BackingOff
			if ix.Failures > 1 {
				n.Reason = fmt.Sprintf("%s (%d times in a row)", ix.FailReason, ix.Failures)
			}
		}
	case limit > 0 && requests >= limit:
		n.Status, n.Reason = LimitHit, fmt.Sprintf("%d of the %d requests a day you allow are used", requests, limit)
	default:
		return nil
	}
	return n
}

// markCopies finds trackers that come from two places, and leaves one of each
// in use: the one the user chose, else the one searched first. A copy for a
// library that the ones in use don't have stays in use for that one.
func markCopies(all []Listed) {
	order := make([]*Listed, 0, len(all))
	for i := range all {
		if s := all[i].Status; s != Paused && s != Gone {
			order = append(order, &all[i])
		}
	}
	slices.SortFunc(order, func(a, b *Listed) int {
		if a.Preferred != b.Preferred {
			if a.Preferred {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Settings.Priority, b.Settings.Priority), slices.Compare(a.ID[:], b.ID[:]))
	})
	var kept []*Listed
	for _, l := range order {
		var same *Listed
		left := slices.Clone(l.Settings.Libraries)
		for _, k := range kept {
			if k.sameTracker(l.Indexer) {
				same = cmp.Or(same, k)
				left = slices.DeleteFunc(left, func(lib metadata.Library) bool { return slices.Contains(k.libraries, lib) })
			}
		}
		l.libraries = left
		if same == nil || len(left) > 0 {
			kept = append(kept, l)
			continue
		}
		l.Status, l.DuplicateOf = Duplicate, same.ID
		l.Reason = "the same tracker as " + same.Name + ", which is used instead"
	}
}

// sameTracker reports whether two indexers are one tracker from two places.
// The user can tell two they added themselves apart, and so can a manager.
func (ix Indexer) sameTracker(other Indexer) bool {
	from := func(x Indexer) uuid.UUID {
		if x.SourceID == nil {
			return uuid.Nil
		}
		return *x.SourceID
	}
	if ix.Protocol != other.Protocol || from(ix) == from(other) {
		return false
	}
	if ix.Site != "" && other.Site != "" {
		return ix.Site == other.Site
	}
	a := plainName(ix.Name)
	return a != "" && a == plainName(other.Name)
}

// plainName is a tracker's name without what managers add to it.
func plainName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, tail := range []string{"(prowlarr)", "(jackett)"} {
		s = strings.TrimSuffix(s, tail)
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// UseThisCopy makes one of a tracker's copies the one that is used.
func (s *Store) UseThisCopy(ctx context.Context, id uuid.UUID) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "LOCK TABLE indexers IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		all, err := s.list(ctx, tx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(l Listed) bool { return l.ID == id })
		if i < 0 {
			return ErrNotFound
		}
		for _, l := range all {
			if l.ID == id || l.sameTracker(all[i].Indexer) {
				if _, err := tx.ExecContext(ctx, "UPDATE indexers SET preferred = ?, updated_at = ? WHERE id = ?", l.ID == id, s.now(), l.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Use is what an indexer is asked for.
type Use int

const (
	ForRSS Use = iota
	ForAutomatic
	ForInteractive
)

// For lists the indexers to ask for a library now, in order.
func (s *Store) For(ctx context.Context, lib metadata.Library, u Use) ([]Listed, error) {
	all, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(l Listed) bool {
		on := [...]bool{ForRSS: l.Settings.RSS, ForAutomatic: l.Settings.Automatic, ForInteractive: l.Settings.Interactive}
		return l.Status != Healthy || !on[u] || !slices.Contains(l.libraries, lib)
	}), nil
}

// takeRequest counts a request that is about to be made, or returns a *NotNow.
func (s *Store) takeRequest(ctx context.Context, id uuid.UUID) error {
	return s.take(ctx, id, "requests", func(ix *Indexer, u usage, now time.Time) error {
		if n := ix.notNow(u.Requests, now); n != nil {
			return n
		}
		return nil
	})
}

// TakeGrab counts a download that is about to be made, or returns a *NotNow.
func (s *Store) TakeGrab(ctx context.Context, id uuid.UUID) error {
	return s.take(ctx, id, "grabs", func(ix *Indexer, u usage, now time.Time) error {
		limit := ix.Settings.GrabLimit
		switch {
		case ix.GrabsAt != nil && now.Before(*ix.GrabsAt):
			return &NotNow{Name: ix.Name, Status: LimitHit, Reason: "the indexer allows no more downloads for now", Until: ix.GrabsAt}
		case limit > 0 && u.Grabs >= limit:
			return &NotNow{Name: ix.Name, Status: LimitHit, Reason: fmt.Sprintf("%d of the %d downloads a day you allow are used", u.Grabs, limit)}
		}
		return nil
	})
}

func (s *Store) take(ctx context.Context, id uuid.UUID, column string, allow func(*Indexer, usage, time.Time) error) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var ix Indexer
		if err := tx.NewSelect().Model(&ix).Where("id = ?", id).For("UPDATE").Scan(ctx); err != nil {
			return notFound(err)
		}
		now := s.now()
		u, err := used(ctx, tx, now, id)
		if err != nil {
			return err
		}
		if err := allow(&ix, u[id], now); err != nil {
			return err
		}
		_, err = tx.NewRaw(`INSERT INTO indexer_usage AS u (indexer_id, hour, ?0) VALUES (?1, ?2, 1)
			ON CONFLICT (indexer_id, hour) DO UPDATE SET ?0 = u.?0 + 1`, bun.Ident(column), id, now.UTC().Truncate(time.Hour)).Exec(ctx)
		return err
	})
}

// waits are how long an indexer is left alone after 1, 2, 3… failures.
var waits = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour}

const (
	limitWait = time.Hour // when the indexer doesn't say how long
	keyWait   = 24 * time.Hour
)

func (ix *Indexer) clearFailure() {
	ix.Failures, ix.FailKind, ix.FailReason, ix.RetryAt = 0, "", "", nil
}

func (ix *Indexer) fail(k Kind, reason string, wait time.Duration, now time.Time) {
	if ix.FailKind != k {
		ix.Failures = 0
	}
	ix.Failures++
	ix.FailKind, ix.FailReason = k, reason
	if wait <= 0 {
		switch k {
		case KeyRefused:
			wait = keyWait
		case LimitReached:
			wait = limitWait
		default:
			wait = waits[min(ix.Failures, len(waits))-1]
		}
	}
	at := now.Add(wait)
	ix.RetryAt = &at
}

// failed records a call that failed. One the indexer answered but can't serve
// says nothing about its health.
func (s *Store) failed(ctx context.Context, id uuid.UUID, e *Error) error {
	if e.Kind == Refused {
		return nil
	}
	return s.locked(ctx, id, func(_ bun.Tx, ix *Indexer) error {
		ix.fail(e.Kind, e.Reason, e.RetryAfter, s.now())
		return nil
	})
}

// answered records a call that worked, and the limits that came with it.
func (s *Store) answered(ctx context.Context, id uuid.UUID, l Limits) error {
	return s.locked(ctx, id, func(_ bun.Tx, ix *Indexer) error {
		now := s.now()
		ix.clearFailure()
		ix.GrabsAt = nil
		// Room comes back a day after the oldest request that counts.
		wait := func(oldest time.Time) time.Duration {
			if d := oldest.Add(24 * time.Hour).Sub(now); !oldest.IsZero() && d > 0 && d <= 24*time.Hour {
				return d
			}
			return limitWait
		}
		if l.APIMax > 0 && l.APIUsed >= l.APIMax {
			ix.fail(LimitReached, fmt.Sprintf("the indexer's %d requests a day are used", l.APIMax), wait(l.OldestAPI), now)
		}
		if l.GrabsMax > 0 && l.GrabsUsed >= l.GrabsMax {
			at := now.Add(wait(l.OldestGrab))
			ix.GrabsAt = &at
		}
		return nil
	})
}

func (s *Store) setCaps(ctx context.Context, id uuid.UUID, c Caps) error {
	return s.locked(ctx, id, func(_ bun.Tx, ix *Indexer) error { ix.Caps = &c; return nil })
}

// Service asks indexers and keeps to what the Store says of them.
type Service struct {
	store  *Store
	client *Client
	log    *slog.Logger
}

// NewService returns a Service. A nil log discards.
func NewService(s *Store, c *Client, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{store: s, client: c, log: log}
}

// Store is where the service keeps its indexers.
func (s *Service) Store() *Store { return s.store }

// Test asks a feed what it can do and for its newest release, without
// recording anything: the user wants to know now, saved or not.
func (s *Service) Test(ctx context.Context, f Feed) (Caps, error) {
	c, err := s.client.Caps(ctx, f)
	if err != nil {
		return Caps{}, err
	}
	// Many answer caps without a key, so only a search tests it.
	if _, err := s.client.Search(ctx, f, Query{Mode: ModeSearch, Limit: 1}); err != nil {
		return Caps{}, err
	}
	return c, nil
}

// Search asks one indexer for a page. It returns a *NotNow without asking when
// the indexer is to be left alone, and an *Error when it fails.
func (s *Service) Search(ctx context.Context, id uuid.UUID, q Query) (Page, error) {
	return call(ctx, s, id, func(f Feed) (Page, Limits, error) {
		p, err := s.client.Search(ctx, f, q)
		return p, p.Limits, err
	})
}

// ReadCaps asks an indexer what it can do, and keeps the answer.
func (s *Service) ReadCaps(ctx context.Context, id uuid.UUID) (Caps, error) {
	c, err := call(ctx, s, id, func(f Feed) (Caps, Limits, error) {
		c, err := s.client.Caps(ctx, f)
		return c, Limits{}, err
	})
	if err != nil {
		return Caps{}, err
	}
	return c, s.store.setCaps(ctx, id, c)
}

func call[T any](ctx context.Context, s *Service, id uuid.UUID, ask func(Feed) (T, Limits, error)) (T, error) {
	var none T
	f, err := s.store.Feed(ctx, id)
	if err != nil {
		return none, err
	}
	if err := s.store.takeRequest(ctx, id); err != nil {
		return none, err
	}
	v, limits, err := ask(f)
	var e *Error
	switch {
	case errors.As(err, &e):
		s.log.Info("indexer call failed", "indexer", f.Name, "kind", e.Kind, "reason", e.Reason)
		return none, errors.Join(err, s.store.failed(ctx, id, e))
	case err != nil: // stopped by us, not the indexer
		return none, err
	}
	return v, s.store.answered(ctx, id, limits)
}

// InputError explains an input problem that the owner can correct.
type InputError struct{ Reason string }

func (r *InputError) Error() string { return r.Reason }
func refuse(format string, args ...any) error {
	return &InputError{Reason: fmt.Sprintf(format, args...)}
}
