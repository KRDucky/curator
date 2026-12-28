package profile

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

// Refused is a change Curator won't make, with the reason to show.
type Refused struct {
	Reason string
}

func (e *Refused) Error() string { return e.Reason }

func refuse(format string, args ...any) error { return &Refused{Reason: fmt.Sprintf(format, args...)} }

var (
	// ErrNotFound means there is no such profile, or none applies.
	ErrNotFound = errors.New("quality profile not found")
	// ErrStale means the profile, or the guide it was built from, changed
	// since it was read. Read it again and repeat the change.
	ErrStale = errors.New("the quality profile or its guide has changed in the meantime")
)

// DefaultGuide returns the default guide (guide.Store.Default).
type DefaultGuide func(context.Context) (guide customformat.Origin, note string, err error)

// Store reads and writes quality profiles, and which libraries and titles
// use them. Profiles that follow a guide are made by guidesync.Service, which
// can see the accepted templates; after that this store handles them too.
type Store struct {
	db           *bun.DB
	defaultGuide DefaultGuide
}

// NewStore returns a store on d.
func NewStore(d *db.DB, defaultGuide DefaultGuide) *Store {
	return &Store{db: d.Bun, defaultGuide: defaultGuide}
}

type profileRow struct {
	bun.BaseModel `bun:"table:quality_profiles,alias:p"`

	ID           uuid.UUID           `bun:"id,pk,type:uuid"`
	App          customformat.App    `bun:"app"`
	Origin       customformat.Origin `bun:"origin"`
	GuideID      string              `bun:"guide_id"`
	Name         string              `bun:"name"`
	Settings     Settings            `bun:"settings,type:jsonb"`
	Edits        *Edits              `bun:"edits,type:jsonb"`
	Prefer       customformat.Origin `bun:"prefer"`
	Guide        customformat.Origin `bun:"guide"`
	MixGuides    bool                `bun:"mix_guides"`
	DelayPrefer  Protocol            `bun:"delay_prefer"`
	DelayUsenet  int                 `bun:"delay_usenet"`
	DelayTorrent int                 `bun:"delay_torrent"`
	Groups       []GroupUse          `bun:"group_uses,type:jsonb"`
	Overlaps     []Overlap           `bun:"overlap_sets,type:jsonb"`
	Revision     int64               `bun:"revision"`
	UpdatedAt    time.Time           `bun:"updated_at,nullzero,default:current_timestamp"`
}

type scoreRow struct {
	bun.BaseModel `bun:"table:quality_profile_scores"`

	ProfileID      uuid.UUID        `bun:"profile_id,pk,type:uuid"`
	FormatID       uuid.UUID        `bun:"format_id,pk,type:uuid"`
	App            customformat.App `bun:"app"`
	Guide          *int             `bun:"guide_score"`
	User           *int             `bun:"user_score"`
	WizardQuestion string           `bun:"wizard_question"`
}

type choiceRow struct {
	bun.BaseModel `bun:"table:quality_profile_choices"`

	ProfileID uuid.UUID        `bun:"profile_id,pk,type:uuid"`
	FormatID  uuid.UUID        `bun:"format_id,pk,type:uuid"`
	App       customformat.App `bun:"app"`
	ChoiceID  uuid.UUID        `bun:"choice_id,type:uuid"`
	Scoring   bool             `bun:"scoring"`
}

func rowOf(p Profile) profileRow {
	r := profileRow{ID: p.ID, App: p.App, Origin: p.Origin, GuideID: p.GuideID, Name: p.Name, Settings: p.Settings, Edits: p.Edits,
		Guide: p.Guide, Prefer: p.Prefer, MixGuides: p.MixGuides, DelayPrefer: p.Delay.Prefer, DelayUsenet: p.Delay.UsenetMinutes, DelayTorrent: p.Delay.TorrentMinutes,
		Groups: p.Groups, Overlaps: p.Overlaps, Revision: p.Revision, UpdatedAt: time.Now()}
	if r.Groups == nil {
		r.Groups = []GroupUse{}
	}
	if r.Overlaps == nil {
		r.Overlaps = []Overlap{}
	}
	return r
}

