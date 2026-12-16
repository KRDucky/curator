// Package mappings keeps the anime ID mapping lists (Anime-Lists and Fribb,
// parsed by package animelists) in the database and serves them from an
// in-memory index (BUILD-PLAN milestone 3, task 7).
//
// The database is the state: table mapping_lists holds each list's last good
// download (raw body, ETag, checksum, entry count) and
// anime_mapping_overrides the hand-made corrections. The index is a derived
// cache of those rows, rebuilt at startup and after each download, so
// keeping it in memory breaks no rule. A daily job downloads the lists with
// their ETags and refuses a download that doesn't parse or has under half
// the previous entries, keeping the previous copy.
//
// It's its own package because animelists imports metadata, and the
// metadata Service sees it only through the metadata.AnimeIDs interface.
package mappings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

// JobDownload downloads both lists; it runs daily and schedules itself.
const JobDownload = "metadata.mapping_lists.download"

// List names, as stored in mapping_lists.name.
const (
	AnimeLists = "anime-lists"
	Fribb      = "fribb"
)

// lists says where each list lives, in the order they're downloaded.
var lists = []struct{ name, path string }{
	{AnimeLists, animelists.AnimeListsPath},
	{Fribb, animelists.FribbPath},
}

// Fetcher downloads a list; *animelists.Client satisfies it.
type Fetcher interface {
	Fetch(ctx context.Context, path, etag string) (animelists.Download, error)
}

// Mappings serves the current index. Safe for concurrent use.
type Mappings struct {
	db    *bun.DB
	fetch Fetcher
	log   *slog.Logger
	now   func() time.Time

	// load serialises rebuilds, so an older rebuild can't replace a newer.
	load sync.Mutex

	mu     sync.RWMutex
	ix     *animelists.Index // nil until a list is stored
	reason string            // why lookups find nothing, when ix is nil
	notes  []string          // problems found building the index
	// unparsable names stored lists whose body no longer parses (found by
	// Load from the stored rows). Their ETag isn't sent, so the next
	// download fetches the whole list instead of a 304 forever.
	unparsable map[string]bool
}

// Config builds Mappings.
type Config struct {
	DB    *db.DB  // required
	Fetch Fetcher // required for the download job
	Log   *slog.Logger
	Now   func() time.Time
}

// noLists is the reason given before the first download.
const noLists = "the anime ID lists haven't been downloaded yet (job " + JobDownload + " runs daily; the first run is shortly after Curator starts)"

// New returns Mappings with an empty index; call Load to read the stored
// lists.
func New(cfg Config) *Mappings {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Mappings{db: cfg.DB.Bun, fetch: cfg.Fetch, log: cfg.Log.With("component", "mappings"), now: cfg.Now, reason: noLists}
}

// listRow is one row of mapping_lists.
type listRow struct {
	bun.BaseModel `bun:"table:mapping_lists"`
	Name          string    `bun:"name,pk"`
	ETag          *string   `bun:"etag"`
	SHA256        string    `bun:"sha256"`
	Body          []byte    `bun:"body"`
	Entries       int       `bun:"entries"`
	FetchedAt     time.Time `bun:"fetched_at"`
	CheckedAt     time.Time `bun:"checked_at"`
}

// parsed is one list's entries.
type parsed struct {
	anidb []animelists.AniDBEntry
	fribb []animelists.FribbEntry
}

func (p parsed) len() int { return len(p.anidb) + len(p.fribb) }

func parse(name string, body []byte) (parsed, error) {
	var p parsed
	var err error
	switch name {
	case AnimeLists:
		p.anidb, err = animelists.ParseAnimeLists(bytes.NewReader(body))
	case Fribb:
		p.fribb, err = animelists.ParseFribb(bytes.NewReader(body))
	default:
		err = fmt.Errorf("unknown list %q", name)
	}
	return p, err
}

