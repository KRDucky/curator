package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata/provider"
	"github.com/KRDucky/curator/internal/secrets"
)

// The provider clients as the Service uses them. Each client package
// (tmdb, tvdb, anilist) satisfies its interface; tests use fakes. Only
// Curator's own types cross this line.

// TMDBClient is what Service needs from *tmdb.Client.
type TMDBClient interface {
	// Language is the language every call is made in, e.g. "en-US".
	Language() string
	SearchKind(ctx context.Context, kind Kind, query string, year int) ([]SearchResult, error)
	FindIMDb(ctx context.Context, imdbID string) ([]SearchResult, error)
	Series(ctx context.Context, id string) (*Title, error)
	Movie(ctx context.Context, id string) (*Title, error)
	Season(ctx context.Context, seriesID string, number int) (*Season, error)
	EpisodeGroup(ctx context.Context, groupID string) (Ordering, []Season, error)
	Changes(ctx context.Context, kind Kind, start, end time.Time) ([]string, error)
}

// TVDBClient is what Service needs from *tvdb.Client.
type TVDBClient interface {
	SearchKind(ctx context.Context, kind Kind, query string, year int, lang string) ([]SearchResult, error)
	FindByRemoteID(ctx context.Context, remoteID string) ([]SearchResult, error)
	Series(ctx context.Context, id, lang string) (*Title, error)
	Movie(ctx context.Context, id, lang string) (*Title, error)
	Episodes(ctx context.Context, id, seasonType, lang string) ([]Season, error)
	Updated(ctx context.Context, kind Kind, since time.Time) ([]string, error)
}

// AniListClient is what Service needs from *anilist.Client.
type AniListClient interface {
	SearchKind(ctx context.Context, kind Kind, query string) ([]SearchResult, error)
	Title(ctx context.Context, id string) (Title, error)
}

// Keys says whether a provider key is set; *secrets.Store satisfies it.
type Keys interface {
	Status(ctx context.Context, n secrets.Name) (secrets.Source, error)
}

// AnimeIDs answers "which other IDs do the anime mapping lists give this
// title" (package mappings). note says why there are none when the lists
// can't answer (not downloaded yet), or names an override that applied.
type AnimeIDs interface {
	OtherIDs(kind Kind, id ID) (ids []ID, note string)
}

// DefaultTMDBLanguage is the language TMDB is asked in unless its client is
// given another.
const DefaultTMDBLanguage = "en-US"

// AnimeListsSource is the source recorded for IDs from the mapping lists.
const AnimeListsSource = "anime-lists"

// Cache lifetimes. refresh is when Curator fetches again; expire is when a
// copy may no longer be used at all.
type cachePolicy struct{ refresh, expire time.Duration }

const day = 24 * time.Hour

var (
	// Titles and episodes per provider. TMDB's terms allow 6 months.
	titlePolicy = map[Provider]cachePolicy{
		TMDB:    {7 * day, 180 * day},
		TVDB:    {7 * day, 365 * day},
		AniList: {3 * day, 90 * day},
	}
	searchPolicy = cachePolicy{6 * time.Hour, day}
)

// ServiceConfig builds a Service.
type ServiceConfig struct {
	Store   *Store // required
	Keys    Keys   // required
	TMDB    TMDBClient
	TVDB    TVDBClient
	AniList AniListClient
	Anime   AnimeIDs // nil: no mapping-list IDs
	// Language is the ISO 639-1 language for TVDB names and overviews;
	// "" means English. TMDB uses its client's own language.
	Language string
	// TMDBLanguage is the language of the stored TMDB copies to read when
	// there's no TMDB client; "" means DefaultTMDBLanguage.
	TMDBLanguage string
	Now          func() time.Time // nil: time.Now
	Log          *slog.Logger
	// SweepBudget caps how many cached titles one sweep re-fetches; 0
	// means DefaultSweepBudget.
	SweepBudget int
}

// Service finds titles at the providers, caches their answers in the
// database and gives each title Curator's own ID with every ID it maps to.
type Service struct {
	store   *Store
	keys    Keys
	tmdb    TMDBClient
	tvdb    TVDBClient
	anilist AniListClient
	anime   AnimeIDs
	lang    string
	tmLang  string // TMDB's, with or without a client
	now     func() time.Time
	log     *slog.Logger
	budget  int
}

