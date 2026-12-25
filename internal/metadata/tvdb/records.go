package tvdb

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/provider"
)

// TVDB's JSON, as far as Curator reads it (swagger 4.9.0 schemas). Every
// field is optional: provider answers are untrusted.

type alias struct {
	Language string `json:"language"`
	Name     string `json:"name"`
}

type status struct {
	Name string `json:"name"`
}

type genre struct {
	Name string `json:"name"`
}

type tagOption struct {
	Name    string `json:"name"`
	TagName string `json:"tagName"`
}

const maxTags = 100

// tags maps TVDB tag options (e.g. tag "Setting", option "Space") to tags
// named by the option.
func tags(opts []tagOption) []metadata.Tag {
	var out []metadata.Tag
	for _, o := range opts {
		name := strings.TrimSpace(o.Name)
		if name == "" || len(name) > 200 || len(out) >= maxTags {
			continue
		}
		t := metadata.Tag{Name: name}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// contentRating is a ContentRating record: an age rating in one country.
type contentRating struct {
	Name     string `json:"name"`
	Country  string `json:"country"` // ISO 3166-1 alpha-3, lower case
	FullName string `json:"fullName"`
}

// maxRatings caps the certifications taken from one record.
const maxRatings = 100

// certifications converts content ratings, dropping ones without a rating
// or a known country.
func certifications(rs []contentRating) []metadata.Certification {
	var out []metadata.Certification
	for _, r := range rs {
		name, cc := clip(r.Name, 32), isoCountry(r.Country)
		if name == "" || cc == "" || len(out) == maxRatings {
			continue
		}
		c := metadata.Certification{Country: cc, Rating: name}
		if full := clip(r.FullName, 100); full != name {
			c.Note = full
		}
		out = append(out, c)
	}
	return out
}

// clip trims s, turns control characters into spaces and cuts it to max
// runes.
func clip(s string, max int) string {
	r := []rune(strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)))
	if len(r) > max {
		r = r[:max]
	}
	return string(r)
}

type remoteID struct {
	ID         string `json:"id"`
	Type       int    `json:"type"`
	SourceName string `json:"sourceName"`
}

type company struct {
	Name        string `json:"name"`
	CompanyType struct {
		Name string `json:"companyTypeName"`
	} `json:"companyType"`
}

type artwork struct {
	Image    string  `json:"image"`
	Language *string `json:"language"`
	Type     int     `json:"type"`
	Score    float64 `json:"score"`
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	SeasonID int64   `json:"seasonId"`
}

type translation struct {
	Language  string   `json:"language"`
	Name      string   `json:"name"`
	Overview  string   `json:"overview"`
	Tagline   string   `json:"tagline"`
	Aliases   []string `json:"aliases"`
	IsAlias   bool     `json:"isAlias"`
	IsPrimary bool     `json:"isPrimary"`
}

type translations struct {
	Names     []translation `json:"nameTranslations"`
	Overviews []translation `json:"overviewTranslations"`
	Alias     []string      `json:"alias"`
}

type seasonType struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	AlternateName string `json:"alternateName"`
}

type season struct {
	ID     int64      `json:"id"`
	Number int        `json:"number"`
	Name   string     `json:"name"`
	Image  string     `json:"image"`
	Type   seasonType `json:"type"`
}

type episode struct {
	ID             int64  `json:"id"`
	SeasonNumber   int    `json:"seasonNumber"`
	Number         int    `json:"number"`
	AbsoluteNumber int    `json:"absoluteNumber"`
	Name           string `json:"name"`
	Overview       string `json:"overview"`
	Aired          string `json:"aired"`
	Runtime        *int   `json:"runtime"`
	Image          string `json:"image"`
	FinaleType     string `json:"finaleType"`
	LinkedMovie    int64  `json:"linkedMovie"` // a TVDB movie ID
}

type links struct {
	Next *string `json:"next"`
}

// Caps on list lengths taken from one answer.
const (
	maxAliases  = 100
	maxArtwork  = 300
	maxNames    = 30 // genres, networks, studios, countries
	maxResults  = 50
	maxEpisodes = 50000
)

// artworksBase serves TVDB images; records sometimes give paths without it.
const artworksBase = "https://artworks.thetvdb.com"

// imageURL returns s as an absolute https URL, or "" if it isn't one.
func imageURL(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") {
		s = artworksBase + s
	}
	return httpsURL(s)
}

func httpsURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(s) > 2048 {
		return ""
	}
	return u.String()
}