// Load rebuilds the index from the stored lists and overrides. A stored
// list that no longer parses (a newer Curator's stricter parser, say) is
// left out with a note, and its next download ignores the stored ETag. An
// override row that can't be read, or that Apply refuses, is left out
// alone with a note; the others still apply. Only a database error fails
// Load.
func (m *Mappings) Load(ctx context.Context) error {
	m.load.Lock()
	defer m.load.Unlock()
	var rows []listRow
	if err := m.db.NewSelect().Model(&rows).Order("name").Scan(ctx); err != nil {
		return fmt.Errorf("read mapping lists: %w", err)
	}
	ovs, notes, err := readOverrides(ctx, m.db)
	if err != nil {
		return err
	}
	var all parsed
	unparsable := map[string]bool{}
	var listNotes []string
	for _, r := range rows {
		p, err := parse(r.Name, r.Body)
		if err != nil {
			unparsable[r.Name] = true
			listNotes = append(listNotes, fmt.Sprintf("stored %s list left out: %v; the next download fetches it whole", r.Name, err))
			continue
		}
		all.anidb = append(all.anidb, p.anidb...)
		all.fribb = append(all.fribb, p.fribb...)
	}
	notes = append(listNotes, notes...)
	var ix *animelists.Index
	reason := ""
	if all.len() == 0 {
		reason = noLists
		if len(listNotes) > 0 {
			reason = "no usable anime ID list: " + strings.Join(listNotes, "; ")
		}
	} else {
		ix = animelists.NewIndex(all.anidb, all.fribb)
		for _, rf := range ix.Apply(overrideList(ovs)) {
			notes = append(notes, fmt.Sprintf("hand-made override %s (%s) not applied: %s", ovs[rf.N].ID, rf.Key, rf.Reason))
		}
	}
	m.mu.Lock()
	m.ix, m.reason, m.notes, m.unparsable = ix, reason, notes, unparsable
	m.mu.Unlock()
	for _, n := range notes {
		m.log.Warn("anime ID lists", "problem", n)
	}
	if ix != nil {
		m.log.Info("anime ID lists loaded", "entries", ix.Len(), "overrides", len(ovs))
	}
	return nil
}

// Index returns the current index, or nil and why there is none.
func (m *Mappings) Index() (*animelists.Index, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ix, m.reason
}

// Notes are problems found when the index was last built.
func (m *Mappings) Notes() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.notes)
}

// Lookup finds the anime entries linked to id (animelists.Index.Lookup).
// With no lists stored it returns nothing and says why.
func (m *Mappings) Lookup(kind metadata.Kind, id metadata.ID) ([]animelists.Match, string) {
	ix, reason := m.Index()
	if ix == nil {
		return nil, reason
	}
	return ix.Lookup(kind, id), ""
}

// OtherIDs implements metadata.AnimeIDs: the IDs the lists link to id.
//
// For a series, every matched entry adds its AniDB, AniList, MAL and Kitsu
// IDs (a series holds one per season or cour) and its TVDB and TMDB series.
// For a movie, entries add those anime IDs, the TMDB film and the IMDb ID
// when the entry names exactly one film. A series' IMDb ID is left to the
// providers: the lists' IMDb IDs are mostly films'. note says why nothing
// matched, or names the overrides that applied.
func (m *Mappings) OtherIDs(kind metadata.Kind, id metadata.ID) ([]metadata.ID, string) {
	matches, reason := m.Lookup(kind, id)
	if reason != "" {
		return nil, reason
	}
	if len(matches) == 0 {
		return nil, ""
	}
	var out []metadata.ID
	var overrides []string
	add := func(id metadata.ID) {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	for _, mt := range matches {
		if mt.Override != "" && !slices.Contains(overrides, mt.Override) {
			overrides = append(overrides, mt.Override)
		}
		var imdb []metadata.ID
		for _, x := range mt.IDs {
			switch x.Provider {
			case metadata.AniDB, metadata.AniList, metadata.MAL, metadata.Kitsu:
				add(x)
			case metadata.TVDB, metadata.TMDB:
				if kind == metadata.Series {
					add(x)
				}
			case metadata.IMDb:
				imdb = append(imdb, x)
			}
		}
		if kind == metadata.Movie && len(mt.TMDBMovies) == 1 {
			add(mt.TMDBMovies[0])
			if len(imdb) == 1 {
				add(imdb[0])
			}
		}
	}
	note := ""
	if len(overrides) > 0 {
		note = "hand-made override applied: " + strings.Join(overrides, "; ")
	}
	return out, note
}

// Status is one stored list, for the System screen.
type Status struct {
	Name      string
	Entries   int
	SHA256    string
	FetchedAt time.Time
	CheckedAt time.Time
}

// Lists returns the stored lists without their bodies.
func (m *Mappings) Lists(ctx context.Context) ([]Status, error) {
	var rows []listRow
	if err := m.db.NewSelect().Model(&rows).ExcludeColumn("body").Order("name").Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]Status, len(rows))
	for i, r := range rows {
		out[i] = Status{Name: r.Name, Entries: r.Entries, SHA256: r.SHA256, FetchedAt: r.FetchedAt, CheckedAt: r.CheckedAt}
	}
	return out, nil
}

