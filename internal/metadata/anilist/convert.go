package anilist

import (
	"html"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

// Caps on lists from AniList, which is untrusted input.
const (
	maxAliases   = 60
	maxGenres    = 30
	maxTags      = 60
	maxStudios   = 20
	maxRelations = 100
	maxLinks     = 50
	maxText      = 500  // one name, site or genre
	maxOverview  = 8000 // a description
)

// The JSON shapes below mirror media.graphql and search.graphql.

type titles struct {
	Romaji  string `json:"romaji"`
	English string `json:"english"`
	Native  string `json:"native"`
}

type fuzzyDate struct {
	Year  int `json:"year"`
	Month int `json:"month"`
	Day   int `json:"day"`
}

type searchMedia struct {
	ID              int       `json:"id"`
	Format          string    `json:"format"`
	IsAdult         bool      `json:"isAdult"`
	CountryOfOrigin string    `json:"countryOfOrigin"`
	Title           titles    `json:"title"`
	StartDate       fuzzyDate `json:"startDate"`
	Description     string    `json:"description"`
	CoverImage      struct {
		Large string `json:"large"`
	} `json:"coverImage"`
}

type airing struct {
	Episode int   `json:"episode"`
	At      int64 `json:"airingAt"`
}

type media struct {
	ID          int       `json:"id"`
	IDMal       int       `json:"idMal"`
	Type        string    `json:"type"`
	Format      string    `json:"format"`
	Status      string    `json:"status"`
	Title       titles    `json:"title"`
	Synonyms    []string  `json:"synonyms"`
	Description string    `json:"description"`
	StartDate   fuzzyDate `json:"startDate"`
	Episodes    int       `json:"episodes"`
	Duration    int       `json:"duration"`
	// Dates and names. Older shows have no schedule, and only its first 50
	// episodes are asked for.
	NextAiring *airing `json:"nextAiringEpisode"`
	Schedule   struct {
		Nodes []airing `json:"nodes"`
	} `json:"airingSchedule"`
	Streaming []struct {
		Title string `json:"title"`
	} `json:"streamingEpisodes"`
	Genres []string `json:"genres"`
	Tags   []struct {
		Name             string `json:"name"`
		Rank             int    `json:"rank"`
		IsGeneralSpoiler bool   `json:"isGeneralSpoiler"`
		IsMediaSpoiler   bool   `json:"isMediaSpoiler"`
	} `json:"tags"`
	CountryOfOrigin string `json:"countryOfOrigin"`
	IsAdult         bool   `json:"isAdult"`
	UpdatedAt       int64  `json:"updatedAt"`
	Studios         struct {
		Edges []struct {
			IsMain bool `json:"isMain"`
			Node   *struct {
				Name              string `json:"name"`
				IsAnimationStudio bool   `json:"isAnimationStudio"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"studios"`
	CoverImage struct {
		ExtraLarge string `json:"extraLarge"`
		Large      string `json:"large"`
	} `json:"coverImage"`
	BannerImage string `json:"bannerImage"`
	Relations   struct {
		Edges []struct {
			RelationType string `json:"relationType"`
			Node         *struct {
				ID     int    `json:"id"`
				Type   string `json:"type"`
				Format string `json:"format"`
				Title  struct {
					Romaji  string `json:"romaji"`
					English string `json:"english"`
				} `json:"title"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"relations"`
	ExternalLinks []struct {
		Site string `json:"site"`
		URL  string `json:"url"`
	} `json:"externalLinks"`
}

var formatFromAniList = map[string]metadata.Format{
	"TV":       metadata.FormatTV,
	"TV_SHORT": metadata.FormatTVShort,
	"MOVIE":    metadata.FormatMovie,
	"SPECIAL":  metadata.FormatSpecial,
	"OVA":      metadata.FormatOVA,
	"ONA":      metadata.FormatONA,
	"MUSIC":    metadata.FormatMusic,
}

var formatToAniList = func() map[metadata.Format]string {
	m := map[metadata.Format]string{}
	for k, v := range formatFromAniList {
		m[v] = k
	}
	return m
}()

var statusFromAniList = map[string]metadata.Status{
	"FINISHED":         metadata.StatusEnded,
	"RELEASING":        metadata.StatusAiring,
	"HIATUS":           metadata.StatusAiring,
	"NOT_YET_RELEASED": metadata.StatusUpcoming,
	"CANCELLED":        metadata.StatusCancelled,
}

var relationFromAniList = map[string]metadata.RelationType{
	"SEQUEL":      metadata.RelSequel,
	"PREQUEL":     metadata.RelPrequel,
	"SIDE_STORY":  metadata.RelSideStory,
	"PARENT":      metadata.RelParent,
	"SPIN_OFF":    metadata.RelSpinOff,
	"ALTERNATIVE": metadata.RelAlternative,
	"SUMMARY":     metadata.RelSummary,
}

// languageOf guesses the original language from AniList's country of
// origin, which is all AniList offers.
var languageOf = map[string]string{"JP": "ja", "KR": "ko", "CN": "zh", "TW": "zh"}

func kindOf(format string) metadata.Kind {
	if format == "MOVIE" {
		return metadata.Movie
	}
	return metadata.Series
}

func (m searchMedia) result(rank int) (metadata.SearchResult, bool) {
	if m.ID <= 0 {
		return metadata.SearchResult{}, false
	}
	name, orig := names(m.Title)
	if name == "" {
		return metadata.SearchResult{}, false
	}
	r := metadata.SearchResult{
		Kind:             kindOf(m.Format),
		ID:               metadata.ID{Provider: metadata.AniList, Value: strconv.Itoa(m.ID)},
		Name:             name,
		OriginalName:     orig,
		OriginalLanguage: languageOf[m.CountryOfOrigin],
		Year:             year(m.StartDate),
		Overview:         stripHTML(m.Description),
		Format:           formatFromAniList[m.Format],
		Adult:            m.IsAdult,
		Rank:             rank,
	}
	if u, ok := httpsURL(m.CoverImage.Large); ok {
		r.Poster = u
	}
	for _, a := range altTitles(m.Title, nil) {
		if a.Name != name {
			r.Aliases = append(r.Aliases, a)
		}
	}
	return r, true
}

func (m media) title() (metadata.Title, bool) {
	if m.ID <= 0 || (m.Type != "" && m.Type != "ANIME") {
		return metadata.Title{}, false
	}
	name, orig := names(m.Title)
	if name == "" {
		return metadata.Title{}, false
	}
	id := strconv.Itoa(m.ID)
	t := metadata.Title{
		Kind:             kindOf(m.Format),
		Source:           metadata.AniList,
		SourceID:         id,
		IDs:              []metadata.ID{{Provider: metadata.AniList, Value: id}},
		Name:             name,
		OriginalName:     orig,
		OriginalLanguage: languageOf[m.CountryOfOrigin],
		Overview:         stripHTML(m.Description),
		Year:             year(m.StartDate),
		FirstAired:       date(m.StartDate),
		Status:           statusFromAniList[m.Status],
		Format:           formatFromAniList[m.Format],
		Adult:            m.IsAdult,
	}
	if m.IDMal > 0 {
		t.IDs = append(t.IDs, metadata.ID{Provider: metadata.MAL, Value: strconv.Itoa(m.IDMal)})
	}
	if m.Episodes > 0 && m.Episodes < 100000 {
		t.EpisodeCount = m.Episodes
	}
	if m.Duration > 0 && m.Duration < 10000 {
		t.Runtime = m.Duration
	}
	if t.Kind == metadata.Series {
		t.Seasons = m.episodes(t.Runtime)
	}
	if m.UpdatedAt > 0 {
		t.UpdatedAt = time.Unix(m.UpdatedAt, 0).UTC()
	}
	if c := m.CountryOfOrigin; len(c) == 2 && strings.ToUpper(c) == c {
		t.Countries = []string{c}
	}
	t.Aliases = altTitles(m.Title, m.Synonyms)
	for _, g := range m.Genres {
		if g = clip(strings.TrimSpace(g), maxText); g != "" && !slices.Contains(t.Genres, g) && len(t.Genres) < maxGenres {
			t.Genres = append(t.Genres, g)
		}
	}
	for _, tg := range m.Tags {
		name := clip(strings.TrimSpace(tg.Name), maxText)
		if name == "" || len(t.Tags) >= maxTags || slices.ContainsFunc(t.Tags, func(x metadata.Tag) bool { return x.Name == name }) {
			continue
		}
		t.Tags = append(t.Tags, metadata.Tag{Name: name, Rank: min(max(tg.Rank, 0), 100), Spoiler: tg.IsGeneralSpoiler || tg.IsMediaSpoiler})
	}
	// Main animation studios first, then any others that animated it.
	for _, main := range []bool{true, false} {
		for _, e := range m.Studios.Edges {
			if e.Node == nil || !e.Node.IsAnimationStudio || e.IsMain != main {
				continue
			}
			s := clip(strings.TrimSpace(e.Node.Name), maxText)
			if s != "" && !slices.Contains(t.Studios, s) && len(t.Studios) < maxStudios {
				t.Studios = append(t.Studios, s)
			}
		}
	}
	poster := m.CoverImage.ExtraLarge
	if poster == "" {
		poster = m.CoverImage.Large
	}
	if u, ok := httpsURL(poster); ok {
		t.Artwork = append(t.Artwork, metadata.Artwork{Type: metadata.ArtPoster, URL: u})
	}
	if u, ok := httpsURL(m.BannerImage); ok {
		t.Artwork = append(t.Artwork, metadata.Artwork{Type: metadata.ArtBanner, URL: u})
	}
	for _, e := range m.Relations.Edges {
		n := e.Node
		// Manga and novels have AniList IDs too, but Curator only tracks anime.
		if n == nil || n.ID <= 0 || n.Type != "ANIME" || len(t.Relations) == maxRelations {
			continue
		}
		rt, ok := relationFromAniList[e.RelationType]
		if !ok {
			rt = metadata.RelOther
		}
		rn := n.Title.English
		if rn == "" {
			rn = n.Title.Romaji
		}
		t.Relations = append(t.Relations, metadata.Relation{
			Type:   rt,
			Kind:   kindOf(n.Format),
			Format: formatFromAniList[n.Format],
			ID:     metadata.ID{Provider: metadata.AniList, Value: strconv.Itoa(n.ID)},
			Name:   clip(strings.TrimSpace(rn), maxText),
		})
	}
	for _, l := range m.ExternalLinks {
		u, ok := httpsURL(l.URL)
		site := clip(strings.TrimSpace(l.Site), maxText)
		if !ok || site == "" || len(t.Links) == maxLinks {
			continue
		}
		t.Links = append(t.Links, metadata.Link{Site: site, URL: u})
	}
	return t, true
}

// names picks the display name (English if AniList has one, else romaji,
// else native) and the original-script name.
func names(t titles) (name, orig string) {
	en := clip(strings.TrimSpace(t.English), maxText)
	ro := clip(strings.TrimSpace(t.Romaji), maxText)
	na := clip(strings.TrimSpace(t.Native), maxText)
	switch {
	case en != "":
		name = en
	case ro != "":
		name = ro
	default:
		name = na
	}
	return name, na
}

// altTitles lists romaji, native and synonyms, each once.
func altTitles(t titles, synonyms []string) []metadata.AltTitle {
	var out []metadata.AltTitle
	seen := map[string]bool{}
	add := func(s string, typ metadata.AltType) {
		s = clip(strings.TrimSpace(s), maxText)
		if s == "" || seen[s] || len(out) == maxAliases {
			return
		}
		seen[s] = true
		out = append(out, metadata.AltTitle{Name: s, Type: typ})
	}
	add(t.Romaji, metadata.AltRomaji)
	add(t.Native, metadata.AltNative)
	for _, s := range synonyms {
		add(s, metadata.AltSynonym)
	}
	return out
}

func year(d fuzzyDate) int {
	if d.Year < 1900 || d.Year > 2200 {
		return 0
	}
	return d.Year
}

// date is the full start date, or zero when AniList only knows part of it.
func date(d fuzzyDate) time.Time {
	if year(d) == 0 || d.Month < 1 || d.Month > 12 || d.Day < 1 || d.Day > 31 {
		return time.Time{}
	}
	t := time.Date(d.Year, time.Month(d.Month), d.Day, 0, 0, 0, 0, time.UTC)
	if t.Day() != d.Day { // e.g. 31 February
		return time.Time{}
	}
	return t
}

// httpsURL accepts only absolute https URLs with a host.
func httpsURL(s string) (string, bool) {
	if s == "" || len(s) > 2048 {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", false
	}
	return u.String(), true
}

var (
	reBrNL   = regexp.MustCompile(`(?i)\n?(<br\s*/?>)\n?`)
	reBreak  = regexp.MustCompile(`(?i)<br\s*/?>|</p\s*>`)
	reTag    = regexp.MustCompile(`<[^>]*>`)
	reSpaces = regexp.MustCompile(`[ \t]*\n[ \t]*`)
	reBlank  = regexp.MustCompile(`\n{3,}`)
)

// stripHTML turns an AniList description into plain text: <br> becomes a
// line break, other tags go, entities are decoded.
func stripHTML(s string) string {
	if len(s) > 4*maxOverview {
		s = s[:4*maxOverview]
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	// AniList puts "\n" next to its <br>s; keep only the tag's break.
	s = reBrNL.ReplaceAllString(s, "$1")
	s = reBreak.ReplaceAllString(s, "\n")
	s = reTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = reSpaces.ReplaceAllString(s, "\n")
	s = reBlank.ReplaceAllString(s, "\n\n")
	return clipText(strings.TrimSpace(s), maxOverview, true)
}

// clip cuts s to n runes and replaces control characters with spaces.
func clip(s string, n int) string { return clipText(s, n, false) }

// clipText is clip, optionally keeping line breaks.
func clipText(s string, n int, lines bool) string {
	r := []rune(s)
	if len(r) > n {
		r = append(r[:n], '…')
	}
	for i, c := range r {
		if (c < 0x20 && !(lines && c == '\n')) || c == 0x7f {
			r[i] = ' '
		}
	}
	return string(r)
}
