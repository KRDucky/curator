package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	cf "github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

type qualityItem struct {
	ID      int
	Name    string
	Quality *struct{ ID int }
	Items   []qualityItem
	Allowed bool
}
type sourceProfile struct {
	ID                                                               int
	Name                                                             string
	UpgradeAllowed                                                   bool
	Cutoff, MinFormatScore, CutoffFormatScore, MinUpgradeFormatScore int
	Items                                                            []qualityItem
	FormatItems                                                      []struct{ Format, Score int }
	Language                                                         *struct{ ID int }
}

func (x sourceProfile) convert(app cf.App, formats map[int]cf.Format) (profile.Profile, error) {
	p := profile.Profile{App: app, Origin: cf.User, Name: app.Name() + " · " + x.Name, Prefer: cf.TRaSH}
	p.Settings = profile.Settings{UpgradesAllowed: x.UpgradeAllowed, MinScore: x.MinFormatScore, UpgradeUntilScore: x.CutoffFormatScore, MinUpgradeScore: x.MinUpgradeFormatScore, Language: "any"}
	if x.Name == "" || x.ID <= 0 {
		return p, errors.New("invalid source profile identity")
	}
	lookup := quality.BySonarrID
	if app == cf.Radarr {
		lookup = quality.ByRadarrID
		if x.Language != nil {
			l, ok := language.ByRadarrID(x.Language.ID)
			if !ok {
				return p, fmt.Errorf("unrecognized Radarr language %d", x.Language.ID)
			}
			p.Settings.Language = l.Key
		}
	}
	for _, item := range slices.Backward(x.Items) {
		q := profile.QualityItem{Name: item.Name, Allowed: item.Allowed}
		members := item.Items
		id := item.ID
		if item.Quality != nil {
			members = []qualityItem{item}
			id = item.Quality.ID
		}
		for _, member := range members {
			if member.Quality == nil {
				return p, errors.New("nested quality group")
			}
			quality, ok := lookup(member.Quality.ID)
			if !ok {
				return p, fmt.Errorf("unknown quality ID %d", member.Quality.ID)
			}
			q.Qualities = append(q.Qualities, quality.Key)
		}
		if len(q.Qualities) == 1 {
			q.Name = q.Qualities[0]
		}
		if id == x.Cutoff {
			p.Settings.UpgradeUntil = q.Name
		}
		p.Settings.Qualities = append(p.Settings.Qualities, q)
	}
	for _, item := range x.FormatItems {
		if item.Score == 0 {
			continue
		}
		f, ok := formats[item.Format]
		if !ok {
			return p, fmt.Errorf("missing scored format %d", item.Format)
		}
		p.Scores = append(p.Scores, profile.Score{FormatID: f.ID, User: &item.Score})
	}
	if err := p.Validate(); err != nil {
		return p, err
	}
	return p, p.Settings.ValidateLimits(app)
}

type Profiles struct {
	Formats  map[int]cf.Format
	Profiles map[string]profile.Profile
	// What the revision of a preview is made of, by source ID.
	formatParts, profileParts map[string]snapshotPart
}