// --- Download job ---

// RegisterJobs registers the download handler with r.
func (m *Mappings) RegisterJobs(r *jobs.Runner) { r.Register(JobDownload, m.Download) }

// ScheduleJobs queues the first download unless one is queued or running:
// a minute after startup when no list is stored (so a container that
// restarts in a loop doesn't download on every start), else in ten.
func (m *Mappings) ScheduleJobs(ctx context.Context) error {
	at := m.now().Add(time.Minute)
	if ix, _ := m.Index(); ix != nil {
		at = at.Add(9 * time.Minute)
	}
	return jobs.EnsureScheduled(ctx, m.db, JobDownload, at)
}

// nextRun is a day after now at a random minute, so installs don't all
// hit GitHub at once.
func nextRun(now time.Time) time.Time {
	return now.Truncate(time.Hour).Add(24*time.Hour + time.Duration(rand.IntN(60))*time.Minute)
}

// brokenList is a download refused as broken: retrying soon won't help.
type brokenList struct{ msg string }

func (e brokenList) Error() string { return e.msg }

// Download is the JobDownload handler. For each list it sends the stored
// ETag; a 304 only moves checked_at. A new body is stored only if it parses
// and has at least half the stored copy's entries; otherwise the previous
// copy stays and the job fails saying so. The index is rebuilt if anything
// changed.
func (m *Mappings) Download(ctx context.Context, job *jobs.Job) error {
	if err := jobs.ScheduleNext(ctx, m.db, job, nextRun(m.now())); err != nil {
		return err
	}
	changed := false
	var errs []error
	permanent := true
	for _, l := range lists {
		ch, err := m.downloadOne(ctx, l.name, l.path)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			errs = append(errs, err)
			var b brokenList
			if !errors.As(err, &b) {
				permanent = false
			}
		}
		changed = changed || ch
	}
	if changed {
		if err := m.Load(ctx); err != nil {
			errs = append(errs, err)
			permanent = false
		}
	}
	if len(errs) == 0 {
		return nil
	}
	err := errors.Join(errs...)
	if permanent {
		// The upstream file is broken; tomorrow's run tries again.
		return jobs.Permanent(err)
	}
	return err
}

// downloadOne fetches one list and stores it if it's good.
func (m *Mappings) downloadOne(ctx context.Context, name, path string) (changed bool, err error) {
	var prev listRow
	have := true
	if err := m.db.NewSelect().Model(&prev).ExcludeColumn("body").Where("name = ?", name).Scan(ctx); db.IsNoRows(err) {
		have = false
	} else if err != nil {
		return false, err
	}
	m.mu.RLock()
	broken := m.unparsable[name]
	m.mu.RUnlock()
	etag := ""
	if have && prev.ETag != nil && !broken {
		etag = *prev.ETag
	}
	d, err := m.fetch.Fetch(ctx, path, etag)
	if err != nil {
		keep := ""
		if have {
			keep = "; the copy from " + prev.FetchedAt.UTC().Format(time.DateTime) + " stays in use"
		}
		return false, fmt.Errorf("%s list: %w%s", name, err, keep)
	}
	now := m.now()
	if d.NotModified {
		if have {
			_, err := m.db.NewUpdate().Model((*listRow)(nil)).Set("checked_at = ?", now).Where("name = ?", name).Exec(ctx)
			m.log.Info("anime ID list unchanged", "list", name)
			return false, err
		}
		// A 304 to an ETag we don't hold can't happen (none was sent);
		// treat it as a failure rather than trust it.
		return false, fmt.Errorf("%s list: the server said unchanged, but no copy is stored", name)
	}

	sum := d.SHA256
	if sum == "" {
		h := sha256.Sum256(d.Body)
		sum = hex.EncodeToString(h[:])
	}
	p, err := parse(name, d.Body)
	if err != nil {
		return false, m.refuse(name, have, prev, fmt.Sprintf("the download (%d bytes, sha256 %s) doesn't parse: %v", len(d.Body), sum, err))
	}
	n := p.len()
	// A stored copy that doesn't parse protects nothing: any good
	// download replaces it.
	if have && !broken && n*2 < prev.Entries {
		return false, m.refuse(name, have, prev, fmt.Sprintf("the download (sha256 %s) has %d entries, under half of the %d stored; it looks truncated or broken", sum, n, prev.Entries))
	}
	r := listRow{Name: name, SHA256: sum, Body: d.Body, Entries: n, FetchedAt: now, CheckedAt: now}
	if d.ETag != "" {
		r.ETag = &d.ETag
	}
	_, err = m.db.NewInsert().Model(&r).
		On("CONFLICT (name) DO UPDATE").
		Set("etag = EXCLUDED.etag").Set("sha256 = EXCLUDED.sha256").Set("body = EXCLUDED.body").
		Set("entries = EXCLUDED.entries").Set("fetched_at = EXCLUDED.fetched_at").Set("checked_at = EXCLUDED.checked_at").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("store %s list: %w", name, err)
	}
	m.log.Info("anime ID list downloaded", "list", name, "bytes", len(d.Body), "sha256", sum, "entries", n, "previous_entries", prev.Entries)
	return true, nil
}