// normalize puts the lists whose order means nothing in one order, and makes
// empty ones nil, so that equal profiles compare equal.
func (p *Profile) normalize() {
	if len(p.Groups) == 0 {
		p.Groups = nil
	}
	if len(p.Overlaps) == 0 {
		p.Overlaps = nil
	}
	slices.SortFunc(p.Scores, func(a, b Score) int { return compareIDs(a.FormatID, b.FormatID) })
	for i := range p.Choices {
		slices.SortFunc(p.Choices[i].Formats, compareIDs)
		slices.SortFunc(p.Choices[i].Scoring, compareIDs)
	}
	slices.SortFunc(p.Choices, func(a, b Choice) int { return slices.CompareFunc(a.Formats, b.Formats, compareIDs) })
	slices.SortFunc(p.Groups, func(a, b GroupUse) int {
		return strings.Compare(string(a.Guide)+"/"+a.GroupID, string(b.Guide)+"/"+b.GroupID)
	})
	for i := range p.Groups {
		slices.SortFunc(p.Groups[i].On, compareIDs)
		slices.SortFunc(p.Groups[i].Off, compareIDs)
	}
}

// load reads profiles in a fixed order. filter may be nil.
func load(ctx context.Context, tx bun.IDB, lock bool, filter func(*bun.SelectQuery) *bun.SelectQuery) ([]Profile, error) {
	var rows []profileRow
	q := tx.NewSelect().Model(&rows).Order("p.id")
	if filter != nil {
		q = filter(q)
	}
	if lock {
		q = q.For("UPDATE OF p")
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("read quality profiles: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]Profile, len(rows))
	at := map[uuid.UUID]*Profile{}
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		out[i] = Profile{ID: r.ID, App: r.App, Origin: r.Origin, GuideID: r.GuideID, Name: r.Name, Settings: r.Settings, Edits: r.Edits,
			Delay:  Delay{Prefer: r.DelayPrefer, UsenetMinutes: r.DelayUsenet, TorrentMinutes: r.DelayTorrent},
			Groups: r.Groups, Guide: r.Guide, Prefer: r.Prefer, MixGuides: r.MixGuides, Overlaps: r.Overlaps, Revision: r.Revision}
		ids[i], at[r.ID] = r.ID, &out[i]
	}
	var scores []scoreRow
	if err := tx.NewSelect().Model(&scores).Where("profile_id IN (?)", bun.List(ids)).Order("profile_id", "format_id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("read profile scores: %w", err)
	}
	for _, s := range scores {
		p := at[s.ProfileID]
		p.Scores = append(p.Scores, Score{FormatID: s.FormatID, Guide: s.Guide, User: s.User, WizardQuestion: s.WizardQuestion})
	}
	var choices []choiceRow
	if err := tx.NewSelect().Model(&choices).Where("profile_id IN (?)", bun.List(ids)).Order("profile_id", "choice_id", "format_id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("read overlap choices: %w", err)
	}
	last := uuid.Nil
	for _, c := range choices {
		p := at[c.ProfileID]
		if c.ChoiceID != last {
			p.Choices = append(p.Choices, Choice{})
			last = c.ChoiceID
		}
		x := &p.Choices[len(p.Choices)-1]
		x.Formats = append(x.Formats, c.FormatID)
		if c.Scoring {
			x.Scoring = append(x.Scoring, c.FormatID)
		}
	}
	for i := range out {
		out[i].normalize()
	}
	return out, nil
}

func byID(id uuid.UUID) func(*bun.SelectQuery) *bun.SelectQuery {
	return func(q *bun.SelectQuery) *bun.SelectQuery { return q.Where("p.id = ?", id) }
}

func one(ps []Profile, err error) (Profile, error) {
	if err != nil {
		return Profile{}, err
	}
	if len(ps) == 0 {
		return Profile{}, ErrNotFound
	}
	return ps[0], nil
}

// read runs fn on one snapshot of the database, so that a profile and its
// scores belong together.
func (s *Store) read(ctx context.Context, fn func(context.Context, bun.Tx) error) error {
	return s.db.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, fn)
}

// Get returns one profile, or ErrNotFound.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (p Profile, err error) {
	err = s.read(ctx, func(ctx context.Context, tx bun.Tx) error {
		p, err = one(load(ctx, tx, false, byID(id)))
		return err
	})
	return p, err
}

