package metadata

import "time"

// The types below are Curator's own view of a title, whatever provider it
// came from. Each provider client converts its answers into them; nothing
// outside a client sees a provider's JSON. Fields a provider doesn't have
// stay zero.

// Title is one series or movie as a provider describes it.
type Title struct {
	Cast, Crew []Credit
	Rating     float64
	Kind       Kind
	// Source is the provider this record came from; SourceID its ID there.
	Source   Provider
	SourceID string
	// IDs holds every ID the provider gave, its own included, e.g. TMDB's
	// external IDs (IMDb, TVDB). Resolve stores them under one item.
	IDs []ID

	Name             string // the provider's main title in the requested language
	OriginalName     string // title in the original language, any script
	OriginalLanguage string // ISO 639-1, e.g. "ja"
	Aliases          []AltTitle
	Overview         string
	Year             int       // first air or release year
	FirstAired       time.Time // series premiere or movie release; zero if unknown
	Status           Status
	Runtime          int // minutes: typical episode, or the movie
	Genres           []string
	// Tags are the provider's finer labels (AniList tags, TMDB keywords,
	// TVDB tags). Categories are built from Genres and Tags together.
	Tags         []Tag
	Countries    []string // ISO 3166-1, e.g. "JP"
	Networks     []string // TV networks or streaming services
	Studios      []string // production or animation studios
	Format       Format   // anime format from AniList/AniDB; empty elsewhere
	EpisodeCount int      // as the provider counts them; 0 if unknown
	Adult        bool
	// Certifications are age ratings by country (TV content ratings,
	// movie certifications).
	Certifications []Certification
	Artwork        []Artwork
	Seasons        []Season // series only; filled by detail calls
	// Orderings lists other episode orders the provider offers for a series
	// (TVDB season types, TMDB episode groups), without their episodes.
	Orderings []Ordering
	// Collection is the TMDB collection a movie belongs to.
	Collection *Collection
	Relations  []Relation // AniList sequels, prequels, side stories…
	Links      []Link     // official site, streaming pages
	UpdatedAt  time.Time  // when the provider last changed it, if it says
}

// Certification is an age rating in one country, e.g. {"US", "TV-MA"}.
type Certification struct {
	Country string // ISO 3166-1
	Rating  string
	Note    string // the provider's note, e.g. the release it applies to; often empty
}

// Tag is one provider label.
type Tag struct {
	Name string
	// Rank is how strongly it applies, 0–100, when the provider says
	// (AniList ranks tags); 0 means unknown.
	Rank int
	// Spoiler marks tags that give away the plot; they aren't shown by default.
	Spoiler bool
}

// AltTitle is another name for a title.
type AltTitle struct {
	Name     string
	Language string // ISO 639-1, "" if unknown
	Country  string // ISO 3166-1, "" if unknown
	Type     AltType
}

// AltType says what kind of other name an AltTitle is.
type AltType string

const (
	AltTranslation AltType = "translation" // the provider's translation into Language
	AltRomaji      AltType = "romaji"      // romanised Japanese (AniList "romaji")
	AltNative      AltType = "native"      // native script
	AltSynonym     AltType = "synonym"     // other known names, fan names, abbreviations
	AltRegional    AltType = "regional"    // a release title in Country
)

// Status is where a title is in its life.
type Status string

const (
	StatusUnknown   Status = ""
	StatusUpcoming  Status = "upcoming"  // announced, not aired or released
	StatusAiring    Status = "airing"    // series still airing
	StatusEnded     Status = "ended"     // series finished, or movie released
	StatusCancelled Status = "cancelled" // series cancelled, or movie never made
)

// Format is an anime format.
type Format string

const (
	FormatTV      Format = "tv"
	FormatTVShort Format = "tv_short"
	FormatMovie   Format = "movie"
	FormatSpecial Format = "special"
	FormatOVA     Format = "ova"
	FormatONA     Format = "ona"
	FormatMusic   Format = "music"
)

// Artwork is one image.
type Artwork struct {
	Type     ArtType
	URL      string // absolute https URL at the provider
	Language string // ISO 639-1, "" for textless
	Width    int
	Height   int
	Score    float64 // the provider's rating or vote average, for choosing
}

// ArtType says what an image is for.
type ArtType string

const (
	ArtPoster     ArtType = "poster"
	ArtBackground ArtType = "background" // fanart, backdrop
	ArtBanner     ArtType = "banner"
	ArtLogo       ArtType = "logo" // clear logo
	ArtThumb      ArtType = "thumb"
	ArtSeason     ArtType = "season_poster"
)

// Season is one season with its episodes, in the provider's default order.
type Season struct {
	Number   int // 0 holds specials
	Name     string
	Overview string
	Aired    time.Time
	Episodes []Episode
	Artwork  []Artwork
}

// Episode is one episode. Season and Number are in the ordering it was
// fetched with; Absolute is filled when the provider has an absolute order.
type Episode struct {
	SourceID string // the provider's episode ID
	Season   int
	Number   int
	Absolute int // 0 if unknown
	Name     string
	Overview string
	Aired    time.Time // zero if unknown or unannounced
	Runtime  int       // minutes
	Still    string    // image URL
	// Finale marks a season or series finale when the provider says so.
	Finale string // "", "season", "series", "mid-season"
	// Film is the movie this episode is, when the provider links one
	// (TVDB's linkedMovie: a TVDB movie ID). Zero if none.
	Film ID
}

// Ordering is an alternative episode order for a series.
type Ordering struct {
	ID   string // TVDB season type ("absolute", "dvd"…) or TMDB episode group ID
	Type OrderingType
	Name string
}

// OrderingType says what an Ordering is.
type OrderingType string

const (
	OrderAired      OrderingType = "aired" // the default: original air date
	OrderAbsolute   OrderingType = "absolute"
	OrderDVD        OrderingType = "dvd"
	OrderDigital    OrderingType = "digital"
	OrderStoryArc   OrderingType = "story_arc"
	OrderProduction OrderingType = "production"
	OrderRegional   OrderingType = "regional"
	OrderAlternate  OrderingType = "alternate"
	OrderOther      OrderingType = "other"
)

// Collection is a TMDB movie collection.
type Collection struct {
	ID   string
	Name string
}

// Relation links a title to another at the same provider.
type Relation struct {
	Type   RelationType
	Kind   Kind // what the related title is
	Format Format
	ID     ID
	Name   string
}

// RelationType says how two titles relate.
type RelationType string

const (
	RelSequel      RelationType = "sequel"
	RelPrequel     RelationType = "prequel"
	RelSideStory   RelationType = "side_story"
	RelParent      RelationType = "parent"
	RelSpinOff     RelationType = "spin_off"
	RelAlternative RelationType = "alternative"
	RelSummary     RelationType = "summary"
	RelOther       RelationType = "other"
)

// Link is an external page about the title.
type Link struct {
	Site string // "Official Site", "Crunchyroll", "Netflix"…
	URL  string
}

// SearchResult is one hit from a provider search, enough to show and choose.
type SearchResult struct {
	Kind             Kind
	ID               ID // the provider's own ID
	Name             string
	OriginalName     string
	OriginalLanguage string
	Aliases          []AltTitle // names the hit matched on, when the provider says
	Year             int
	Overview         string
	Poster           string // image URL
	Format           Format
	Adult            bool
	// Rank is the provider's own order, 0 first.
	Rank int
}

// Credit describes a performer or crew member in the provider's own order.
type Credit struct{ Name, Role string }