func (m *Mappings) refuse(name string, have bool, prev listRow, why string) error {
	keep := "; no copy is stored yet, so anime titles get no mapping-list IDs until a good download"
	if have {
		keep = fmt.Sprintf("; kept the copy from %s (%d entries)", prev.FetchedAt.UTC().Format(time.DateTime), prev.Entries)
	}
	m.log.Error("anime ID list refused", "list", name, "reason", why)
	return brokenList{fmt.Sprintf("%s list: %s%s", name, why, keep)}
}

// --- Overrides ---

// overrideRow is one row of anime_mapping_overrides.
type overrideRow struct {
	bun.BaseModel `bun:"table:anime_mapping_overrides"`
	ID            uuid.UUID       `bun:"id,pk,type:uuid"`
	KeyProvider   string          `bun:"key_provider"`
	KeyID         string          `bun:"key_id"`
	SetIDs        json.RawMessage `bun:"set_ids,type:jsonb"`
	Unlink        json.RawMessage `bun:"unlink,type:jsonb"`
	TMDBMovies    json.RawMessage `bun:"tmdb_movies,type:jsonb,nullzero"`
	TVDBPlacement json.RawMessage `bun:"tvdb_placement,type:jsonb,nullzero"`
	TMDBPlacement json.RawMessage `bun:"tmdb_placement,type:jsonb,nullzero"`
	Mappings      json.RawMessage `bun:"mappings,type:jsonb,nullzero"`
	Reason        string          `bun:"reason"`
	Note          string          `bun:"note"`
	CreatedAt     time.Time       `bun:"created_at,nullzero,default:now()"`
}

// Stored is a stored override.
type Stored struct {
	ID        uuid.UUID
	Override  animelists.Override
	Note      string
	CreatedAt time.Time
}

// JSON shapes of the jsonb columns (documented in migration 00004).
type (
	jsonID struct {
		Provider metadata.Provider `json:"provider"`
		ID       string            `json:"id"`
	}
	jsonPlacement struct {
		Season   int  `json:"season"`
		Absolute bool `json:"absolute"`
		Offset   int  `json:"offset"`
	}
	jsonMapping struct {
		AniDBSeason int            `json:"anidb_season"`
		TVDBSeason  *jsonSeason    `json:"tvdb_season,omitempty"`
		TMDBSeason  *jsonSeason    `json:"tmdb_season,omitempty"`
		Start       int            `json:"start,omitempty"`
		End         int            `json:"end,omitempty"`
		Offset      int            `json:"offset,omitempty"`
		Range       bool           `json:"range,omitempty"`
		Episodes    []jsonEpisodes `json:"episodes,omitempty"`
	}
	jsonSeason struct {
		Number   int  `json:"number"`
		Absolute bool `json:"absolute,omitempty"`
	}
	jsonEpisodes struct {
		AniDB   int   `json:"anidb"`
		Targets []int `json:"targets"`
	}
)

func toJSONIDs(ids []metadata.ID) []jsonID {
	out := make([]jsonID, len(ids))
	for i, id := range ids {
		out[i] = jsonID{id.Provider, id.Value}
	}
	return out
}

