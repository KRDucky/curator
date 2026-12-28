package migrate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
)

type HistoryResult struct {
	Read, Added, Skipped int
}

type event struct {
	ID, MovieID, SeriesID, EpisodeID int64
	SourceTitle, EventType           string
	Date                             time.Time
}

// History imports a stable, oldest-first page at a time. Previously committed
// pages can be replayed after an interruption without duplicating events.
func (s Source) History(ctx context.Context, d *db.DB, key string, titles map[int]uuid.UUID) (HistoryResult, error) {
	var result HistoryResult
	if s.App != "sonarr" && s.App != "radarr" {
		return result, errors.New("history requires Sonarr or Radarr")
	}
	source := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimRight(s.URL, "/"))))
	total := -1
	for page := 1; page <= 100000; page++ {
		var batch struct {
			Page         int
			TotalRecords *int
			Records      []event
		}
		endpoint := fmt.Sprintf("api/v3/history?page=%d&pageSize=250&sortKey=date&sortDirection=ascending", page)
		if err := s.fetch(ctx, key, endpoint, nil, &batch); err != nil {
			return result, err
		}
		if batch.Page != page || batch.TotalRecords == nil || *batch.TotalRecords < 0 || batch.Records == nil {
			return result, errors.New("invalid history page")
		}
		if total < 0 {
			total = *batch.TotalRecords
		}
		if *batch.TotalRecords != total || result.Read+len(batch.Records) > total || len(batch.Records) == 0 && result.Read < total {
			return result, errors.New("history changed or pagination stalled, retry during a quiet period")
		}
		added, skipped := 0, 0
		err := d.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			for _, ev := range batch.Records {
				id := ev.SeriesID
				if s.App == "radarr" {
					id = ev.MovieID
				}
				title, ok := titles[int(id)]
				if !ok {
					skipped++
					continue
				}
				if ev.ID <= 0 || ev.Date.IsZero() || ev.EventType == "" {
					return errors.New("incomplete history event")
				}
				r, err := tx.ExecContext(ctx, `INSERT INTO imported_history
 (id,title_id,app,source,source_id,episode_id,event_type,release_name,occurred_at)
 VALUES (?,?,?,?,?,NULLIF(?,0),?,?,?)
 ON CONFLICT (app,source,source_id) DO NOTHING`,
					db.NewID(), title, s.App, source, ev.ID, ev.EpisodeID, ev.EventType, ev.SourceTitle, ev.Date)
				if err != nil {
					return err
				}
				n, err := r.RowsAffected()
				if err != nil {
					return err
				}
				added += int(n)
			}
			return nil
		})
		if err != nil {
			return result, err
		}
		result.Read += len(batch.Records)
		result.Added += added
		result.Skipped += skipped
		if result.Read == total {
			return result, nil
		}
	}
	return result, errors.New("history page limit exceeded")
}

type HistoryEvent struct {
	App, ReleaseName, EventType string
	OccurredAt                  time.Time
}

func RecentHistory(ctx context.Context, d *db.DB, id uuid.UUID) ([]HistoryEvent, error) {
	var rows []HistoryEvent
	err := d.Bun.NewRaw("SELECT app,release_name,event_type,occurred_at FROM imported_history WHERE title_id=? ORDER BY occurred_at DESC LIMIT 50", id).Scan(ctx, &rows)
	return rows, err
}