var langRe = regexp.MustCompile(`^[a-z]{2}$`)

// NewService checks cfg and returns a Service. A nil client means Curator
// doesn't use that provider; it's skipped with a reason.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Store == nil || cfg.Keys == nil {
		return nil, errors.New("metadata: Store and Keys are required")
	}
	if cfg.Language == "" {
		cfg.Language = "en"
	}
	if !langRe.MatchString(cfg.Language) {
		return nil, fmt.Errorf("metadata: language %q must be an ISO 639-1 code like \"en\"", cfg.Language)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.SweepBudget <= 0 {
		cfg.SweepBudget = DefaultSweepBudget
	}
	if cfg.TMDB != nil {
		cfg.TMDBLanguage = cfg.TMDB.Language()
	} else if cfg.TMDBLanguage == "" {
		cfg.TMDBLanguage = DefaultTMDBLanguage
	}
	return &Service{store: cfg.Store, keys: cfg.Keys, tmdb: cfg.TMDB, tvdb: cfg.TVDB, anilist: cfg.AniList, anime: cfg.Anime,
		lang: cfg.Language, tmLang: cfg.TMDBLanguage, now: cfg.Now, log: cfg.Log.With("component", "metadata"), budget: cfg.SweepBudget}, nil
}

// Skip is a provider that wasn't asked, failed, or answered from an older
// copy, with the reason.
type Skip struct {
	Provider Provider
	Reason   string
}

// SearchOutcome is what a search found and why some providers aren't in it.
type SearchOutcome struct {
	// Results from every provider that answered, in priority order, each
	// with that provider's ID.
	Results []SearchResult
	// Skipped providers: no key, not usable for the query, or failed.
	Skipped []Skip
	// Stale lists providers whose answer is an older cached copy because
	// asking again failed.
	Stale []Skip
	// Notes are other things worth knowing (a stored provider order that
	// was ignored, say).
	Notes []string
}

// keyName is the secret a provider needs, if any.
func keyName(p Provider) (secrets.Name, bool) {
	switch p {
	case TMDB:
		return secrets.TMDBAPIKey, true
	case TVDB:
		return secrets.TVDBAPIKey, true
	}
	return "", false
}

// ErrNeedsKey means a provider can't be asked because it has no key.
var ErrNeedsKey = errors.New("needs a key")

// configured says why Curator can't fetch from p at all, or "" if it can.
func (s *Service) configured(p Provider) string {
	switch {
	case p == TMDB && s.tmdb == nil, p == TVDB && s.tvdb == nil, p == AniList && s.anilist == nil:
		return p.Name() + ": not set up in this Curator"
	case !slices.Contains(SearchProviders, p):
		return fmt.Sprintf("%s: titles can't be fetched from %s; look the title up by its TMDB, TVDB or AniList ID", p.Name(), p.Name())
	}
	return ""
}

// unusable says why p can't be asked now, or "" if it can.
func (s *Service) unusable(ctx context.Context, p Provider) (string, error) {
	if r := s.configured(p); r != "" {
		return r, nil
	}
	n, ok := keyName(p)
	if !ok {
		return "", nil
	}
	src, err := s.keys.Status(ctx, n)
	if err != nil {
		return "", err
	}
	if src == secrets.NotSet {
		return fmt.Sprintf("%s: needs a key — Settings → Provider keys, or set %s", p.Name(), n.EnvVar()), nil
	}
	return "", nil
}

// needKey returns an ErrNeedsKey error if p can't be asked now.
func (s *Service) needKey(ctx context.Context, p Provider) error {
	reason, err := s.unusable(ctx, p)
	if err != nil {
		return err
	}
	if reason != "" {
		return fmt.Errorf("%w: %s", ErrNeedsKey, reason)
	}
	return nil
}

// reasonFrom turns a provider error into a skip reason naming the provider.
func reasonFrom(p Provider, err error) string {
	msg := err.Error()
	if errors.Is(err, ErrNeedsKey) {
		msg = strings.TrimPrefix(msg, ErrNeedsKey.Error()+": ")
	}
	if !strings.HasPrefix(strings.ToLower(msg), strings.ToLower(p.Name())) {
		msg = p.Name() + ": " + msg
	}
	return msg
}