// List returns an app's profiles, oldest first.
func (s *Store) List(ctx context.Context, app customformat.App) (ps []Profile, err error) {
	err = s.read(ctx, func(ctx context.Context, tx bun.Tx) error {
		ps, err = load(ctx, tx, false, func(q *bun.SelectQuery) *bun.SelectQuery { return q.Where("p.app = ?", app) })
		return err
	})
	return ps, err
}

// Formats returns the custom formats to build a profile from: the user's own
// and those of the guides named. Name only the profile's guide, or for a new
// one the default guide, unless the user chose to mix them.
func (s *Store) Formats(ctx context.Context, app customformat.App, guides ...customformat.Origin) ([]customformat.Format, error) {
	origins := append([]customformat.Origin{customformat.User}, guides...)
	var fs []customformat.Format
	err := s.db.NewSelect().Model(&fs).Where("app = ? AND origin IN (?)", app, bun.List(origins)).Order("id").Scan(ctx)
	return fs, err
}

// Tx is a transaction that holds the shared profile lock. Every write to a
// profile or an assignment goes through one.
//
// Locks are taken in one order everywhere, or two approvals could wait for
// each other: first the guide sources (TRaSH, then Dictionarry), then this
// lock, then profile rows by ID. A guide's approval holds its own source, and
// the formats it writes, before it gets here. So whoever adds a format to a
// profile must hold every source first, and an approval may only write score
// rows of its own guide's formats: Save writes nothing but differences.
type Tx struct {
	db bun.IDB
}

// Lock takes the shared profile lock until the transaction ends. The caller
// already holds the guide sources it needs and mustn't lock more after this.
func Lock(ctx context.Context, tx bun.IDB) (*Tx, error) {
	if _, err := tx.ExecContext(ctx, "LOCK TABLE quality_profiles IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return nil, fmt.Errorf("lock quality profiles: %w", err)
	}
	return &Tx{db: tx}, nil
}

// lockSources keeps guide approvals out, so that the formats a profile
// refers to can't change or go while it is saved. Like the guide package it
// makes the row first, or a guide's first approval would go unnoticed.
func lockSources(ctx context.Context, tx bun.IDB) error {
	for _, g := range customformat.Guides {
		if _, err := tx.ExecContext(ctx, "INSERT INTO guide_sources (guide) VALUES (?) ON CONFLICT (guide) DO NOTHING", g); err != nil {
			return fmt.Errorf("lock %s: %w", g.Name(), err)
		}
		if _, err := tx.ExecContext(ctx, "SELECT 1 FROM guide_sources WHERE guide = ? FOR UPDATE", g); err != nil {
			return fmt.Errorf("lock %s: %w", g.Name(), err)
		}
	}
	return nil
}

func (s *Store) write(ctx context.Context, fn func(context.Context, *Tx) error) error {
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if err := lockSources(ctx, tx); err != nil {
			return err
		}
		t, err := Lock(ctx, tx)
		if err != nil {
			return err
		}
		return fn(ctx, t)
	})
}

// All returns every profile, by ID, with its row locked.
func (t *Tx) All(ctx context.Context) ([]Profile, error) { return load(ctx, t.db, true, nil) }

// Get returns one profile with its row locked, or ErrNotFound.
func (t *Tx) Get(ctx context.Context, id uuid.UUID) (Profile, error) {
	return one(load(ctx, t.db, true, byID(id)))
}

// Following returns the profiles that follow a guide's template, locked.
func (t *Tx) Following(ctx context.Context, guide customformat.Origin, app customformat.App, guideID string) ([]Profile, error) {
	return load(ctx, t.db, true, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("p.origin = ? AND p.app = ? AND p.guide_id = ?", guide, app, guideID)
	})
}

// FormatsByID returns the stored formats with these IDs.
func (t *Tx) FormatsByID(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]customformat.Format, error) {
	out := map[uuid.UUID]customformat.Format{}
	if len(ids) == 0 {
		return out, nil
	}
	var fs []customformat.Format
	if err := t.db.NewSelect().Model(&fs).Where("id IN (?)", bun.List(ids)).Scan(ctx); err != nil {
		return nil, fmt.Errorf("read custom formats: %w", err)
	}
	for _, f := range fs {
		out[f.ID] = f
	}
	return out, nil
}

