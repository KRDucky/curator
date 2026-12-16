// Package metadata finds titles at the metadata providers, gives each one
// Curator's own ID with every provider ID it maps to, and caches provider
// answers in the database (DESIGN.md "Metadata providers").
//
// Titles are identified by provider IDs, never by path or name (CLAUDE.md).
// Two items turn out to be one title when they share an ID; Resolve then
// folds the newer into the older and records why. A merge that would give a
// title two IDs from a provider that has one per title (two TMDB IDs, say)
// is a mapping error: it's refused with the reason, for the user to settle.
package metadata

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
)

// Kind is what a title is.
type Kind string

const (
	Series Kind = "series"
	Movie  Kind = "movie"
)

func (k Kind) valid() bool { return k == Series || k == Movie }

// Provider names a metadata source whose IDs Curator stores.
type Provider string

const (
	TMDB    Provider = "tmdb"
	TVDB    Provider = "tvdb"
	IMDb    Provider = "imdb"
	AniList Provider = "anilist"
	AniDB   Provider = "anidb"
	MAL     Provider = "mal"
	Kitsu   Provider = "kitsu"
	TVMaze  Provider = "tvmaze"
	Trakt   Provider = "trakt"
)

var providers = []Provider{TMDB, TVDB, IMDb, AniList, AniDB, MAL, Kitsu, TVMaze, Trakt}

func (p Provider) valid() bool { return slices.Contains(providers, p) }

// manyPerSeries reports providers that split one series into several
// entries: anime databases list each season or cour separately, so a series
// holds several of their IDs. Every other provider has one ID per title.
func (p Provider) manyPerSeries() bool {
	switch p {
	case AniList, AniDB, MAL, Kitsu:
		return true
	}
	return false
}

// single reports whether a title of kind k holds at most one ID from p.
func single(p Provider, k Kind) bool { return k == Movie || !p.manyPerSeries() }

// ID is one provider's ID for a title.
type ID struct {
	Provider Provider
	Value    string
}

func (id ID) String() string { return string(id.Provider) + ":" + id.Value }

func (id ID) check() error {
	if !id.Provider.valid() {
		return fmt.Errorf("unknown provider %q", id.Provider)
	}
	if id.Value == "" || len(id.Value) > 64 || strings.ContainsFunc(id.Value, func(r rune) bool { return r < 0x21 || r == 0x7f }) {
		return fmt.Errorf("%s ID %q isn't a valid ID", id.Provider, id.Value)
	}
	return nil
}

// Item is a title with all the provider IDs Curator knows for it.
type Item struct {
	ID   uuid.UUID
	Kind Kind
	IDs  []ID
}

// Has reports whether the item holds the provider ID.
func (it Item) Has(id ID) bool { return slices.Contains(it.IDs, id) }

// Get returns the item's ID from p, if it has exactly one. Use IDs for
// providers that hold several per series.
func (it Item) Get(p Provider) (string, bool) {
	var v string
	n := 0
	for _, id := range it.IDs {
		if id.Provider == p {
			v = id.Value
			n++
		}
	}
	return v, n == 1
}

// ConflictError means the IDs belong to titles that can't be merged.
type ConflictError struct {
	Kind   Kind
	Reason string
}

func (e *ConflictError) Error() string { return fmt.Sprintf("%s IDs disagree: %s", e.Kind, e.Reason) }

// ErrUnknownItem means no item has that ID.
var ErrUnknownItem = errors.New("no such title")

// Store reads and writes metadata tables.
type Store struct {
	db *bun.DB
}

// NewStore returns a store on d.
func NewStore(d *db.DB) *Store { return &Store{db: d.Bun} }

type itemRow struct {
	bun.BaseModel `bun:"table:metadata_items"`
	ID            uuid.UUID `bun:"id,pk,type:uuid"`
	Kind          string    `bun:"kind"`
}

type idRow struct {
	bun.BaseModel `bun:"table:metadata_ids"`
	Provider      string    `bun:"provider,pk"`
	Kind          string    `bun:"kind,pk"`
	ProviderID    string    `bun:"provider_id,pk"`
	ItemID        uuid.UUID `bun:"item_id,type:uuid"`
	Source        string    `bun:"source"`
}

// resolveLock serialises Resolve, so two lookups finding the same new title
// at once don't both create it. Resolve is quick and rare enough that one
// lock for all of it is simpler than locking IDs that don't exist yet.
const resolveLock = 0x63757261746f7201 // "curator" + 1

