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
	"maps"
	"slices"
	"strings"
	"time"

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

// OnePerTitle reports whether a title of kind k has at most one ID from p, so
// that a different one means a different title. An anime provider numbers each
// season of a series apart.
func (p Provider) OnePerTitle(k Kind) bool { return single(p, k) }

// ID is one provider's ID for a title.
type ID struct {
	Provider Provider
	Value    string
}

func (id ID) String() string { return string(id.Provider) + ":" + id.Value }

func (id ID) check() error { return id.Check() }

// Check says why this can't be a provider's ID, or nil.
func (id ID) Check() error {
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
	// Notes say why IDs given to Resolve weren't stored: the user removed
	// that link, or a mapping list disagreed with the provider. Only
	// Resolve and ResolveFrom set them.
	Notes []string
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
	db         *bun.DB
	mergeHooks []MergeHook
}

// MergeHook runs inside the transaction that folds item from into item
// into, before from is deleted, so tables that point at items (such as the
// library's titles) can follow. Returning an error, such as a
// *ConflictError with the reason, stops the merge and writes nothing.
type MergeHook func(ctx context.Context, tx bun.Tx, kind Kind, from, into uuid.UUID) error

// OnMerge adds a hook run on every merge. Add hooks before the store is used.
func (s *Store) OnMerge(h MergeHook) { s.mergeHooks = append(s.mergeHooks, h) }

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
	return s.ResolveFrom(ctx, kind, IDSet{Source: source, IDs: ids})
}

// IDSet is IDs from one source, for ResolveFrom.
type IDSet struct {
	Source string
	IDs    []ID
}

// ResolveFrom is Resolve for IDs from several sources at once, in one
// transaction. The first set is the provider's own IDs; later sets (a
// mapping list's) only add to it. An ID in more than one set keeps the
// first set's source.
//
// IDs are left out, each with a note in Item.Notes, when:
//   - the user removed that ID from the item it would join (Unlink), or
//     it would bring along an item holding such an ID;
//   - a later set's ID would give the title a second ID from a provider
//     that has one per title, or the later sets give two such IDs (real
//     lists map some series to two TMDB series): every ID they give from
//     that provider is left out.
//
// A conflict among the first set's IDs (or with the items they're already
// on) is a *ConflictError, and nothing is stored.
func (s *Store) ResolveFrom(ctx context.Context, kind Kind, sets ...IDSet) (Item, error) {
	if !kind.valid() {
		return Item{}, fmt.Errorf("unknown kind %q", kind)
	}
	var cands []candidate
	sourceOf := map[ID]string{}
	for n, set := range sets {
		if set.Source == "" {
			return Item{}, errors.New("resolve: source is required")
		}
		for _, id := range set.IDs {
			if err := id.check(); err != nil {
				return Item{}, err
			}
			if _, seen := sourceOf[id]; !seen {
				sourceOf[id] = set.Source
				cands = append(cands, candidate{id: id, source: set.Source, own: n == 0})
			}
		}
	}
	if len(cands) == 0 {
		return Item{}, errors.New("resolve: no IDs given")
	}
	var own []ID
	for _, c := range cands {
		if c.own {
			own = append(own, c.id)
		}
	}
	if err := checkSingles(kind, own, nil); err != nil {
		return Item{}, err
	}

	var out Item
	err := s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", int64(resolveLock)); err != nil {
			return err
		}
		ids, items, notes, err := plan(ctx, tx, kind, cands)
		if err != nil {
			return err
		}

		var keep uuid.UUID
		switch len(items) {
		case 0:
			keep = db.NewID()
			if _, err := tx.NewInsert().Model(&itemRow{ID: keep, Kind: string(kind)}).Exec(ctx); err != nil {
				return err
			}
		case 1:
			keep = items[0]
		default:
			keep, err = s.merge(ctx, tx, kind, items, ids)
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
			r := idRow{Provider: string(id.Provider), Kind: string(kind), ProviderID: id.Value, ItemID: keep, Source: sourceOf[id]}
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
		out = Item{ID: keep, Kind: kind, IDs: all, Notes: notes}
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	return out, nil
}

// candidate is one ID given to ResolveFrom.
type candidate struct {
	id     ID
	source string
	own    bool // from the first set
}

// rejection is a stored metadata_rejected_links row.
type rejection struct {
	id     ID
	item   uuid.UUID
	reason string
}