// --- Cache plumbing ---

// cached returns the answer under k: a fresh cached copy as it is, else a
// new one from fetch (stored for next time). If fetch fails and a stale
// copy is still within its expiry, that copy is served and stale says why.
func cached[T any](ctx context.Context, s *Service, k CacheKey, pol cachePolicy, fetch func(context.Context) (T, error)) (v T, stale string, err error) {
	now := s.now()
	c, cerr := s.store.CacheGet(ctx, k, now)
	have := cerr == nil
	if cerr != nil && !errors.Is(cerr, ErrNotCached) {
		return v, "", cerr
	}
	if have {
		if err := json.Unmarshal(c.Payload, &v); err != nil {
			// Written by an older Curator in another shape: fetch again.
			have = false
		} else if !c.Stale(now) {
			return v, "", nil
		}
	}
	fresh, ferr := fetch(ctx)
	if ferr != nil {
		if have {
			stale = fmt.Sprintf("served the copy fetched %s; asking again failed: %v", c.FetchedAt.UTC().Format(time.DateTime), ferr)
			s.log.Warn("served a stale cached answer", "provider", k.Provider, "resource", k.Resource, "key", k.Key, "reason", stale)
			return v, stale, nil
		}
		var zero T
		return zero, "", ferr
	}
	payload, err := json.Marshal(fresh)
	if err != nil {
		return fresh, "", fmt.Errorf("cache %s/%s: %w", k.Provider, k.Resource, err)
	}
	if err := s.store.CachePut(ctx, k, payload, "", s.now(), pol.refresh, pol.expire); err != nil {
		// The answer is good; only the copy for next time is lost.
		s.log.Warn("could not cache a provider answer", "provider", k.Provider, "resource", k.Resource, "key", k.Key, "error", err)
	}
	return fresh, "", nil
}

// Cache resources.
const (
	resTMDBSeries   = "tv"
	resTMDBMovie    = "movie"
	resTMDBEpisodes = "tv_episodes"
	resTVDBSeries   = "series"
	resTVDBMovie    = "movie"
	resTVDBEpisodes = "series_episodes"
	resAniList      = "media"
	resSearchSeries = "search_series"
	resSearchMovie  = "search_movie"
	resFindIMDb     = "find_imdb"
)

// titleKey is where a title from id.Provider (TMDB, TVDB or AniList) is
// cached.
func (s *Service) titleKey(kind Kind, id ID) CacheKey {
	k := CacheKey{Provider: string(id.Provider), Key: id.Value}
	switch id.Provider {
	case TMDB:
		k.Resource, k.Language = resTMDBSeries, s.tmLang
		if kind == Movie {
			k.Resource = resTMDBMovie
		}
	case TVDB:
		k.Resource, k.Language = resTVDBSeries, s.lang
		if kind == Movie {
			k.Resource = resTVDBMovie
		}
	case AniList:
		k.Resource = resAniList
	}
	return k
}

// searchKey is where a search is cached: provider, kind, the normalised
// query and year, and the language.
func (s *Service) searchKey(p Provider, kind Kind, query string, year int) CacheKey {
	k := CacheKey{Provider: string(p), Resource: resSearchSeries, Key: fmt.Sprintf("%s|%d", normaliseQuery(query), year)}
	if kind == Movie {
		k.Resource = resSearchMovie
	}
	switch p {
	case TMDB:
		k.Language = s.tmLang
	case TVDB:
		k.Language = s.lang
	}
	return k
}

// normaliseQuery lower-cases a query and collapses its spaces, so "The
// Office" and "the  office" share a cache entry.
func normaliseQuery(q string) string { return strings.ToLower(strings.Join(strings.Fields(q), " ")) }

// --- Get ---

// Get returns the title a provider has under id, from the cache when it's
// fresh, and the item holding it with every ID the provider and (for
// anime) the mapping lists give. A stale copy is fetched again; if that
// fails, the stale copy is used (it's still within its expiry) and the
// reason logged. IDs left out (removed by the user, or a mapping list
// disagreeing with the provider) are named in Item.Notes. A *ConflictError
// (the provider's own IDs can't belong to one title) is returned as it is,
// with nothing stored.
func (s *Service) Get(ctx context.Context, kind Kind, id ID) (Item, Title, error) {
	t, _, err := s.title(ctx, kind, id)
	if err != nil {
		return Item{}, Title{}, err
	}
	item, err := s.resolve(ctx, t)
	if err != nil {
		return Item{}, t, err
	}
	return item, t, nil
}