func fromJSONIDs(in []jsonID) []metadata.ID {
	out := make([]metadata.ID, len(in))
	for i, id := range in {
		out[i] = metadata.ID{Provider: id.Provider, Value: id.ID}
	}
	return out
}

func toPlacement(p *animelists.Placement) *jsonPlacement {
	if p == nil {
		return nil
	}
	return &jsonPlacement{Season: p.Season.Number, Absolute: p.Season.Absolute, Offset: p.Offset}
}

func fromPlacement(p *jsonPlacement) *animelists.Placement {
	if p == nil {
		return nil
	}
	s := animelists.Season{Number: p.Season, Absolute: p.Absolute, Set: true}
	if p.Absolute {
		s.Number = animelists.AbsoluteSeason
	}
	return &animelists.Placement{Season: s, Offset: p.Offset}
}

func toSeason(s animelists.Season) *jsonSeason {
	if !s.Set {
		return nil
	}
	return &jsonSeason{Number: s.Number, Absolute: s.Absolute}
}

func fromSeason(s *jsonSeason) animelists.Season {
	if s == nil {
		return animelists.Season{}
	}
	out := animelists.Season{Number: s.Number, Absolute: s.Absolute, Set: true}
	if s.Absolute {
		out.Number = animelists.AbsoluteSeason
	}
	return out
}

func toMappings(ms []animelists.Mapping) []jsonMapping {
	if ms == nil {
		return nil
	}
	out := make([]jsonMapping, len(ms))
	for i, m := range ms {
		j := jsonMapping{AniDBSeason: m.AniDBSeason, TVDBSeason: toSeason(m.TVDBSeason), TMDBSeason: toSeason(m.TMDBSeason),
			Range: m.Range, Start: m.Start, End: m.End, Offset: m.Offset}
		for _, e := range m.Episodes {
			j.Episodes = append(j.Episodes, jsonEpisodes{AniDB: e.AniDB, Targets: e.Targets})
		}
		out[i] = j
	}
	return out
}

func fromMappings(in []jsonMapping) []animelists.Mapping {
	out := make([]animelists.Mapping, len(in))
	for i, j := range in {
		m := animelists.Mapping{AniDBSeason: j.AniDBSeason, TVDBSeason: fromSeason(j.TVDBSeason), TMDBSeason: fromSeason(j.TMDBSeason),
			Range: j.Range, Start: j.Start, End: j.End, Offset: j.Offset}
		for _, e := range j.Episodes {
			m.Episodes = append(m.Episodes, animelists.EpisodeMap{AniDB: e.AniDB, Targets: e.Targets})
		}
		out[i] = m
	}
	return out
}

func marshal(v any) json.RawMessage {
	b, _ := json.Marshal(v) // plain structs; can't fail
	return b
}

func (r overrideRow) override() (animelists.Override, error) {
	o := animelists.Override{Key: metadata.ID{Provider: metadata.Provider(r.KeyProvider), Value: r.KeyID}, Reason: r.Reason}
	var set []jsonID
	var unlink []metadata.Provider
	if err := json.Unmarshal(r.SetIDs, &set); err != nil {
		return o, err
	}
	if err := json.Unmarshal(r.Unlink, &unlink); err != nil {
		return o, err
	}
	o.Set, o.Unlink = fromJSONIDs(set), unlink
	if len(r.TMDBMovies) > 0 {
		var films []string
		if err := json.Unmarshal(r.TMDBMovies, &films); err != nil {
			return o, err
		}
		o.TMDBMovies = make([]metadata.ID, len(films))
		for i, f := range films {
			o.TMDBMovies[i] = metadata.ID{Provider: metadata.TMDB, Value: f}
		}
	}
	for _, p := range []struct {
		raw json.RawMessage
		dst **animelists.Placement
	}{{r.TVDBPlacement, &o.TVDB}, {r.TMDBPlacement, &o.TMDB}} {
		if len(p.raw) == 0 {
			continue
		}
		var jp jsonPlacement
		if err := json.Unmarshal(p.raw, &jp); err != nil {
			return o, err
		}
		*p.dst = fromPlacement(&jp)
	}
	if len(r.Mappings) > 0 {
		var jm []jsonMapping
		if err := json.Unmarshal(r.Mappings, &jm); err != nil {
			return o, err
		}
		o.Mappings = fromMappings(jm)
	}
	return o, nil
}