// plan picks which candidates to store and which items they join, in
// order: each is taken unless it breaks a rejection or (for list IDs) a
// one-ID rule given what's taken so far. It returns the IDs, the items to
// merge, and a note for each ID left out.
func plan(ctx context.Context, tx bun.Tx, kind Kind, cands []candidate) ([]ID, []uuid.UUID, []string, error) {
	all := make([]ID, len(cands))
	for i, c := range cands {
		all[i] = c.id
	}
	ownerOf, err := ownersByID(ctx, tx, kind, all)
	if err != nil {
		return nil, nil, nil, err
	}
	held := map[uuid.UUID][]ID{}
	for _, o := range ownerOf {
		if _, ok := held[o]; ok {
			continue
		}
		if held[o], err = itemIDs(ctx, tx, o); err != nil {
			return nil, nil, nil, err
		}
	}
	rejected, err := rejections(ctx, tx, kind, all, slices.Collect(maps.Keys(held)))
	if err != nil {
		return nil, nil, nil, err
	}

	// A provider with one ID per title for which the later sets give two
	// different IDs: the lists can't say which, so none of theirs is used.
	listVals := map[Provider][]string{}
	for _, c := range cands {
		if !c.own && single(c.id.Provider, kind) && !slices.Contains(listVals[c.id.Provider], c.id.Value) {
			listVals[c.id.Provider] = append(listVals[c.id.Provider], c.id.Value)
		}
	}

	var (
		ids   []ID
		items []uuid.UUID
		notes []string
	)
	for _, c := range cands {
		if vals := listVals[c.id.Provider]; !c.own && len(vals) > 1 {
			notes = append(notes, fmt.Sprintf("left out %s from %s: it gives this title %d %s IDs (%s); the provider's own IDs were stored",
				c.id, c.source, len(vals), c.id.Provider, strings.Join(vals, ", ")))
			continue
		}
		next := items
		if o, ok := ownerOf[c.id]; ok && !slices.Contains(items, o) {
			next = append(slices.Clone(items), o)
		}
		nextIDs := append(slices.Clone(ids), c.id)
		for _, it := range next {
			nextIDs = append(nextIDs, held[it]...)
		}
		if r, bad := breaks(rejected, next, nextIDs); bad {
			notes = append(notes, fmt.Sprintf("left out %s from %s: %s was removed from this title (%s)", c.id, c.source, r.id, r.reason))
			continue
		}
		if err := checkSingles(kind, nextIDs, nil); err != nil {
			if c.own {
				return nil, nil, nil, err
			}
			var ce *ConflictError
			if errors.As(err, &ce) {
				notes = append(notes, fmt.Sprintf("left out %s from %s: %s; the provider's own IDs were stored", c.id, c.source, ce.Reason))
			}
			continue
		}
		ids, items = append(ids, c.id), next
	}
	return ids, items, notes, nil
}

// breaks reports a rejection the planned item would break: an ID it would
// hold that was removed from one of the items it would merge.
func breaks(rejected []rejection, items []uuid.UUID, ids []ID) (rejection, bool) {
	for _, r := range rejected {
		if slices.Contains(items, r.item) && slices.Contains(ids, r.id) {
			return r, true
		}
	}
	return rejection{}, false
}

// ownersByID maps each of ids that an item holds to that item.
func ownersByID(ctx context.Context, idb bun.IDB, kind Kind, ids []ID) (map[ID]uuid.UUID, error) {
	var rows []idRow
	q := idb.NewSelect().Model(&rows).Where("kind = ?", string(kind))
	q = q.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
		for _, id := range ids {
			q = q.WhereOr("(provider = ? AND provider_id = ?)", string(id.Provider), id.Value)
		}
		return q
	})
	if err := q.Scan(ctx); err != nil {
		return nil, err
	}
	out := make(map[ID]uuid.UUID, len(rows))
	for _, r := range rows {
		out[ID{Provider: Provider(r.Provider), Value: r.ProviderID}] = r.ItemID
	}
	return out, nil
}

// rejectedRow is one row of metadata_rejected_links.
type rejectedRow struct {
	bun.BaseModel `bun:"table:metadata_rejected_links"`
	Provider      string    `bun:"provider,pk"`
	Kind          string    `bun:"kind,pk"`
	ProviderID    string    `bun:"provider_id,pk"`
	ItemID        uuid.UUID `bun:"item_id,pk,type:uuid"`
	Reason        string    `bun:"reason"`
	CreatedAt     time.Time `bun:"created_at,nullzero,default:now()"`
}

// rejections reads the rejected links of kind that name one of ids or one
// of items.
func rejections(ctx context.Context, idb bun.IDB, kind Kind, ids []ID, items []uuid.UUID) ([]rejection, error) {
	var rows []rejectedRow
	q := idb.NewSelect().Model(&rows).Where("kind = ?", string(kind))
	q = q.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
		for _, id := range ids {
			q = q.WhereOr("(provider = ? AND provider_id = ?)", string(id.Provider), id.Value)
		}
		if len(items) > 0 {
			q = q.WhereOr("item_id IN (?)", bun.List(items))
		}
		return q
	})
	if err := q.Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]rejection, len(rows))
	for i, r := range rows {
		out[i] = rejection{id: ID{Provider: Provider(r.Provider), Value: r.ProviderID}, item: r.ItemID, reason: r.Reason}
	}
	return out, nil
}