func (p Profile) formatIDs() []uuid.UUID {
	ids := map[uuid.UUID]bool{}
	for _, s := range p.Scores {
		ids[s.FormatID] = true
	}
	for _, c := range p.Choices {
		for _, id := range c.Formats {
			ids[id] = true
		}
	}
	return slices.SortedFunc(maps.Keys(ids), compareIDs)
}

// Resolve works out an unsaved profile's overlaps, without checking the rest.
func (t *Tx) Resolve(ctx context.Context, p Profile) (Profile, error) {
	p.normalize()
	formats, err := t.FormatsByID(ctx, p.formatIDs())
	if err != nil {
		return Profile{}, err
	}
	p.Overlaps = DetectOverlaps(p, formats)
	return p, nil
}

// Create stores a new profile. It gives it an ID if it has none.
func (t *Tx) Create(ctx context.Context, p Profile) (Profile, error) {
	p = p.Clone()
	if p.ID == uuid.Nil {
		p.ID = db.NewID()
	}
	return t.save(ctx, Profile{ID: p.ID}, p)
}

// Save stores a changed profile: it works out the overlaps, checks the whole
// and writes what is different. The result is the profile as stored. An
// unchanged one keeps its Revision.
func (t *Tx) Save(ctx context.Context, p Profile) (Profile, error) {
	old, err := t.Get(ctx, p.ID)
	if err != nil {
		return Profile{}, err
	}
	if p.Revision != old.Revision {
		return Profile{}, ErrStale
	}
	return t.save(ctx, old, p.Clone())
}

// save writes p over old; old.Revision is 0 for a new profile.
func (t *Tx) save(ctx context.Context, old, p Profile) (Profile, error) {
	if old.Revision > 0 && p.App != old.App {
		return Profile{}, refuse("a profile can't move from %s to %s", old.App.Name(), p.App.Name())
	}
	p.normalize()
	formats, err := t.FormatsByID(ctx, slices.Concat(old.formatIDs(), p.formatIDs()))
	if err != nil {
		return Profile{}, err
	}
	if p.Guide, err = builtOn(old, p, formats); err != nil {
		return Profile{}, err
	}
	for _, c := range p.Choices {
		for _, id := range c.Formats {
			if f, ok := formats[id]; !ok || f.App != p.App {
				return Profile{}, refuse("a choice between overlapping formats names one that doesn't exist in %s", p.App.Name())
			}
		}
	}
	if err := p.validateChoices(); err != nil {
		return Profile{}, refuse("%v", err)
	}
	p.Overlaps = DetectOverlaps(p, formats)
	if err := p.Check(formats); err != nil {
		return Profile{}, refuse("quality profile %q: %v", p.EffectiveName(), err)
	}
	if err := checkNewChoices(old, p); err != nil {
		return Profile{}, err
	}
	p.Revision = old.Revision
	if old.Revision > 0 && same(old, p) {
		return old, nil
	}
	p.Revision++
	row := rowOf(p)
	if old.Revision == 0 {
		_, err = t.db.NewInsert().Model(&row).Exec(ctx)
	} else {
		_, err = t.db.NewUpdate().Model(&row).WherePK().Exec(ctx)
	}
	if err != nil {
		return Profile{}, fmt.Errorf("save quality profile %q: %w", p.EffectiveName(), err)
	}
	if err := t.saveScores(ctx, old, p); err != nil {
		return Profile{}, fmt.Errorf("save the scores of %q: %w", p.EffectiveName(), err)
	}
	if err := t.saveChoices(ctx, old, p); err != nil {
		return Profile{}, fmt.Errorf("save the overlap choices of %q: %w", p.EffectiveName(), err)
	}
	return p, nil
}

