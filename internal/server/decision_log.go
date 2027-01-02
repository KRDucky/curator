package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/decision"
)

// Fetch traces individually. Each can include hundreds of format checks.
func (a *Application) decisionLog(w http.ResponseWriter, r *http.Request) error {
	t, ok, err := a.title(w, r)
	if !ok {
		return err
	}
	ctx := r.Context()
	q := r.URL.Query()
	if value := q.Get("decision"); value != "" {
		id, err := uuid.Parse(value)
		if err != nil {
			problem(w, 400, "Invalid decision.")
			return nil
		}
		record, err := decision.NewStore(a.db).Get(ctx, id)
		if errors.Is(err, decision.ErrNotFound) || (err == nil && record.TitleID != t.ID) {
			problem(w, 404, "Decision unavailable.")
			return nil
		}
		if err != nil {
			return err
		}
		writeJSON(w, 200, record.Decision)
		return nil
	}
	var rows []struct {
		ID                           uuid.UUID
		ReleaseName, Verdict, Reason string
		Score                        int
		DecidedAt                    time.Time
	}
	query := a.db.Bun.NewSelect().Table("decisions").Column("id", "release_name", "verdict", "reason", "score", "decided_at").Where("title_id=?", t.ID).Order("id DESC").Limit(51)
	if value := q.Get("before"); value != "" {
		before, err := uuid.Parse(value)
		if err != nil {
			problem(w, 400, "Invalid position.")
			return nil
		}
		query.Where("id < ?", before)
	}
	if err := query.Scan(ctx, &rows); err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"rows": rows[:min(50, len(rows))], "more": len(rows) > 50})
	return nil
}