// Stored returns the copy of a title Curator already has. It asks no provider
// and writes nothing, so the copy may be due for a refresh, and the provider
// needn't be set up any more. found is false when there is none, or it's past
// its expiry.
func (s *Service) Stored(ctx context.Context, kind Kind, id ID) (t Title, found bool, err error) {
	if !slices.Contains(SearchProviders, id.Provider) {
		return Title{}, false, nil // titles are never fetched from it
	}
	c, err := s.store.CacheGet(ctx, s.titleKey(kind, id), s.now())
	if errors.Is(err, ErrNotCached) {
		return Title{}, false, nil
	}
	if err != nil {
		return Title{}, false, err
	}
	if json.Unmarshal(c.Payload, &t) != nil || checkTitle(kind, id, t) != nil {
		return Title{}, false, nil // another Curator's shape; the next refresh replaces it
	}
	return t, true, nil
}

// title is Get without storing IDs.
func (s *Service) title(ctx context.Context, kind Kind, id ID) (Title, string, error) {
	if !kind.valid() {
		return Title{}, "", fmt.Errorf("unknown kind %q", kind)
	}
	if err := id.check(); err != nil {
		return Title{}, "", err
	}
	if r := s.configured(id.Provider); r != "" {
		return Title{}, "", errors.New(r)
	}
	k := s.titleKey(kind, id)
	t, stale, err := cached(ctx, s, k, titlePolicy[id.Provider], func(ctx context.Context) (Title, error) {
		if err := s.needKey(ctx, id.Provider); err != nil {
			return Title{}, err
		}
		return s.fetchTitle(ctx, kind, id, k.Language)
	})
	if err != nil {
		return Title{}, "", err
	}
	if err := checkTitle(kind, id, t); err != nil {
		return Title{}, "", err
	}
	return t, stale, nil
}

// fetchTitle asks the provider, bypassing the cache.
func (s *Service) fetchTitle(ctx context.Context, kind Kind, id ID, lang string) (Title, error) {
	var (
		t   *Title
		err error
	)
	switch {
	case id.Provider == TMDB && kind == Series:
		t, err = s.tmdb.Series(ctx, id.Value)
	case id.Provider == TMDB:
		t, err = s.tmdb.Movie(ctx, id.Value)
	case id.Provider == TVDB && kind == Series:
		t, err = s.tvdb.Series(ctx, id.Value, lang)
	case id.Provider == TVDB:
		t, err = s.tvdb.Movie(ctx, id.Value, lang)
	case id.Provider == AniList:
		var v Title
		v, err = s.anilist.Title(ctx, id.Value)
		t = &v
	default:
		return Title{}, errors.New(s.configured(id.Provider))
	}
	if errors.Is(err, provider.ErrNotFound) {
		// Only a title some item holds can be dropped; any other ID is just wrong.
		if _, ferr := s.store.Find(ctx, kind, id); ferr == nil {
			if _, merr := s.store.markDropped(ctx, kind, id, s.now()); merr != nil {
				s.log.Warn("could not flag a dropped title", "provider", id.Provider, "id", id.Value, "error", merr)
			}
		}
	}
	if err != nil {
		return Title{}, err
	}
	if t == nil {
		return Title{}, fmt.Errorf("%s %s: no answer", id.Provider.Name(), id.Value)
	}
	if err := checkTitle(kind, id, *t); err != nil {
		return Title{}, err
	}
	// The provider has it (again): a flag from an earlier 404 is wrong now.
	if err := s.store.clearDropped(ctx, kind, id); err != nil {
		s.log.Warn("could not clear a dropped-title flag", "provider", id.Provider, "id", id.Value, "error", err)
	}
	return *t, nil
}

// checkTitle says why t isn't the answer for kind and id, if it isn't. It
// runs on cached copies too: AniList's cache key has no kind, so a movie
// cached under anilist:199 must not come back as a series.
func checkTitle(kind Kind, id ID, t Title) error {
	if t.Kind != kind {
		return fmt.Errorf("%s %s is a %s, not a %s", id.Provider.Name(), id.Value, t.Kind, kind)
	}
	if t.Source != id.Provider || t.SourceID != id.Value {
		return fmt.Errorf("%s %s: the answer is for %s:%s", id.Provider.Name(), id.Value, t.Source, t.SourceID)
	}
	return nil
}

