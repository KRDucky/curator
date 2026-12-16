package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
)

// CacheKey names one cached provider answer.
type CacheKey struct {
	Provider string // "tmdb", "tvdb", "anilist", "anime-lists"…
	Resource string // e.g. "tv", "tv_season", "movie", "search_tv"
	Key      string // the ID, or the normalised query for searches
	Language string // "" when the answer doesn't depend on language
}

func (k CacheKey) check() error {
	if k.Provider == "" || k.Resource == "" || k.Key == "" {
		return fmt.Errorf("cache key %+v is incomplete", k)
	}
	return nil
}

// Cached is a stored answer.
type Cached struct {
	Payload      json.RawMessage
	ETag         string
	FetchedAt    time.Time
	RefreshAfter time.Time
	ExpiresAt    time.Time
}

// Stale reports whether it's time to fetch again. A stale answer may still
// be used (it's before ExpiresAt) while the refresh runs.
func (c Cached) Stale(now time.Time) bool { return !now.Before(c.RefreshAfter) }

// ErrNotCached means there's no usable cached answer.
var ErrNotCached = errors.New("not cached")

type cacheRow struct {
	bun.BaseModel `bun:"table:metadata_cache"`
	Provider      string          `bun:"provider,pk"`
	Resource      string          `bun:"resource,pk"`
	Key           string          `bun:"key,pk"`
	Language      string          `bun:"language,pk"`
	Payload       json.RawMessage `bun:"payload,type:jsonb"`
	ETag          *string         `bun:"etag"`
	FetchedAt     time.Time       `bun:"fetched_at"`
	RefreshAfter  time.Time       `bun:"refresh_after"`
	ExpiresAt     time.Time       `bun:"expires_at"`
}

// CacheGet returns the cached answer, or ErrNotCached if there is none or it
// has passed ExpiresAt (which must never be served: provider terms).
func (s *Store) CacheGet(ctx context.Context, k CacheKey, now time.Time) (Cached, error) {
	if err := k.check(); err != nil {
		return Cached{}, err
	}
	var r cacheRow
	err := s.db.NewSelect().Model(&r).
		Where("provider = ? AND resource = ? AND key = ? AND language = ?", k.Provider, k.Resource, k.Key, k.Language).
		Where("expires_at > ?", now).
		Scan(ctx)
	if db.IsNoRows(err) {
		return Cached{}, ErrNotCached
	}
	if err != nil {
		return Cached{}, err
	}
	c := Cached{Payload: r.Payload, FetchedAt: r.FetchedAt, RefreshAfter: r.RefreshAfter, ExpiresAt: r.ExpiresAt}
	if r.ETag != nil {
		c.ETag = *r.ETag
	}
	return c, nil
}

// CachePut stores an answer fetched at now, to be refreshed after
// refreshIn and never used after expiresIn. payload must be JSON.
func (s *Store) CachePut(ctx context.Context, k CacheKey, payload []byte, etag string, now time.Time, refreshIn, expiresIn time.Duration) error {
	if err := k.check(); err != nil {
		return err
	}
	if !json.Valid(payload) {
		return fmt.Errorf("cache %s/%s/%s: payload isn't JSON", k.Provider, k.Resource, k.Key)
	}
	if refreshIn <= 0 || expiresIn < refreshIn {
		return fmt.Errorf("cache %s/%s: refresh in %v, expire in %v: want 0 < refresh ≤ expire", k.Provider, k.Resource, refreshIn, expiresIn)
	}
	r := cacheRow{
		Provider: k.Provider, Resource: k.Resource, Key: k.Key, Language: k.Language,
		Payload: payload, FetchedAt: now, RefreshAfter: now.Add(refreshIn), ExpiresAt: now.Add(expiresIn),
	}
	if etag != "" {
		r.ETag = &etag
	}
	_, err := s.db.NewInsert().Model(&r).
		On("CONFLICT (provider, resource, key, language) DO UPDATE").
		Set("payload = EXCLUDED.payload").
		Set("etag = EXCLUDED.etag").
		Set("fetched_at = EXCLUDED.fetched_at").
		Set("refresh_after = EXCLUDED.refresh_after").
		Set("expires_at = EXCLUDED.expires_at").
		Exec(ctx)
	return err
}

// CacheTouch marks an answer as still current (the provider said it hadn't
// changed, e.g. a 304 or no entry in its change feed) without rewriting it.
// It returns ErrNotCached if there's nothing to touch.
func (s *Store) CacheTouch(ctx context.Context, k CacheKey, now time.Time, refreshIn, expiresIn time.Duration) error {
	if err := k.check(); err != nil {
		return err
	}
	res, err := s.db.NewUpdate().Table("metadata_cache").
		Set("fetched_at = ?", now).
		Set("refresh_after = ?", now.Add(refreshIn)).
		Set("expires_at = ?", now.Add(expiresIn)).
		Where("provider = ? AND resource = ? AND key = ? AND language = ?", k.Provider, k.Resource, k.Key, k.Language).
		Exec(ctx)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotCached
	}
	return nil
}

// CacheExpire marks answers for refresh now, for a provider's change feed.
func (s *Store) CacheExpire(ctx context.Context, provider, resource string, keys []string, now time.Time) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	res, err := s.db.NewUpdate().Table("metadata_cache").
		Set("refresh_after = ?", now).
		Where("provider = ? AND resource = ? AND key IN (?) AND refresh_after > ?", provider, resource, bun.List(keys), now).
		Exec(ctx)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// CacheSweep deletes answers past their expiry, as the provider terms
// require. It returns how many went.
func (s *Store) CacheSweep(ctx context.Context, now time.Time) (int, error) {
	res, err := s.db.NewDelete().Table("metadata_cache").Where("expires_at <= ?", now).Exec(ctx)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