var numericID = regexp.MustCompile(`^[1-9][0-9]{0,11}$`)

// validID reports whether id looks like a TVDB record ID.
func validID(id string) bool { return numericID.MatchString(id) }

// parseDate reads TVDB's dates: "2011-04-17" or "2024-05-01 12:34:56" (UTC).
func parseDate(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.DateOnly, time.DateTime, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func parseYear(s string) int {
	y, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || y < 1850 || y > 2300 {
		return 0
	}
	return y
}

// tvdbID formats a TVDB record ID, "" if it isn't a valid one.
func tvdbID(n int64) string {
	if n <= 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

var (
	imdbID  = regexp.MustCompile(`^tt[0-9]{5,10}$`)
	digitID = regexp.MustCompile(`^[1-9][0-9]{0,11}$`)
)

// externalIDs turns remoteIds into Curator IDs and links. TVDB names the
// source in sourceName ("IMDB", "TheMovieDB.com", "TV Maze", "Official
// Website"); matching ignores case, spaces and dots.
func externalIDs(rs []remoteID) ([]metadata.ID, []metadata.Link) {
	var ids []metadata.ID
	var ls []metadata.Link
	for _, r := range rs {
		v := strings.TrimSpace(r.ID)
		switch squash(r.SourceName) {
		case "imdb":
			if imdbID.MatchString(v) {
				ids = append(ids, metadata.ID{Provider: metadata.IMDb, Value: v})
			}
		case "themoviedbcom", "themoviedb", "tmdb":
			if digitID.MatchString(v) {
				ids = append(ids, metadata.ID{Provider: metadata.TMDB, Value: v})
			}
		case "tvmaze":
			if digitID.MatchString(v) {
				ids = append(ids, metadata.ID{Provider: metadata.TVMaze, Value: v})
			}
		case "officialwebsite":
			if u := httpsURL(v); u != "" && len(ls) < 5 {
				ls = append(ls, metadata.Link{Site: "Official Site", URL: u})
			}
		}
	}
	return dedupeIDs(ids), ls
}

func squash(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return -1
	}, s)
}

