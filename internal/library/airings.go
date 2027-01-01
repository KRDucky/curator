package library

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	al "github.com/KRDucky/curator/internal/metadata/anilist"
)

// Prefer the selected AniList ID. A linked ID is usable only when unique.
// Reuse the same predicate at read time so untracking, unlinking and an
// authoritative episode sync take effect without waiting for cache expiry.
const airingTitles = `SELECT t.id,t.name,t.library,t.sort_name,i.provider_id
 FROM titles t JOIN metadata_ids i ON i.item_id=t.item_id AND i.kind='series' AND i.provider='anilist'
 WHERE t.tracked AND t.library='anime'
 AND (CASE WHEN t.source_provider='anilist' THEN i.provider_id=t.source_id
 ELSE NOT EXISTS (SELECT 1 FROM metadata_ids other WHERE other.item_id=t.item_id
 AND other.provider='anilist' AND other.provider_id<>i.provider_id) END)
 AND NOT EXISTS (SELECT 1 FROM episodes e WHERE e.title_id=t.id AND NOT e.pending
 AND (t.source_provider<>'anilist' OR e.source_id NOT LIKE 'anilist-%'))`

const airingCache = `metadata_cache c ON c.provider='anilist' AND c.resource='airing_schedule'
 AND c.language='' AND c.key=t.provider_id`

func (s *Store) schedulesEnabled(ctx context.Context) (bool, error) {
	order, _, err := metadata.NewStore(s.pool).LibraryPriority(ctx, metadata.LibraryAnime)
	return slices.Contains(order, metadata.AniList), err
}

// Refresh one due batch per minute. Empty answers are cached too. A failed
// request never replaces a usable schedule, which ages out after a day.
func (s *Service) refreshAirings(ctx context.Context) error {
	if !s.airingLock.TryLock() {
		return nil
	}
	defer s.airingLock.Unlock()
	enabled, err := s.store.schedulesEnabled(ctx)
	if err != nil || !enabled {
		return err
	}
	now := s.now()
	var ids []string
	// Reserve the batch before HTTP. A failed or omitted ID yields its place
	// to the next batch. Never extend the lifetime of old broadcast dates.
	retry := now.Add(15 * time.Minute)
	err = s.store.db.NewRaw(`INSERT INTO metadata_cache AS existing
 (provider,resource,key,language,payload,fetched_at,refresh_after,expires_at)
 SELECT 'anilist','airing_schedule',t.provider_id,'','[]'::jsonb,?0,?1,?1
 FROM (`+airingTitles+`) t LEFT JOIN `+airingCache+`
 WHERE (c.refresh_after IS NULL OR c.refresh_after<=?0)
 AND t.provider_id ~ '^[1-9][0-9]{0,9}$' AND (length(t.provider_id)<10 OR t.provider_id<='2147483647')
 ORDER BY c.refresh_after NULLS FIRST,t.provider_id LIMIT ?2
 ON CONFLICT (provider,resource,key,language) DO UPDATE
 SET refresh_after=CASE WHEN existing.expires_at<=?0 THEN ?1 ELSE least(existing.expires_at,?1) END,
 expires_at=CASE WHEN existing.expires_at<=?0 THEN ?1 ELSE existing.expires_at END,
 payload=CASE WHEN existing.expires_at<=?0 THEN '[]'::jsonb ELSE existing.payload END
 WHERE existing.refresh_after<=?0 RETURNING key`, now, retry, al.ScheduleBatch).Scan(ctx, &ids)
	if err != nil || len(ids) == 0 {
		return err
	}
	schedules, err := s.airings(ctx, ids)
	if err != nil {
		return err
	}
	cache := metadata.NewStore(s.store.pool)
	for _, id := range ids {
		rows, ok := schedules[id]
		if !ok {
			continue
		}
		raw, err := json.Marshal(rows)
		if err != nil {
			return err
		}
		key := metadata.CacheKey{Provider: "anilist", Resource: "airing_schedule", Key: id}
		if err := cache.CachePut(ctx, key, raw, "", now, 6*time.Hour, 24*time.Hour); err != nil {
			return err
		}
	}
	return nil
}