// merge folds every owner into the oldest one (UUIDv7 sorts by creation),
// moving their IDs and rejected links and recording why, unless that would
// break a one-ID rule.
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
		// The user's removals follow the title; one already on keep stays.
		if _, err := tx.ExecContext(ctx, `DELETE FROM metadata_rejected_links AS r WHERE r.item_id = ? AND EXISTS (
			SELECT 1 FROM metadata_rejected_links AS k WHERE k.item_id = ? AND k.provider = r.provider AND k.kind = r.kind AND k.provider_id = r.provider_id)`, o, keep); err != nil {
			return uuid.Nil, err
		}
		if _, err := tx.NewUpdate().Table("metadata_rejected_links").Set("item_id = ?", keep).Where("item_id = ?", o).Exec(ctx); err != nil {
			return uuid.Nil, err
		}
		// Earlier merges into o now point at keep.
		if _, err := tx.NewUpdate().Table("metadata_merges").Set("into_id = ?", keep).Where("into_id = ?", o).Exec(ctx); err != nil {
			return uuid.Nil, err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO metadata_merges (from_id, into_id, reason) VALUES (?, ?, ?)", o, keep, reason); err != nil {
			return uuid.Nil, err
		}
		for _, h := range s.mergeHooks {
			if err := h(ctx, tx, kind, o, keep); err != nil {
				return uuid.Nil, err
			}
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

// DefaultUnlinkReason is recorded when Unlink is given no reason.
const DefaultUnlinkReason = "removed by user"

// Unlink removes one provider ID from its item, for a mapping the user says
// is wrong, and records the rejection so no provider or mapping list links
// it to that item again (see RemoveRejection). The item keeps its other
// IDs. reason is shown wherever the ID is left out; "" means
// DefaultUnlinkReason.
func (s *Store) Unlink(ctx context.Context, kind Kind, id ID, reason string) error {
	if err := id.check(); err != nil {
		return err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = DefaultUnlinkReason
	}
	if len(reason) > 1024 {
		return errors.New("unlink: the reason is longer than 1024 characters")
	}
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", int64(resolveLock)); err != nil {
			return err
		}
		var item uuid.UUID
		err := tx.NewDelete().Table("metadata_ids").
			Where("provider = ? AND kind = ? AND provider_id = ?", string(id.Provider), string(kind), id.Value).
			Returning("item_id").Scan(ctx, &item)
		if db.IsNoRows(err) {
			return fmt.Errorf("%s %s: %w", kind, id, ErrUnknownItem)
		}
		if err != nil {
			return err
		}
		r := rejectedRow{Provider: string(id.Provider), Kind: string(kind), ProviderID: id.Value, ItemID: item, Reason: reason}
		_, err = tx.NewInsert().Model(&r).On("CONFLICT (provider, kind, provider_id, item_id) DO UPDATE").Set("reason = EXCLUDED.reason").Exec(ctx)
		return err
	})
}

// Rejection is a provider ID the user removed from an item.
type Rejection struct {
	ID        ID
	Item      uuid.UUID
	Reason    string
	CreatedAt time.Time
}

// Rejections lists the IDs removed from an item.
func (s *Store) Rejections(ctx context.Context, item uuid.UUID) ([]Rejection, error) {
	var rows []rejectedRow
	if err := s.db.NewSelect().Model(&rows).Where("item_id = ?", item).Order("provider", "provider_id").Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]Rejection, len(rows))
	for i, r := range rows {
		out[i] = Rejection{ID: ID{Provider: Provider(r.Provider), Value: r.ProviderID}, Item: r.ItemID, Reason: r.Reason, CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// RemoveRejection undoes an Unlink's rejection, so the ID may be linked to
// the item again (on its next lookup). It doesn't link it itself.
func (s *Store) RemoveRejection(ctx context.Context, kind Kind, id ID, item uuid.UUID) error {
	if err := id.check(); err != nil {
		return err
	}
	res, err := s.db.NewDelete().Model((*rejectedRow)(nil)).
		Where("provider = ? AND kind = ? AND provider_id = ? AND item_id = ?", string(id.Provider), string(kind), id.Value, item).Exec(ctx)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s %s on %s: no such rejected link: %w", kind, id, item, ErrUnknownItem)
	}
	return nil
}
