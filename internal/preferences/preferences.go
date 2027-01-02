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
	"github.com/KRDucky/curator/internal/logging"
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

const logKey = "log.format"

// LogFormat returns the saved format of the log, or "" if none was chosen.
// CURATOR_LOG_FORMAT wins over it.
func LogFormat(ctx context.Context, d *db.DB) (string, error) {
	var format string
	err := d.SQL.QueryRowContext(ctx, "SELECT value #>> '{}' FROM settings WHERE key=$1 AND jsonb_typeof(value)='string'", logKey).Scan(&format)
	if db.IsNoRows(err) || err == nil && !logging.Valid(format) {
		return "", nil
	}
	return format, err
}

// SetLogFormat saves the format of the log.
func SetLogFormat(ctx context.Context, d *db.DB, format string) error {
	if !logging.Valid(format) {
		return errors.New("invalid log format")
	}
	_, err := d.SQL.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES ($1,to_jsonb($2::text)) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=now()", logKey, format)
	return err
}
