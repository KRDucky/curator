package guide

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
)

// Store reads and writes guide data.
type Store struct {
	db *bun.DB
}

// NewStore returns a store on d.
func NewStore(d *db.DB) *Store { return &Store{db: d.Bun} }

// SettingDefault is the settings key holding the default guide.
const SettingDefault = "guide.default"

// Default is the guide that new profiles and the wizard start from:
// TRaSH-Guides unless the user chose the other. Existing profiles don't
// depend on it. If the stored value isn't a guide, note says so.
func (s *Store) Default(ctx context.Context) (guide customformat.Origin, note string, err error) {
	var raw string
	err = s.db.NewRaw("SELECT value::text FROM settings WHERE key = ?", SettingDefault).Scan(ctx, &raw)
	if db.IsNoRows(err) {
		return customformat.TRaSH, "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("read setting %s: %w", SettingDefault, err)
	}
	if json.Unmarshal([]byte(raw), &guide) != nil || !guide.IsGuide() {
		return customformat.TRaSH, fmt.Sprintf("the stored default guide %s isn't one Curator knows, so %s is used", raw, customformat.TRaSH.Name()), nil
	}
	return guide, "", nil
}

// SetDefault stores the default guide. It changes no profile.
func (s *Store) SetDefault(ctx context.Context, guide customformat.Origin) error {
	if !guide.IsGuide() {
		return fmt.Errorf("%q isn't a guide (want trash or dictionarry)", guide)
	}
	raw, err := json.Marshal(guide)
	if err != nil {
		return err
	}
	_, err = s.db.NewRaw(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?::jsonb, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, SettingDefault, string(raw)).Exec(ctx)
	if err != nil {
		return fmt.Errorf("write setting %s: %w", SettingDefault, err)
	}
	return nil
}