func ReadProfiles(ctx context.Context, s Source, key string) (Profiles, error) {
	app := cf.App(s.App)
	set := Profiles{Formats: map[int]cf.Format{}, Profiles: map[string]profile.Profile{}, formatParts: map[string]snapshotPart{}, profileParts: map[string]snapshotPart{}}
	if !app.Valid() {
		return set, errors.New("automatic profile conversion supports Sonarr and Radarr only")
	}
	var raw []json.RawMessage
	if err := s.fetch(ctx, key, "api/v3/customformat", nil, &raw); err != nil {
		return set, err
	}
	for _, data := range raw {
		var ident struct{ ID int }
		if json.Unmarshal(data, &ident) != nil || ident.ID <= 0 || set.Formats[ident.ID].ID != uuid.Nil {
			return set, errors.New("missing or repeated custom format ID")
		}
		def, err := cf.ParseArr(app, data)
		if err != nil {
			return set, err
		}
		if err := def.Validate(app); err != nil {
			return set, err
		}
		if err := def.CheckPatterns(); err != nil {
			return set, err
		}
		hash, err := hashJSON(def, "conditions")
		if err != nil {
			return set, err
		}
		set.formatParts[strconv.Itoa(ident.ID)] = snapshotPart{def.Name, hash}
		set.Formats[ident.ID] = cf.Format{ID: db.NewID(), Origin: cf.User, App: app, Definition: def}
	}
	var profiles []sourceProfile
	if err := s.fetch(ctx, key, "api/v3/qualityprofile", nil, &profiles); err != nil {
		return set, err
	}
	for _, x := range profiles {
		p, err := x.convert(app, set.Formats)
		if err != nil {
			return set, fmt.Errorf("profile %q: %w", x.Name, err)
		}
		k := strconv.Itoa(x.ID)
		if _, ok := set.Profiles[k]; ok {
			return set, errors.New("repeated quality profile ID")
		}
		set.Profiles[k] = p
		// The order of Items is the user's ranking, that of FormatItems isn't.
		hash, err := hashJSON(x, "FormatItems")
		if err != nil {
			return set, err
		}
		set.profileParts[k] = snapshotPart{x.Name, hash}
	}
	return set, nil
}

// Save copies local definitions and their scores in a single transaction.
type Conflict struct{ Reason string }

func (c *Conflict) Error() string { return c.Reason }

// Never overwrite a previously imported profile that the owner has edited.
func (set Profiles) Save(ctx context.Context, d *db.DB) (map[string]uuid.UUID, error) {
	ids := map[string]uuid.UUID{}
	err := d.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		locked, err := profile.Lock(ctx, tx)
		if err != nil {
			return err
		}
		var existing []cf.Format
		if err := tx.NewSelect().Model(&existing).Where("origin = ?", cf.User).Scan(ctx); err != nil {
			return err
		}
		remap := map[uuid.UUID]uuid.UUID{}
		for _, f := range set.Formats {
			for _, old := range existing {
				if old.App != f.App || old.Definition.Name != f.Definition.Name {
					continue
				}
				a, ok := cf.ConditionKey(old.Definition.Conditions)
				b, valid := cf.ConditionKey(f.Definition.Conditions)
				if !ok || !valid || a != b || old.Definition.IncludeWhenRenaming != f.Definition.IncludeWhenRenaming {
					return &Conflict{fmt.Sprintf("local format %q differs, review it first", f.Definition.Name)}
				}
				remap[f.ID] = old.ID
			}
			if remap[f.ID] == uuid.Nil {
				if _, err := tx.NewInsert().Model(&f).Exec(ctx); err != nil {
					return err
				}
				remap[f.ID] = f.ID
				existing = append(existing, f)
			}
		}
		all, err := locked.All(ctx)
		if err != nil {
			return err
		}
		for key, p := range set.Profiles {
			p = p.Clone()
			for i, score := range p.Scores {
				p.Scores[i].FormatID = remap[score.FormatID]
			}
			for _, old := range all {
				if old.App != p.App || old.EffectiveName() != p.Name {
					continue
				}
				if old.Origin != cf.User || !reflect.DeepEqual(old.Settings, p.Settings) || !sameScores(old, p) || old.Delay != p.Delay || len(old.Choices) > 0 {
					return &Conflict{fmt.Sprintf("profile %q changed, review it first", p.Name)}
				}
				ids[key] = old.ID
			}
			if ids[key] == uuid.Nil {
				saved, err := locked.Create(ctx, p)
				if err != nil {
					return err
				}
				all = append(all, saved)
				ids[key] = saved.ID
			}
		}
		return nil
	})
	return ids, err
}

func sameScores(a, b profile.Profile) bool {
	if len(a.Scores) != len(b.Scores) {
		return false
	}
	values := map[uuid.UUID]int{}
	for _, s := range a.Scores {
		values[s.FormatID] = s.Value()
	}
	for _, s := range b.Scores {
		if values[s.FormatID] != s.Value() {
			return false
		}
	}
	return true
}