// resolve stores the title's IDs (and, for anime, the mapping lists') under
// one item, in one transaction.
func (s *Service) resolve(ctx context.Context, t Title) (Item, error) {
	own := ID{Provider: t.Source, Value: t.SourceID}
	ids := []ID{own}
	for _, id := range t.IDs {
		if err := id.check(); err != nil {
			// Provider data is untrusted: drop the odd ID, keep the title.
			s.log.Info("ignored an invalid ID from a provider", "provider", t.Source, "title", own, "reason", err)
			continue
		}
		ids = append(ids, id)
	}
	sets := []IDSet{{Source: string(t.Source), IDs: ids}}
	if s.anime != nil {
		other, note := s.anime.OtherIDs(t.Kind, own)
		if note != "" {
			lvl := slog.LevelDebug
			if t.Source == AniList {
				lvl = slog.LevelInfo
			}
			s.log.Log(ctx, lvl, "anime mapping lists", "title", own, "note", note)
		}
		if len(other) > 0 {
			sets = append(sets, IDSet{Source: AnimeListsSource, IDs: other})
		}
	}
	item, err := s.store.ResolveFrom(ctx, t.Kind, sets...)
	for _, n := range item.Notes {
		s.log.Info("an ID was left out", "title", own, "reason", n)
	}
	return item, err
}

// --- Search ---

var (
	idQueryRe   = regexp.MustCompile(`^(?i)(tmdb|tvdb|anilist|imdb):\s*(\S+)$`)
	bareIMDbRe  = regexp.MustCompile(`^tt[0-9]{1,10}$`)
	numericIDRe = regexp.MustCompile(`^[0-9]{1,10}$`)
)

// ValidateSearchQuery checks title and provider ID input before contacting providers.
func ValidateSearchQuery(q string) error {
	if len([]rune(q)) > 200 || strings.TrimSpace(q) == "" {
		return errors.New("enter 1 to 200 characters")
	}
	_, _, err := parseIDQuery(q)
	return err
}

func parseIDQuery(q string) (ID, bool, error) {
	if bareIMDbRe.MatchString(q) {
		return ID{Provider: IMDb, Value: q}, true, nil
	}
	m := idQueryRe.FindStringSubmatch(q)
	if m == nil {
		return ID{}, false, nil
	}
	id := ID{Provider: Provider(strings.ToLower(m[1])), Value: m[2]}
	ok := numericIDRe.MatchString(id.Value)
	if id.Provider == IMDb {
		ok = bareIMDbRe.MatchString(id.Value)
	}
	if !ok {
		return id, true, fmt.Errorf("%q isn't a valid %s ID", id.Value, id.Provider.Name())
	}
	return id, true, nil
}

// Search looks for titles for library lib in the library's providers, in
// priority order, and returns every usable provider's results. A provider
// without a key, or one that fails, is skipped with the reason. query may
// also be an ID ("tmdb:123", "tvdb:123", "anilist:123", "imdb:tt123",
// "tt123"); year 0 means any year.
func (s *Service) Search(ctx context.Context, lib Library, query string, year int) (SearchOutcome, error) {
	var out SearchOutcome
	if !lib.valid() {
		return out, fmt.Errorf("%q isn't a library (want one of %s)", lib, joinLibraries())
	}
	query = strings.TrimSpace(query)
	if query == "" || len([]rune(query)) > 200 {
		return out, errors.New("search: type 1 to 200 characters")
	}
	if year != 0 && (year < 1800 || year > 3000) {
		return out, fmt.Errorf("search: year %d is out of range", year)
	}
	prio, notes, err := s.store.LibraryPriority(ctx, lib)
	if err != nil {
		return out, err
	}
	out.Notes = notes

	id, isID, err := parseIDQuery(query)
	if err != nil {
		return out, err
	}
	if isID {
		return out, s.searchByID(ctx, lib, prio, id, &out)
	}

	kind := lib.Kind()
	for _, p := range prio {
		reason, err := s.unusable(ctx, p)
		if err != nil {
			return out, err
		}
		if reason != "" {
			out.Skipped = append(out.Skipped, Skip{p, reason})
			continue
		}
		k := s.searchKey(p, kind, query, year)
		res, stale, err := cached(ctx, s, k, searchPolicy, func(ctx context.Context) ([]SearchResult, error) {
			return s.searchProvider(ctx, p, kind, query, year)
		})
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			out.Skipped = append(out.Skipped, Skip{p, reasonFrom(p, err)})
			continue
		}
		if stale != "" {
			out.Stale = append(out.Stale, Skip{p, p.Name() + ": " + stale})
		}
		out.Results = append(out.Results, res...)
	}
	return out, nil
}

