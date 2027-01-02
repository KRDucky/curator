// Package preferences stores shared display choices for the Archive interface.
package preferences

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

type Display struct {
	Zone, Date, Library string
	Clock24             bool
}

func (p Display) Valid() bool {
	if p.Zone != "" {
		if len(p.Zone) > 100 || strings.Contains(p.Zone, "..") || strings.HasPrefix(p.Zone, "/") || p.Zone == "Local" {
			return false
		}
		if _, err := time.LoadLocation(p.Zone); err != nil {
			return false
		}
	}
	switch p.Date {
	case "", "iso", "day", "month":
	default:
		return false
	}
	switch metadata.Library(p.Library) {
	case "", "tv", "anime", "movies", "anime_movies":
		return true
	}
	return false
}

func Read(ctx context.Context, d *db.DB) (Display, error) {
	var p Display
	var raw []byte
	err := d.SQL.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='archive.display'").Scan(&raw)
	if db.IsNoRows(err) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(raw, &p)
	if !p.Valid() {
		return Display{}, err
	}
	return p, err
}

// Patch merges just the edited fields so a second tab cannot reset
// unrelated preferences from an older form.
type Patch struct {
	Zone    *string `json:"Zone,omitempty"`
	Date    *string `json:"Date,omitempty"`
	Library *string `json:"Library,omitempty"`
	Clock24 *bool   `json:"Clock24,omitempty"`
}

func (p Patch) Valid() bool {
	if p == (Patch{}) {
		return false
	}
	var d Display
	if p.Zone != nil {
		d.Zone = *p.Zone
	}
	if p.Date != nil {
		d.Date = *p.Date
	}
	if p.Library != nil {
		d.Library = *p.Library
	}
	return d.Valid()
}
func (p Patch) Save(ctx context.Context, d *db.DB) error {
	if !p.Valid() {
		return errors.New("invalid display preferences")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = d.SQL.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES ('archive.display',$1::jsonb) ON CONFLICT(key) DO UPDATE SET value=settings.value||excluded.value,updated_at=now()", string(raw))
	return err
}