// Resolve returns the item holding ids, creating it if none does, adding any
// IDs it lacks, and merging items that turn out to be the same title.
// source says where the IDs came from ("tmdb", "anime-lists", "manual").
func (s *Store) Resolve(ctx context.Context, kind Kind, ids []ID, source string) (Item, error) {
	if !kind.valid() {
		return Item{}, fmt.Errorf("unknown kind %q", kind)
	}
	if source == "" {
		return Item{}, errors.New("resolve: source is required")
	}
	ids = dedupe(ids)
	if len(ids) == 0 {
		return Item{}, errors.New("resolve: no IDs given")
	}
	for _, id := range ids {
		if err := id.check(); err != nil {
			return Item{}, err
		}
	}
	if err := checkSingles(kind, ids, nil); err != nil {
		return Item{}, err
	}

	var out Item
	err := s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", int64(resolveLock)); err != nil {
			return err
		}
		owners, err := owners(ctx, tx, kind, ids)
		if err != nil {
			return err
		}

		var keep uuid.UUID
		switch len(owners) {
		case 0:
			keep = db.NewID()
			if _, err := tx.NewInsert().Model(&itemRow{ID: keep, Kind: string(kind)}).Exec(ctx); err != nil {
				return err
			}
		case 1:
			keep = owners[0]
		default:
			keep, err = s.merge(ctx, tx, kind, owners, ids)
			if err != nil {
				return err
			}
		}

		have, err := itemIDs(ctx, tx, keep)
		if err != nil {
			return err
		}
		if err := checkSingles(kind, ids, have); err != nil {
			return err
		}
		for _, id := range ids {
			if slices.Contains(have, id) {
				continue
			}
			r := idRow{Provider: string(id.Provider), Kind: string(kind), ProviderID: id.Value, ItemID: keep, Source: source}
			if _, err := tx.NewInsert().Model(&r).Exec(ctx); err != nil {
				return err
			}
		}
		if _, err := tx.NewUpdate().Table("metadata_items").Set("updated_at = now()").Where("id = ?", keep).Exec(ctx); err != nil {
			return err
		}
		all, err := itemIDs(ctx, tx, keep)
		if err != nil {
			return err
		}
		out = Item{ID: keep, Kind: kind, IDs: all}
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	return out, nil
}

// merge folds every owner into the oldest one (UUIDv7 sorts by creation),
// moving their IDs and recording why, unless that would break a one-ID rule.
func (s *Store) merge(ctx context.Context, tx bun.Tx, kind Kind, owners []uuid.UUID, ids []ID) (uuid.UUID, error) {
	slices.SortFunc(owners, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	keep := owners[0]

	var all []ID
	for _, o := range owners {
		got, err := itemIDs(ctx, tx, o)
		if err != nil {
			return uuid.Nil, err
		}
		all = append(all, got...)
	}
	if err := checkSingles(kind, all, nil); err != nil {
		return uuid.Nil, err
	}

	for _, o := range owners[1:] {
		reason := "same title: shares " + sharedIDs(ctx, tx, o, ids)
		if _, err := tx.NewUpdate().Table("metadata_ids").Set("item_id = ?", keep).Where("item_id = ?", o).Exec(ctx); err != nil {
			return uuid.Nil, err
		}
		// Earlier merges into o now point at keep.
		if _, err := tx.NewUpdate().Table("metadata_merges").Set("into_id = ?", keep).Where("into_id = ?", o).Exec(ctx); err != nil {
			return uuid.Nil, err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO metadata_merges (from_id, into_id, reason) VALUES (?, ?, ?)", o, keep, reason); err != nil {
			return uuid.Nil, err
		}
		if _, err := tx.NewDelete().Table("metadata_items").Where("id = ?", o).Exec(ctx); err != nil {
			return uuid.Nil, err
		}
	}
	return keep, nil
}

// sharedIDs names the given IDs that item o held, for the merge reason.
func sharedIDs(ctx context.Context, tx bun.Tx, o uuid.UUID, ids []ID) string {
	held, err := itemIDs(ctx, tx, o)
	if err != nil {
		return "an ID"
	}
	var names []string
	for _, id := range ids {
		if slices.Contains(held, id) {
			names = append(names, id.String())
		}
	}
	if len(names) == 0 {
		return "an ID"
	}
	return strings.Join(names, ", ")
}

// checkSingles refuses a set of IDs holding two different IDs from a
// provider that has one per title. have is what the item already holds.
func checkSingles(kind Kind, ids, have []ID) error {
	seen := map[Provider]string{}
	for _, id := range slices.Concat(have, ids) {
		if !single(id.Provider, kind) {
			continue
		}
		if prev, ok := seen[id.Provider]; ok && prev != id.Value {
			return &ConflictError{Kind: kind, Reason: fmt.Sprintf("one title would have two %s IDs (%s and %s); the provider data or a mapping list is wrong, or they're different titles", id.Provider, prev, id.Value)}
		}
		seen[id.Provider] = id.Value
	}
	return nil
}

func owners(ctx context.Context, idb bun.IDB, kind Kind, ids []ID) ([]uuid.UUID, error) {
	var out []uuid.UUID
	q := idb.NewSelect().Table("metadata_ids").ColumnExpr("DISTINCT item_id").Where("kind = ?", string(kind))
	q = q.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
		for _, id := range ids {
			q = q.WhereOr("(provider = ? AND provider_id = ?)", string(id.Provider), id.Value)
		}
		return q
	})
	if err := q.Scan(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func itemIDs(ctx context.Context, idb bun.IDB, item uuid.UUID) ([]ID, error) {
	var rows []idRow
	if err := idb.NewSelect().Model(&rows).Where("item_id = ?", item).Order("provider", "provider_id").Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]ID, len(rows))
	for i, r := range rows {
		out[i] = ID{Provider: Provider(r.Provider), Value: r.ProviderID}
	}
	return out, nil
}

