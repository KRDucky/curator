package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

// StoredTitles gives the provider's description of a title that Curator
// already has, without asking the provider; *metadata.Service has it.
type StoredTitles interface {
	Stored(ctx context.Context, kind metadata.Kind, id metadata.ID) (t metadata.Title, found bool, err error)
}

// ServiceConfig is what a Service needs. DB and Metadata are required.
type ServiceConfig struct {
	DB       *db.DB
	Metadata StoredTitles
	Anime    library.AnimeLists // nil: no anime lists
	// Blocked reads the "Never grab" list; nil: there is none yet.
	Blocked func(ctx context.Context) ([]Blocked, error)
	Now     func() time.Time // default time.Now
}

// Service decides on releases for the library's titles. It reads everything a
// decision goes by from the database and leaves the judging to the Engine. A
// real decision and a test take the same path; only a real one is stored.
//
// It grabs nothing: a Grabbed decision is for the caller to act on.
type Service struct {
	cfg      ServiceConfig
	db       *bun.DB
	store    *Store
	library  *library.Store
	items    *metadata.Store
	profiles *profile.Store
	fixes    *customformat.Store
}

// NewService returns a service on cfg.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.DB == nil || cfg.Metadata == nil {
		return nil, errors.New("decision service: a database and stored metadata are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, db: cfg.DB.Bun, store: NewStore(cfg.DB), library: library.NewStore(cfg.DB), items: metadata.NewStore(cfg.DB),
		// It only reads profiles, and the default guide is for new ones.
		profiles: profile.NewStore(cfg.DB, nil), fixes: customformat.NewStore(cfg.DB)}, nil
}

// Request asks for decisions on releases for one title.
type Request struct {
	TitleID uuid.UUID
	// Want are the episodes looked for; none for whatever the releases hold.
	Want     []uuid.UUID
	Releases []Release
}

// Decide judges each release and stores the decisions, all or none.
func (s *Service) Decide(ctx context.Context, r Request) ([]Record, error) {
	c, err := s.forTitle(ctx, r.TitleID)
	if err != nil {
		return nil, err
	}
	ds := make([]Decision, len(r.Releases))
	for i, rel := range r.Releases {
		if ds[i], err = c.decide(ctx, rel, r.Want); err != nil {
			return nil, err
		}
	}
	return s.store.Save(ctx, ds...)
}

// TestRequest is a release for the tester. Give the title, or only a library
// to test its rules alone.
type TestRequest struct {
	Release Release
	TitleID uuid.UUID
	Want    []uuid.UUID // with a title only
	Library metadata.Library
}

// Test judges a release as Decide does, and changes nothing: the decision
// isn't stored, no job is queued and no provider is asked.
func (s *Service) Test(ctx context.Context, r TestRequest) (Decision, error) {
	if r.TitleID == uuid.Nil {
		c, err := s.forLibrary(ctx, r.Library)
		if err != nil {
			return Decision{}, err
		}
		return c.decide(ctx, r.Release, r.Want)
	}
	c, err := s.forTitle(ctx, r.TitleID)
	if err != nil {
		return Decision{}, err
	}
	if r.Library != "" && r.Library != c.title.Library {
		return Decision{}, &Refused{fmt.Sprintf("%s isn't in the %s library", c.title.Name, r.Library)}
	}
	return c.decide(ctx, r.Release, r.Want)
}

// Override grabs a release despite its decision, and stores that with the
// user's reason. The release is judged again first, by what Curator knows now:
// it may have turned out to be another title's since.
func (s *Service) Override(ctx context.Context, id uuid.UUID, reason string) (Record, error) {
	old, err := s.store.Get(ctx, id)
	if err != nil {
		return Record{}, err
	}
	if old.Verdict == Override {
		return Record{}, &Refused{"This was overridden already"}
	}
	c, err := s.forTitle(ctx, old.TitleID)
	if errors.Is(err, library.ErrNoTitle) {
		return Record{}, &Refused{fmt.Sprintf("This can't be overridden: %s isn't in the library any more", old.Title)}
	}
	if err != nil {
		return Record{}, err
	}
	d, err := c.decide(ctx, old.Release.release(old.Identity.IDs), old.Want)
	if err != nil {
		return Record{}, err
	}
	if d, err = Overrule(d, reason, s.cfg.Now()); err != nil {
		return Record{}, err
	}
	rs, err := s.store.save(ctx, id, d)
	if db.IsUniqueViolation(err) {
		return Record{}, &Refused{"This was overridden already"}
	}
	if err != nil {
		return Record{}, err
	}
	return rs[0], nil
}