// searchProvider asks one provider, keeping only titles of kind (and the
// year, where the provider can't filter by it).
func (s *Service) searchProvider(ctx context.Context, p Provider, kind Kind, query string, year int) ([]SearchResult, error) {
	var (
		res []SearchResult
		err error
	)
	switch p {
	case TMDB:
		res, err = s.tmdb.SearchKind(ctx, kind, query, year)
	case TVDB:
		res, err = s.tvdb.SearchKind(ctx, kind, query, year, s.lang)
	case AniList:
		res, err = s.anilist.SearchKind(ctx, kind, query)
	default:
		return nil, errors.New(s.configured(p))
	}
	if err != nil {
		return nil, err
	}
	out := res[:0:0]
	for _, r := range res {
		if r.Kind != kind || r.ID.Provider != p {
			continue
		}
		// AniList has no year filter; a hit without a year stays.
		if p == AniList && year != 0 && r.Year != 0 && r.Year != year {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// searchByID answers an ID query: a provider ID is fetched with Get; an
// IMDb ID is looked up locally first, then at each provider in priority
// order that can find IMDb IDs.
func (s *Service) searchByID(ctx context.Context, lib Library, prio []Provider, id ID, out *SearchOutcome) error {
	kind := lib.Kind()
	if id.Provider != IMDb {
		if !id.Provider.Supports(lib) {
			out.Skipped = append(out.Skipped, Skip{id.Provider, fmt.Sprintf("%s: has anime only; this is the %s library", id.Provider.Name(), lib)})
			return nil
		}
		return s.addByID(ctx, kind, id, out)
	}

	// Known already: fetch it from the first provider in priority order
	// the item has an ID for.
	item, err := s.store.Find(ctx, kind, id)
	switch {
	case err == nil:
		for _, p := range prio {
			if v, ok := item.Get(p); ok {
				return s.addByID(ctx, kind, ID{Provider: p, Value: v}, out)
			}
		}
	case !errors.Is(err, ErrUnknownItem):
		return err
	}

	for _, p := range prio {
		if p == AniList {
			out.Skipped = append(out.Skipped, Skip{p, "AniList: can't look up IMDb IDs"})
			continue
		}
		reason, err := s.unusable(ctx, p)
		if err != nil {
			return err
		}
		if reason != "" {
			out.Skipped = append(out.Skipped, Skip{p, reason})
			continue
		}
		k := CacheKey{Provider: string(p), Resource: resFindIMDb, Key: id.Value}
		if p == TMDB {
			k.Language = s.tmLang
		}
		res, stale, err := cached(ctx, s, k, searchPolicy, func(ctx context.Context) ([]SearchResult, error) {
			if p == TMDB {
				return s.tmdb.FindIMDb(ctx, id.Value)
			}
			return s.tvdb.FindByRemoteID(ctx, id.Value)
		})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			out.Skipped = append(out.Skipped, Skip{p, reasonFrom(p, err)})
			continue
		}
		if stale != "" {
			out.Stale = append(out.Stale, Skip{p, p.Name() + ": " + stale})
		}
		for _, r := range res {
			if r.Kind == kind && r.ID.Provider == p {
				out.Results = append(out.Results, r)
			}
		}
	}
	return nil
}

// addByID fetches one title for an ID query and adds it as a result.
func (s *Service) addByID(ctx context.Context, kind Kind, id ID, out *SearchOutcome) error {
	item, t, err := s.Get(ctx, kind, id)
	var ce *ConflictError
	switch {
	case err == nil, errors.As(err, &ce):
		out.Notes = append(out.Notes, item.Notes...)
		// A conflict is the user's to settle, but the title was found.
		if ce != nil {
			out.Notes = append(out.Notes, ce.Error())
		}
		out.Results = append(out.Results, t.Result())
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	default:
		out.Skipped = append(out.Skipped, Skip{id.Provider, reasonFrom(id.Provider, err)})
		return nil
	}
}

// Result is the title as a search hit.
func (t Title) Result() SearchResult {
	r := SearchResult{
		Kind: t.Kind, ID: ID{Provider: t.Source, Value: t.SourceID},
		Name: t.Name, OriginalName: t.OriginalName, OriginalLanguage: t.OriginalLanguage,
		Year: t.Year, Overview: t.Overview, Format: t.Format, Adult: t.Adult,
	}
	for _, a := range t.Artwork {
		if a.Type == ArtPoster {
			r.Poster = a.URL
			break
		}
	}
	return r
}

// --- Episodes ---

// DefaultOrdering is the provider's own episode order.
const DefaultOrdering = "default"

// Episodes returns a series' seasons and episodes in one ordering: "" or
// DefaultOrdering for the provider's own order, a TVDB season type
// ("absolute", "dvd"…) or a TMDB episode group ID (see Title.Orderings).
// Answers are cached per series, ordering and language like titles. stale
// is set when the answer is an older cached copy because asking again
// failed, and says why.
func (s *Service) Episodes(ctx context.Context, id ID, ordering string) (seasons []Season, stale string, err error) {
	seasons, stale, err = s.episodes(ctx, id, ordering)
	if err != nil {
		return nil, "", err
	}
	if stale != "" {
		stale = id.Provider.Name() + ": " + stale
	}
	return seasons, stale, nil
}

func (s *Service) episodes(ctx context.Context, id ID, ordering string) ([]Season, string, error) {
	if err := id.check(); err != nil {
		return nil, "", err
	}
	if ordering == "" {
		ordering = DefaultOrdering
	}
	if strings.ContainsAny(ordering, "/ ") || len(ordering) > 64 {
		return nil, "", fmt.Errorf("%q isn't an episode ordering", ordering)
	}
	if id.Provider != TMDB && id.Provider != TVDB {
		return nil, "", fmt.Errorf("episodes come from TMDB or TVDB, not %s", id.Provider.Name())
	}
	if r := s.configured(id.Provider); r != "" {
		return nil, "", errors.New(r)
	}
	k := s.episodesKey(id, ordering)
	return cached(ctx, s, k, titlePolicy[id.Provider], func(ctx context.Context) ([]Season, error) {
		if err := s.needKey(ctx, id.Provider); err != nil {
			return nil, err
		}
		return s.fetchEpisodes(ctx, id, ordering, k.Language)
	})
}

func (s *Service) episodesKey(id ID, ordering string) CacheKey {
	k := CacheKey{Provider: string(id.Provider), Resource: resTVDBEpisodes, Key: id.Value + "/" + ordering, Language: s.lang}
	if id.Provider == TMDB {
		k.Resource, k.Language = resTMDBEpisodes, s.tmLang
	}
	return k
}

// fetchEpisodes asks the provider, bypassing the episodes cache.
func (s *Service) fetchEpisodes(ctx context.Context, id ID, ordering, lang string) ([]Season, error) {
	if id.Provider == TVDB {
		return s.tvdb.Episodes(ctx, id.Value, ordering, lang)
	}
	// TMDB: the series (cached) lists its seasons and episode groups.
	t, _, err := s.title(ctx, Series, id)
	if err != nil {
		return nil, err
	}
	if ordering != DefaultOrdering {
		if !slices.ContainsFunc(t.Orderings, func(o Ordering) bool { return o.ID == ordering }) {
			return nil, fmt.Errorf("TMDB series %s has no episode group %q", id.Value, ordering)
		}
		_, seasons, err := s.tmdb.EpisodeGroup(ctx, ordering)
		return seasons, err
	}
	out := make([]Season, 0, len(t.Seasons))
	for _, sum := range t.Seasons {
		se, err := s.tmdb.Season(ctx, id.Value, sum.Number)
		if err != nil {
			return nil, fmt.Errorf("TMDB series %s season %d: %w", id.Value, sum.Number, err)
		}
		out = append(out, *se)
	}
	return out, nil
}