func dedupe(ids []ID) []ID {
	out := make([]ID, 0, len(ids))
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// Find returns the item holding a provider ID.
func (s *Store) Find(ctx context.Context, kind Kind, id ID) (Item, error) {
	if err := id.check(); err != nil {
		return Item{}, err
	}
	var item uuid.UUID
	err := s.db.NewSelect().Table("metadata_ids").Column("item_id").
		Where("provider = ? AND kind = ? AND provider_id = ?", string(id.Provider), string(kind), id.Value).
		Scan(ctx, &item)
	if db.IsNoRows(err) {
		return Item{}, fmt.Errorf("%s %s: %w", kind, id, ErrUnknownItem)
	}
	if err != nil {
		return Item{}, err
	}
	return s.Get(ctx, item)
}

// Get returns an item by Curator ID. An ID merged into another item resolves
// to the item it was merged into.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (Item, error) {
	var into uuid.UUID
	err := s.db.NewSelect().Table("metadata_merges").Column("into_id").Where("from_id = ?", id).Scan(ctx, &into)
	switch {
	case err == nil:
		id = into
	case !db.IsNoRows(err):
		return Item{}, err
	}
	var r itemRow
	if err := s.db.NewSelect().Model(&r).Where("id = ?", id).Scan(ctx); db.IsNoRows(err) {
		return Item{}, fmt.Errorf("%s: %w", id, ErrUnknownItem)
	} else if err != nil {
		return Item{}, err
	}
	ids, err := itemIDs(ctx, s.db, id)
	if err != nil {
		return Item{}, err
	}
	return Item{ID: r.ID, Kind: Kind(r.Kind), IDs: ids}, nil
}

// MergeReason says why an old Curator ID now resolves to another item.
func (s *Store) MergeReason(ctx context.Context, from uuid.UUID) (into uuid.UUID, reason string, err error) {
	err = s.db.NewSelect().Table("metadata_merges").Column("into_id", "reason").Where("from_id = ?", from).Scan(ctx, &into, &reason)
	if db.IsNoRows(err) {
		return uuid.Nil, "", fmt.Errorf("%s: %w", from, ErrUnknownItem)
	}
	return into, reason, err
}

// Unlink removes one provider ID from its item, for a mapping the user says
// is wrong. The item keeps its other IDs.
func (s *Store) Unlink(ctx context.Context, kind Kind, id ID) error {
	if err := id.check(); err != nil {
		return err
	}
	res, err := s.db.NewDelete().Table("metadata_ids").
		Where("provider = ? AND kind = ? AND provider_id = ?", string(id.Provider), string(kind), id.Value).Exec(ctx)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s %s: %w", kind, id, ErrUnknownItem)
	}
	return nil
}