// release is the release a trace is of, as the indexer gave it.
func (t ReleaseTrace) release(ids []IDTrace) Release {
	r := Release{Name: t.Name, Size: t.Size, Protocol: t.Protocol, Indexer: t.Indexer, Hash: t.Hash, Flags: t.Flags}
	if t.Published != nil {
		r.Published = *t.Published
	}
	for _, k := range t.Stated {
		if l, ok := language.ByKey(k); ok {
			r.Languages = append(r.Languages, l)
		}
	}
	for _, id := range ids {
		if id.From == fromIndexer {
			r.IDs = append(r.IDs, metadata.ID{Provider: id.Provider, Value: id.Value})
		}
	}
	return r
}

// judge has the rules and the title that releases are judged by.
type judge struct {
	s      *Service
	engine *Engine
	lib    metadata.Library
	title  *Title // nil for a library alone
	files  []File
	notes  []string
}

func (j *judge) decide(ctx context.Context, r Release, want []uuid.UUID) (Decision, error) {
	in := Input{Release: r, Library: j.lib, Want: want, Files: j.files, Notes: j.notes, Now: j.s.cfg.Now()}
	if j.title != nil {
		t := *j.title
		var err error
		if t.Owners, err = j.s.owners(ctx, t, r); err != nil {
			return Decision{}, err
		}
		in.Title = &t
	}
	return j.engine.Decide(in)
}

func (s *Service) forLibrary(ctx context.Context, lib metadata.Library) (*judge, error) {
	if !slices.Contains(metadata.Libraries, lib) {
		return nil, &Refused{"Pick a title or a library to test the release against"}
	}
	defaults, err := s.profiles.LibraryDefaults(ctx)
	if err != nil {
		return nil, err
	}
	id, ok := defaults[lib]
	if !ok {
		return nil, &Refused{fmt.Sprintf("The %s library has no default quality profile", lib)}
	}
	p, err := s.profiles.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.judge(ctx, lib, p, profile.ByLibrary)
}