func dedupeIDs(ids []metadata.ID) []metadata.ID {
	out := ids[:0]
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// addName appends a trimmed, non-empty name not already present.
func addName(list []string, name string) []string {
	name = strings.TrimSpace(name)
	if name == "" || len(list) >= maxNames || slices.Contains(list, name) {
		return list
	}
	return append(list, name)
}

// Artwork type IDs from TVDB's /artwork/types. TVDB asks clients not to
// hard-code them, but its own Kodi scrapers do, and these are the values
// used here (thetvdb/metadata.tvshows.thetvdb.com.v4.python tvdb.py and
// thetvdb/metadata.movies.thetvdb.com.v4.python movies.py, ArtworkType).
// Types without a Curator ArtType (icons 5/18, ClearArt 22/24, season
// banners and backgrounds) are skipped.
const (
	artSeriesBanner     = 1
	artSeriesPoster     = 2
	artSeriesBackground = 3
	artSeasonPoster     = 7
	artSeriesClearLogo  = 23
	artMoviePoster      = 14
	artMovieBackground  = 15
	artMovieBanner      = 16
	artMovieClearLogo   = 25
)

func artType(t int) (metadata.ArtType, bool) {
	switch t {
	case artSeriesPoster, artMoviePoster:
		return metadata.ArtPoster, true
	case artSeriesBackground, artMovieBackground:
		return metadata.ArtBackground, true
	case artSeriesBanner, artMovieBanner:
		return metadata.ArtBanner, true
	case artSeriesClearLogo, artMovieClearLogo:
		return metadata.ArtLogo, true
	case artSeasonPoster:
		return metadata.ArtSeason, true
	}
	return "", false
}

func toArtwork(a artwork, t metadata.ArtType) (metadata.Artwork, bool) {
	u := imageURL(a.Image)
	if u == "" {
		return metadata.Artwork{}, false
	}
	lang := ""
	if a.Language != nil {
		lang = isoLanguage(*a.Language)
	}
	return metadata.Artwork{Type: t, URL: u, Language: lang, Width: max(a.Width, 0), Height: max(a.Height, 0), Score: a.Score}, true
}

// titleArtwork maps a record's artworks. Season posters go to seasonArt by
// TVDB season ID. poster is the record's best poster, used if no poster is
// listed (short records carry no artworks).
func titleArtwork(arts []artwork, poster string) (out []metadata.Artwork, seasonArt map[int64][]metadata.Artwork) {
	seasonArt = map[int64][]metadata.Artwork{}
	hasPoster := false
	for _, a := range arts {
		if len(out) >= maxArtwork {
			break
		}
		t, ok := artType(a.Type)
		if !ok {
			continue
		}
		art, ok := toArtwork(a, t)
		if !ok {
			continue
		}
		if t == metadata.ArtSeason {
			if a.SeasonID > 0 {
				seasonArt[a.SeasonID] = append(seasonArt[a.SeasonID], art)
			}
			continue
		}
		hasPoster = hasPoster || t == metadata.ArtPoster
		out = append(out, art)
	}
	if !hasPoster {
		if u := imageURL(poster); u != "" {
			out = append(out, metadata.Artwork{Type: metadata.ArtPoster, URL: u})
		}
	}
	return out, seasonArt
}

// names picks the display name, original name, overview and aliases.
// lang is the TVDB code asked for; orig the record's original language.
type names struct {
	Name, Original, Overview string
	Aliases                  []metadata.AltTitle
}

func pickNames(recordName, recordOverview, lang, orig string, tr translations, aliases []alias) names {
	n := names{Name: strings.TrimSpace(recordName), Original: strings.TrimSpace(recordName), Overview: strings.TrimSpace(recordOverview)}
	find := func(list []translation, code string, name bool) string {
		for _, t := range list {
			if !strings.EqualFold(t.Language, code) || t.IsAlias {
				continue
			}
			v := t.Overview
			if name {
				v = t.Name
			}
			if v = strings.TrimSpace(v); v != "" {
				return v
			}
		}
		return ""
	}
	if v := find(tr.Names, orig, true); v != "" {
		n.Original = v
	}
	if v := find(tr.Names, lang, true); v != "" {
		n.Name = v
	}
	if v := find(tr.Overviews, lang, false); v != "" {
		n.Overview = v
	} else if v := find(tr.Overviews, "eng", false); v != "" && n.Overview == "" {
		n.Overview = v
	}

	var out []metadata.AltTitle
	add := func(name, code string, typ metadata.AltType) {
		name = strings.TrimSpace(name)
		if name == "" || len(name) > 500 || len(out) >= maxAliases {
			return
		}
		a := metadata.AltTitle{Name: name, Language: isoLanguage(code), Type: typ}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	for _, t := range tr.Names {
		if t.IsAlias {
			add(t.Name, t.Language, metadata.AltSynonym)
		} else if !strings.EqualFold(t.Language, lang) {
			add(t.Name, t.Language, metadata.AltTranslation)
		}
		for _, a := range t.Aliases {
			add(a, t.Language, metadata.AltSynonym)
		}
	}
	for _, a := range aliases {
		add(a.Name, a.Language, metadata.AltSynonym)
	}
	for _, a := range tr.Alias {
		add(a, "", metadata.AltSynonym)
	}
	n.Aliases = out
	return n
}

// seriesStatus maps TVDB's series statuses (/series/statuses).
func seriesStatus(s string) metadata.Status {
	switch squash(s) {
	case "continuing":
		return metadata.StatusAiring
	case "ended":
		return metadata.StatusEnded
	case "upcoming":
		return metadata.StatusUpcoming
	}
	return metadata.StatusUnknown
}

// movieStatus maps TVDB's movie statuses (/movies/statuses).
func movieStatus(s string) metadata.Status {
	switch squash(s) {
	case "released":
		return metadata.StatusEnded
	case "announced", "planned", "preproduction", "inproduction", "postproduction", "filmingpostproduction", "filming", "rumored", "upcoming":
		return metadata.StatusUpcoming
	case "cancelled", "canceled":
		return metadata.StatusCancelled
	}
	return metadata.StatusUnknown
}

// langCode turns a caller's language into TVDB's code; "" means English.
func langCode(lang string) (string, error) {
	if strings.TrimSpace(lang) == "" {
		return "eng", nil
	}
	code, ok := LanguageCode(lang)
	if !ok {
		return "", fmt.Errorf("TVDB: unknown language %q; use an ISO 639-1 code such as \"en\"", lang)
	}
	return code, nil
}

// badData reports an answer that decoded but makes no sense.
func badData(path, detail string) error {
	return &provider.Error{Provider: "TVDB", Kind: provider.BadResponse, Method: "GET", Path: path, Detail: detail}
}