// builtOn says which guide p is built on, and refuses to move it to the
// other. That needs a preview of everything that changes, which doesn't exist
// yet. It holds across saves: neither emptying a profile first, nor mixing
// the guides and then dropping the first, is a way around it.
func builtOn(old, p Profile, formats map[uuid.UUID]customformat.Format) (customformat.Origin, error) {
	uses := p.GuidesUsed(formats)
	on := old.Guide
	switch {
	case on != "":
	case p.Origin.IsGuide():
		on = p.Origin
	case len(uses) > 1 && p.Prefer.IsGuide():
		on = p.Prefer
	case len(uses) > 0:
		on = uses[0]
	}
	if (p.Origin.IsGuide() && p.Origin != on) || (len(uses) > 0 && !slices.Contains(uses, on)) {
		other := uses[0]
		if p.Origin.IsGuide() {
			other = p.Origin
		}
		return "", refuse("quality profile %q is built on %s and can't be switched to %s yet: that needs a preview of what changes. Make a new profile from %[3]s instead", old.EffectiveName(), on.Name(), other.Name())
	}
	return on, nil
}

// Recalculate works out every profile's overlaps again. Whoever changes a
// format's conditions outside a guide approval must call it in the same
// transaction, after locking the guide sources and before committing.
func (t *Tx) Recalculate(ctx context.Context) error {
	ps, err := t.All(ctx)
	if err != nil {
		return err
	}
	for _, p := range ps {
		if _, err := t.Save(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

func same(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(x) == string(y)
}

func (t *Tx) saveScores(ctx context.Context, old, p Profile) error {
	for _, s := range old.Scores {
		if p.ScoreOf(s.FormatID) == nil {
			if _, err := t.db.NewDelete().Model((*scoreRow)(nil)).Where("profile_id = ? AND format_id = ?", p.ID, s.FormatID).Exec(ctx); err != nil {
				return err
			}
		}
	}
	var added []scoreRow
	for _, s := range p.Scores {
		row := scoreRow{ProfileID: p.ID, FormatID: s.FormatID, App: p.App, Guide: s.Guide, User: s.User, WizardQuestion: s.WizardQuestion}
		switch was := old.ScoreOf(s.FormatID); {
		case was == nil:
			added = append(added, row)
		case !reflect.DeepEqual(*was, s):
			if _, err := t.db.NewUpdate().Model(&row).Column("guide_score", "user_score", "wizard_question").WherePK().Exec(ctx); err != nil {
				return err
			}
		}
	}
	if len(added) == 0 {
		return nil
	}
	_, err := t.db.NewInsert().Model(&added).Exec(ctx)
	return err
}

func (t *Tx) saveChoices(ctx context.Context, old, p Profile) error {
	if same(old.Choices, p.Choices) {
		return nil
	}
	if _, err := t.db.NewDelete().Model((*choiceRow)(nil)).Where("profile_id = ?", p.ID).Exec(ctx); err != nil {
		return err
	}
	var rows []choiceRow
	for _, c := range p.Choices {
		id := db.NewID()
		for _, f := range c.Formats {
			rows = append(rows, choiceRow{ProfileID: p.ID, FormatID: f, App: p.App, ChoiceID: id, Scoring: slices.Contains(c.Scoring, f)})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	_, err := t.db.NewInsert().Model(&rows).Exec(ctx)
	return err
}

// SaveGuideLayer writes only the link, name and settings a guide owns, and
// checks that the user's edits still work with them. Scores and overlaps
// follow once the guide's formats are final, with Save.
func (t *Tx) SaveGuideLayer(ctx context.Context, p Profile) (Profile, error) {
	err := p.Settings.Validate()
	if err == nil && strings.TrimSpace(p.EffectiveName()) == "" {
		err = errors.New("the profile has no name")
	}
	if err == nil {
		if err = p.Effective().Validate(); err == nil {
			err = p.Effective().ValidateLimits(p.App)
		}
		if err != nil && p.Edits != nil {
			err = fmt.Errorf("with your changes: %w. Change or clear yours first", err)
		}
	}
	if err != nil {
		return Profile{}, refuse("quality profile %q can't take this update: %v", p.EffectiveName(), err)
	}
	p.Revision++
	row := rowOf(p)
	res, err := t.db.NewUpdate().Model(&row).Column("guide_id", "name", "settings", "revision", "updated_at").
		Where("id = ? AND revision = ?", p.ID, p.Revision-1).Exec(ctx)
	if err != nil {
		return Profile{}, fmt.Errorf("save quality profile %q: %w", p.EffectiveName(), err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return Profile{}, errors.Join(ErrStale, err)
	}
	return p, nil
}

// GuardFormat refuses when a profile still uses the format, whether through
// a score of the guide's or the user's, an overlap choice, or the user
// turning it on or off in a group.
func (t *Tx) GuardFormat(ctx context.Context, format uuid.UUID) error {
	ps, err := load(ctx, t.db, true, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where(`EXISTS (SELECT 1 FROM quality_profile_scores s WHERE s.profile_id = p.id AND s.format_id = ?0)
			OR EXISTS (SELECT 1 FROM quality_profile_choices c WHERE c.profile_id = p.id AND c.format_id = ?0)
			OR EXISTS (SELECT 1 FROM jsonb_array_elements(p.group_uses) g WHERE g->'on' @> to_jsonb(?0::text) OR g->'off' @> to_jsonb(?0::text))`, format)
	})
	if err != nil || len(ps) == 0 {
		return err
	}
	formats, err := t.FormatsByID(ctx, []uuid.UUID{format})
	if err != nil {
		return err
	}
	var uses []string
	for _, p := range ps {
		how := "you turned it on or off in a format group"
		if s := p.ScoreOf(format); s != nil && s.User != nil {
			how = fmt.Sprintf("you gave it %d points", *s.User)
		} else if slices.ContainsFunc(p.Choices, func(c Choice) bool { return slices.Contains(c.Formats, format) }) {
			how = "you chose whether it scores in an overlap"
		} else if s != nil {
			how = "the guide scores it"
		}
		uses = append(uses, fmt.Sprintf("%q (%s)", p.EffectiveName(), how))
	}
	return refuse("custom format %q can't be removed while quality profiles use it: %s. Clear it there first", formats[format].Effective().Name, strings.Join(uses, ", "))
}

// Create stores a profile built by hand. Without Prefer it gets the current
// default guide. Its scores are the user's own.
func (s *Store) Create(ctx context.Context, p Profile) (Profile, error) {
	if p.Origin != customformat.User || len(p.Groups) > 0 || slices.ContainsFunc(p.Scores, func(x Score) bool { return x.Guide != nil }) {
		return Profile{}, errors.New("a profile with anything from a guide is made by guidesync.Service")
	}
	p, err := s.WithPrefer(ctx, p)
	if err != nil {
		return Profile{}, err
	}
	err = s.write(ctx, func(ctx context.Context, t *Tx) error {
		p, err = t.Create(ctx, p)
		return err
	})
	if err != nil {
		return Profile{}, err
	}
	return p, nil
}

// WithPrefer fills in Prefer if the user hasn't chosen: the profile's own guide, or
// the current default guide.
func (s *Store) WithPrefer(ctx context.Context, p Profile) (Profile, error) {
	switch {
	case p.Prefer != "":
	case p.Origin.IsGuide():
		p.Prefer = p.Origin
	default:
		g, _, err := s.defaultGuide(ctx)
		if err != nil {
			return p, err
		}
		p.Prefer = g
	}
	return p, nil
}

// Update changes one profile. change gets it as it is now, with every guide
// approval and other edit held off until it is saved, so concurrent updates
// all take effect. It may change what is the user's: for a profile that
// follows a guide that is Edits, Delay, the User scores, Prefer, MixGuides and Choices.
func (s *Store) Update(ctx context.Context, id uuid.UUID, change func(*Profile) error) (p Profile, err error) {
	err = s.write(ctx, func(ctx context.Context, t *Tx) error {
		old, err := t.Get(ctx, id)
		if err != nil {
			return err
		}
		next := old.Clone()
		if err := change(&next); err != nil {
			return err
		}
		next.ID, next.Revision = old.ID, old.Revision
		if err := keepsGuideLayer(old, next); err != nil {
			return err
		}
		p, err = t.Save(ctx, next)
		return err
	})
	if err != nil {
		return Profile{}, err
	}
	return p, nil
}

func sameGroups(a, b []GroupUse) bool { return len(a)+len(b) == 0 || same(a, b) }

func keepsGuideLayer(old, p Profile) error {
	if p.Origin != old.Origin || p.GuideID != old.GuideID || !sameGroups(old.Groups, p.Groups) {
		return errors.New("a profile's guide and groups are changed by guidesync.Service")
	}
	if old.Origin.IsGuide() && (p.Name != old.Name || !same(old.Settings, p.Settings)) {
		return errors.New("the guide's own name and settings can't be edited; put changes in Edits")
	}
	if !maps.Equal(old.guideScores(), p.guideScores()) {
		return errors.New("the guide's own scores can't be edited; set the user's with SetScore")
	}
	return nil
}

func (p Profile) guideScores() map[uuid.UUID]int {
	m := map[uuid.UUID]int{}
	for _, s := range p.Scores {
		if s.Guide != nil {
			m[s.FormatID] = *s.Guide
		}
	}
	return m
}

// SameGuideLayer reports whether two versions of a profile have the same from
// the guides: the name and settings if it follows one, and the guide scores.
func SameGuideLayer(a, b Profile) bool {
	return a.Origin == b.Origin && a.GuideID == b.GuideID && maps.Equal(a.guideScores(), b.guideScores()) &&
		(!a.Origin.IsGuide() || (a.Name == b.Name && same(a.Settings, b.Settings)))
}

// SameOverlaps reports whether two versions of a profile settle the same
// overlaps the same way.
func SameOverlaps(a, b Profile) bool {
	return slices.EqualFunc(a.Overlaps, b.Overlaps, func(x, y Overlap) bool {
		return x.ByUser == y.ByUser && x.LeavesOut == y.LeavesOut && slices.Equal(x.Formats, y.Formats) && slices.Equal(x.Scoring, y.Scoring)
	})
}

// Detach stops a profile from following its guide. It keeps what is in use
// now, the guide's scores included, as the user's own.
func (s *Store) Detach(ctx context.Context, id uuid.UUID) (p Profile, err error) {
	err = s.write(ctx, func(ctx context.Context, t *Tx) error {
		old, err := t.Get(ctx, id)
		if err != nil {
			return err
		}
		next := old.Clone()
		next.Name, next.Settings, next.Edits = old.EffectiveName(), old.Effective(), nil
		next.Origin, next.GuideID, next.Groups = customformat.User, "", nil
		for i, s := range next.Scores {
			v := s.Value()
			next.Scores[i] = Score{FormatID: s.FormatID, User: &v}
		}
		p, err = t.Save(ctx, next)
		return err
	})
	if err != nil {
		return Profile{}, err
	}
	return p, nil
}

// Delete removes a profile nothing uses. A guide update never brings it back.
func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	return s.write(ctx, func(ctx context.Context, t *Tx) error {
		p, err := t.Get(ctx, id)
		if err != nil {
			return err
		}
		var libs []metadata.Library
		if err := t.db.NewRaw("SELECT library FROM library_profiles WHERE profile_id = ? ORDER BY library", id).Scan(ctx, &libs); err != nil {
			return err
		}
		n, err := t.db.NewSelect().Table("title_profiles").Where("profile_id = ?", id).Count(ctx)
		if err != nil {
			return err
		}
		var uses []string
		for _, l := range libs {
			uses = append(uses, "it is the default of "+libraryNames[l])
		}
		switch {
		case n == 1:
			uses = append(uses, "1 title uses it")
		case n > 1:
			uses = append(uses, fmt.Sprintf("%d titles use it", n))
		}
		if len(uses) > 0 {
			return refuse("quality profile %q can't be deleted: %s. Give them another profile first", p.EffectiveName(), strings.Join(uses, " and "))
		}
		_, err = t.db.NewDelete().Model((*profileRow)(nil)).Where("id = ?", id).Exec(ctx)
		return err
	})
}

// GuidesUsed are the guides a profile takes anything from. Prefer doesn't say
// that: it only settles overlaps, and a profile built by hand always has one.
// It works for unsaved profiles too, which have no Guide yet.
func (s *Store) GuidesUsed(ctx context.Context, p Profile) ([]customformat.Origin, error) {
	formats, err := (&Tx{db: s.db}).FormatsByID(ctx, p.formatIDs())
	if err != nil {
		return nil, err
	}
	return p.GuidesUsed(formats), nil
}