func (s *Service) forTitle(ctx context.Context, id uuid.UUID) (*judge, error) {
	row, err := s.library.Title(ctx, id)
	if err != nil {
		return nil, err
	}
	p, by, err := s.profiles.ForTitle(ctx, id)
	if errors.Is(err, profile.ErrNotFound) {
		return nil, &Refused{fmt.Sprintf("%s has no quality profile, and neither has its library", row.Name)}
	}
	if err != nil {
		return nil, err
	}
	j, err := s.judge(ctx, row.Library, p, by)
	if err != nil {
		return nil, err
	}
	t := &Title{Title: row}
	item, err := s.items.Get(ctx, row.ItemID)
	if err != nil {
		return nil, err
	}
	t.IDs = item.IDs
	gone, err := s.items.Rejections(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	for _, g := range gone {
		t.Removed = append(t.Removed, g.ID)
	}
	note, err := s.describe(ctx, t, j.engine.rules.Anime)
	if err != nil {
		return nil, err
	}
	if note != "" {
		j.notes = append(j.notes, note)
	}
	if row.Kind == metadata.Series {
		if t.Episodes, err = s.library.Episodes(ctx, id); err != nil {
			return nil, err
		}
		if t.Films, err = s.library.LinkedFilms(ctx, id); err != nil {
			return nil, err
		}
	}
	for _, lib := range metadata.Libraries {
		if lib.Kind() == row.Kind {
			more, err := s.library.Titles(ctx, lib)
			if err != nil {
				return nil, err
			}
			t.Others = append(t.Others, more...)
		}
	}
	files, err := s.library.Files(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		j.files = append(j.files, fileFrom(f))
	}
	j.title = t
	return j, nil
}

// fileFrom is a recorded file as the engine takes it. Curator doesn't store
// yet how a file was processed.
func fileFrom(f library.MediaFile) File {
	out := File{ID: f.ID, Path: f.Path, Release: f.ReleaseName, Size: f.Size, Episodes: f.EpisodeIDs}
	var parsed library.ParsedFile
	if json.Unmarshal(f.Parsed, &parsed) == nil {
		if _, ok := quality.ByKey(parsed.Quality); ok {
			out.Quality = parsed.Quality
		}
	}
	if i := f.Probed(); i != nil && i.Video != nil {
		out.Probe = &Probe{Width: i.Video.Width, Height: i.Video.Height, Codec: i.Video.Codec}
	}
	if !f.MissingSince.IsZero() {
		out.Gone = "missing since " + f.MissingSince.UTC().Format(time.DateOnly)
	}
	return out
}

// describe adds what the providers say about a title, from Curator's stored
// copies: its names in every language, its original language, running time.
// note says what isn't known of it.
func (s *Service) describe(ctx context.Context, t *Title, anime *animelists.Index) (note string, err error) {
	info, found, err := s.cfg.Metadata.Stored(ctx, t.Kind, t.Source())
	if err != nil {
		return "", err
	}
	own := found
	if !own {
		info = metadata.Title{Kind: t.Kind, Name: t.Name, Year: t.Year}
	}
	for _, id := range t.IDs {
		if id == t.Source() || !s.wholeTitle(*t, id, anime) {
			continue
		}
		more, ok, err := s.cfg.Metadata.Stored(ctx, t.Kind, id)
		if err != nil {
			return "", err
		}
		if !ok {
			continue
		}
		found = true
		info.Aliases = append(slices.Clone(info.Aliases), more.Aliases...)
		if more.OriginalName != "" {
			info.Aliases = append(info.Aliases, metadata.AltTitle{Name: more.OriginalName, Language: more.OriginalLanguage, Type: metadata.AltNative})
		}
		info.Aliases = append(info.Aliases, metadata.AltTitle{Name: more.Name, Type: metadata.AltSynonym})
		if info.OriginalLanguage == "" {
			info.OriginalLanguage = more.OriginalLanguage
		}
		if info.Runtime == 0 {
			info.Runtime = more.Runtime
		}
		if info.Year == 0 {
			info.Year = more.Year
		}
	}
	t.Info = info
	return missingNote(info, t.SourceProvider, own, found), nil
}

// missingNote says what Curator doesn't know of a title once every provider's
// copy was looked at, "" for nothing. own is whether there's a copy from the
// provider the title is from, found whether there's any.
func missingNote(info metadata.Title, source metadata.Provider, own, found bool) string {
	if !found {
		return "Curator has no stored metadata for this title, so its other names, original language and running time weren't known"
	}
	var out, missing []string
	if !own {
		out = append(out, fmt.Sprintf("Curator has no stored metadata from %s for this title, so its details are from other providers", source.Name()))
	}
	if info.OriginalLanguage == "" {
		missing = append(missing, "original language")
	}
	if info.Runtime == 0 {
		missing = append(missing, "running time")
	}
	if len(missing) > 0 {
		out = append(out, "The stored metadata for this title doesn't have its "+strings.Join(missing, " or "))
	}
	return strings.Join(out, ". ")
}

// wholeTitle reports whether an ID's names are the title's. An anime provider
// lists every season of a series apart: "Frieren Season 2" isn't a name of the
// series, and taking it for one would file its first episode under season 1.
func (s *Service) wholeTitle(t Title, id metadata.ID, anime *animelists.Index) bool {
	if id.Provider.OnePerTitle(t.Kind) {
		return true
	}
	if anime == nil {
		return false
	}
	for _, m := range anime.Lookup(t.Kind, id) {
		if m.TVDB != nil && m.TVDB.Offset == 0 && (m.TVDB.Season.Absolute || m.TVDB.Season.Number == 1) {
			return true
		}
	}
	return false
}

// owners finds the other titles that a release's IDs belong to.
func (s *Service) owners(ctx context.Context, t Title, r Release) ([]Owner, error) {
	var out []Owner
	for _, i := range idsOf(r) {
		id := metadata.ID{Provider: i.Provider, Value: i.Value}
		if slices.Contains(t.IDs, id) || id.Check() != nil {
			continue
		}
		item, err := s.items.Find(ctx, t.Kind, id)
		if errors.Is(err, metadata.ErrUnknownItem) || err == nil && item.ID == t.ItemID {
			continue
		}
		if err != nil {
			return nil, err
		}
		o := Owner{ID: id, Name: "another title"}
		if k := slices.IndexFunc(t.Others, func(o library.Title) bool { return o.ItemID == item.ID }); k >= 0 {
			o.Name = t.Others[k].Name
		} else if info, ok, err := s.cfg.Metadata.Stored(ctx, t.Kind, id); err != nil {
			return nil, err
		} else if ok {
			o.Name = info.Name
		}
		out = append(out, o)
	}
	return out, nil
}

// judge prepares the rules of a profile.
func (s *Service) judge(ctx context.Context, lib metadata.Library, p profile.Profile, by profile.AssignedBy) (*judge, error) {
	r := Rules{Profile: p, AssignedBy: by}
	j := &judge{s: s, lib: lib}
	guides, err := s.profiles.GuidesUsed(ctx, p)
	if err != nil {
		return nil, err
	}
	all, err := s.profiles.Formats(ctx, p.App, guides...)
	if err != nil {
		return nil, err
	}
	for _, f := range all {
		if p.ScoreOf(f.ID) != nil {
			r.Formats = append(r.Formats, f)
		}
	}
	off, note, err := s.fixes.FixesOff(ctx)
	if err != nil {
		return nil, err
	}
	r.FixesOff = off
	if note != "" {
		j.notes = append(j.notes, note)
	}
	if r.Sizes, err = s.sizes(ctx, lib, p); err != nil {
		return nil, err
	}
	if s.cfg.Blocked != nil {
		if r.Blocked, err = s.cfg.Blocked(ctx); err != nil {
			return nil, err
		}
	}
	if s.cfg.Anime != nil {
		ix, why := s.cfg.Anime.Index()
		r.Anime = ix
		if ix == nil && lib.Anime() {
			j.notes = append(j.notes, "The anime lists weren't used: "+why)
		}
	}
	if j.engine, err = NewEngine(r); err != nil {
		return nil, err
	}
	return j, nil
}

// sizes picks the size limits for a profile from its guide's accepted ones:
// the set its template names, or else the guide's for this kind of library. A
// profile that uses no guide has none.
func (s *Service) sizes(ctx context.Context, lib metadata.Library, p profile.Profile) (guide.QualitySizes, error) {
	from := p.Guide
	if p.Origin.IsGuide() {
		from = p.Origin
	}
	var none guide.QualitySizes
	if !from.IsGuide() {
		return none, nil
	}
	var rows []guide.Accepted
	if err := s.db.NewSelect().Model(&rows).Where("guide = ? AND app = ?", from, p.App).
		WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Where("item = ?", guide.ItemQualitySizes).WhereOr("item = ? AND item_id = ?", guide.ItemProfile, p.GuideID)
		}).Order("item", "item_id").Scan(ctx); err != nil {
		return none, fmt.Errorf("read the size limits: %w", err)
	}
	named := ""
	var sets []guide.QualitySizes
	for _, r := range rows {
		var err error
		if r.Kind == guide.ItemProfile {
			var t guide.Profile
			err = json.Unmarshal(r.Content, &t)
			named = t.QualitySizes
		} else {
			var q guide.QualitySizes
			err = json.Unmarshal(r.Content, &q)
			sets = append(sets, q)
		}
		if err != nil {
			return none, fmt.Errorf("read the accepted %s %s: %w", r.Kind, r.ItemID, err)
		}
	}
	for _, q := range sets {
		if named != "" && q.GuideID == named {
			return q, nil
		}
	}
	// TRaSH names its sets by what they are for, Dictionarry by the app.
	want := []string{"series", "sonarr"}
	switch lib {
	case metadata.LibraryAnime:
		want = []string{"anime", "sonarr"}
	case metadata.LibraryMovies:
		want = []string{"movie", "radarr"}
	case metadata.LibraryAnimeMovies:
		want = []string{"anime", "radarr"}
	}
	for _, name := range want {
		for _, q := range sets {
			if strings.EqualFold(q.Name, name) {
				return q, nil
			}
		}
	}
	return none, nil
}