func overrideList(s []Stored) []animelists.Override {
	out := make([]animelists.Override, len(s))
	for i, o := range s {
		out[i] = o.Override
	}
	return out
}

// readOverrides reads every override in the order they apply. A row that
// can't be read is left out, with a note saying which and why.
func readOverrides(ctx context.Context, idb bun.IDB) ([]Stored, []string, error) {
	var rows []overrideRow
	if err := idb.NewSelect().Model(&rows).Order("created_at", "id").Scan(ctx); err != nil {
		return nil, nil, fmt.Errorf("read anime mapping overrides: %w", err)
	}
	out := make([]Stored, 0, len(rows))
	var notes []string
	for _, r := range rows {
		o, err := r.override()
		if err != nil {
			notes = append(notes, fmt.Sprintf("hand-made override %s (%s:%s) left out: it can't be read: %v", r.ID, r.KeyProvider, r.KeyID, err))
			continue
		}
		out = append(out, Stored{ID: r.ID, Override: o, Note: r.Note, CreatedAt: r.CreatedAt})
	}
	return out, notes, nil
}

// Overrides returns the stored overrides in the order they apply. Rows
// that can't be read are left out (Notes says which).
func (m *Mappings) Overrides(ctx context.Context) ([]Stored, error) {
	out, _, err := readOverrides(ctx, m.db)
	return out, err
}

// overrideLock serialises AddOverride across Curator processes.
const overrideLock = 0x63757261746f7202 // "curator" + 2

// AddOverride checks o and stores it, then rebuilds the index. The check
// and the insert run in one transaction under an advisory lock, so
// concurrent adds are checked against each other. An override that sets
// an ID another entry holds takes it from that entry. note is for the
// admin (where the fix came from).
func (m *Mappings) AddOverride(ctx context.Context, o animelists.Override, note string) (uuid.UUID, error) {
	if len(note) > 4096 {
		return uuid.Nil, errors.New("the note is longer than 4096 characters")
	}
	if err := o.Check(); err != nil {
		return uuid.Nil, err
	}
	r := overrideRow{
		KeyProvider: string(o.Key.Provider), KeyID: o.Key.Value,
		SetIDs: marshal(toJSONIDs(o.Set)), Unlink: marshal(nonNil(o.Unlink)),
		Reason: strings.TrimSpace(o.Reason), Note: strings.TrimSpace(note),
	}
	if o.TMDBMovies != nil {
		films := make([]string, len(o.TMDBMovies))
		for i, f := range o.TMDBMovies {
			films[i] = f.Value
		}
		r.TMDBMovies = marshal(films)
	}
	if o.TVDB != nil {
		r.TVDBPlacement = marshal(toPlacement(o.TVDB))
	}
	if o.TMDB != nil {
		r.TMDBPlacement = marshal(toPlacement(o.TMDB))
	}
	if o.Mappings != nil {
		r.Mappings = marshal(toMappings(o.Mappings))
	}
	err := m.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", int64(overrideLock)); err != nil {
			return err
		}
		existing, _, err := readOverrides(ctx, tx)
		if err != nil {
			return err
		}
		// Check it on top of what's stored, without touching the index.
		ix, _ := m.Index()
		if ix == nil {
			ix = animelists.NewIndex(nil, nil)
		}
		all := append(overrideList(existing), o)
		for _, rf := range ix.Check(all) {
			if rf.N == len(all)-1 {
				return rf
			}
		}
		// Taken under the lock, so overrides apply in the order stored.
		r.ID = db.NewID()
		if err := tx.NewRaw("SELECT clock_timestamp()").Scan(ctx, &r.CreatedAt); err != nil {
			return err
		}
		if _, err := tx.NewInsert().Model(&r).Exec(ctx); err != nil {
			return fmt.Errorf("store anime mapping override: %w", err)
		}
		return nil
	})
	if err != nil {
		return uuid.Nil, err
	}
	return r.ID, m.Load(ctx)
}

// DeleteOverride removes an override and rebuilds the index.
func (m *Mappings) DeleteOverride(ctx context.Context, id uuid.UUID) error {
	res, err := m.db.NewDelete().Model((*overrideRow)(nil)).Where("id = ?", id).Exec(ctx)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("anime mapping override %s: %w", id, sql.ErrNoRows)
	}
	return m.Load(ctx)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
