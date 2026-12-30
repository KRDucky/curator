package tmdb

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

// Caps on lists taken from one answer. TMDB's real lists are well under
// these; they only stop a broken or hostile answer from growing without end.
const (
	maxAliases     = 300
	maxArtPerType  = 50
	maxSeasons     = 200
	maxEpisodes    = 3000 // per season, and per episode group in total
	maxGroups      = 100  // episode groups per series, groups per episode group
	maxNames       = 50   // genres, networks, studios, countries
	maxResults     = 100  // search and find results per page
	maxKeywords    = 200
	maxRatings     = 300
	maxChangePages = 500 // 100 IDs a page
)

// Shared pieces of TMDB's JSON.
type (
	named struct {
		Name string `json:"name"`
	}
	image struct {
		FilePath    string  `json:"file_path"`
		Language    string  `json:"iso_639_1"`
		Width       int     `json:"width"`
		Height      int     `json:"height"`
		VoteAverage float64 `json:"vote_average"`
	}
	images struct {
		Posters   []image `json:"posters"`
		Backdrops []image `json:"backdrops"`
		Logos     []image `json:"logos"`
	}
	altTitle struct {
		Country string `json:"iso_3166_1"`
		Title   string `json:"title"`
		Type    string `json:"type"`
	}
	translation struct {
		Country  string `json:"iso_3166_1"`
		Language string `json:"iso_639_1"`
		Data     struct {
			Name  string `json:"name"`  // TV
			Title string `json:"title"` // movies
		} `json:"data"`
	}
	externalIDs struct {
		IMDb string `json:"imdb_id"`
		TVDB int64  `json:"tvdb_id"`
	}
	keyword struct {
		Name string `json:"name"`
	}
)

var (
	idRe       = regexp.MustCompile(`^[0-9]{1,10}$`)
	groupIDRe  = regexp.MustCompile(`^[0-9a-zA-Z]{1,64}$`)
	imdbRe     = regexp.MustCompile(`^tt[0-9]{1,10}$`)
	filePathRe = regexp.MustCompile(`^/[A-Za-z0-9_.\-]{1,200}$`)
	countryRe  = regexp.MustCompile(`^[A-Z]{2}$`)
	isoLangRe  = regexp.MustCompile(`^[a-z]{2}$`)
)

// idString turns a TMDB numeric ID into Curator's string form; "" if invalid.
func idString(id int64) string {
	if id <= 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

// ImageURL builds an absolute image URL from a TMDB file path such as
// "/abc.jpg". It returns "" for an empty or suspicious path.
func (c *Client) ImageURL(filePath string) string {
	if filePath == "" || strings.Contains(filePath, "..") || !filePathRe.MatchString(filePath) {
		return ""
	}
	return c.imageBase + c.imageSize + filePath
}

func (c *Client) artwork(t metadata.ArtType, list []image) []metadata.Artwork {
	var out []metadata.Artwork
	for _, im := range list {
		if len(out) == maxArtPerType {
			break
		}
		u := c.ImageURL(im.FilePath)
		if u == "" {
			continue
		}
		out = append(out, metadata.Artwork{Type: t, URL: u, Language: lang(im.Language), Width: max(im.Width, 0), Height: max(im.Height, 0), Score: im.VoteAverage})
	}
	return out
}

// imageSet converts an images answer, falling back to the record's own
// poster and backdrop when the answer has none.
func (c *Client) imageSet(im images, poster, backdrop string) []metadata.Artwork {
	var out []metadata.Artwork
	out = append(out, c.artwork(metadata.ArtPoster, im.Posters)...)
	out = append(out, c.artwork(metadata.ArtBackground, im.Backdrops)...)
	out = append(out, c.artwork(metadata.ArtLogo, im.Logos)...)
	if len(im.Posters) == 0 {
		out = append(out, c.artwork(metadata.ArtPoster, []image{{FilePath: poster}})...)
	}
	if len(im.Backdrops) == 0 {
		out = append(out, c.artwork(metadata.ArtBackground, []image{{FilePath: backdrop}})...)
	}
	return out
}

// mergeImages adds b's images to a, skipping file paths a already has.
func mergeImages(a, b images) images {
	add := func(dst, src []image) []image {
		seen := map[string]bool{}
		for _, im := range dst {
			seen[im.FilePath] = true
		}
		for _, im := range src {
			if !seen[im.FilePath] {
				dst = append(dst, im)
				seen[im.FilePath] = true
			}
		}
		return dst
	}
	a.Posters = add(a.Posters, b.Posters)
	a.Backdrops = add(a.Backdrops, b.Backdrops)
	a.Logos = add(a.Logos, b.Logos)
	return a
}

// date parses TMDB's "2006-01-02" (or a full timestamp); zero if it can't.
func date(s string) time.Time {
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func year(t time.Time) int {
	if t.IsZero() {
		return 0
	}
	return t.Year()
}

// lang keeps a valid ISO 639-1 code, else "".
func lang(s string) string {
	if isoLangRe.MatchString(s) {
		return s
	}
	return ""
}

// country keeps a valid ISO 3166-1 code, else "".
func country(s string) string {
	if countryRe.MatchString(s) {
		return s
	}
	return ""
}

// names takes the non-empty, distinct names from a list, capped.
func names(list []named) []string {
	var out []string
	for _, n := range list {
		s := strings.TrimSpace(n.Name)
		if s == "" || slices.Contains(out, s) {
			continue
		}
		if len(out) == maxNames {
			break
		}
		out = append(out, s)
	}
	return out
}

func countries(list []string) []string {
	var out []string
	for _, s := range list {
		if c := country(s); c != "" && !slices.Contains(out, c) && len(out) < maxNames {
			out = append(out, c)
		}
	}
	return out
}

// extIDs turns TMDB's external IDs into Curator IDs, the TMDB ID first.
func extIDs(tmdbID string, x externalIDs, imdbFallback string) []metadata.ID {
	ids := []metadata.ID{{Provider: metadata.TMDB, Value: tmdbID}}
	imdb := x.IMDb
	if imdb == "" {
		imdb = imdbFallback
	}
	if imdbRe.MatchString(imdb) {
		ids = append(ids, metadata.ID{Provider: metadata.IMDb, Value: imdb})
	}
	if x.TVDB > 0 {
		ids = append(ids, metadata.ID{Provider: metadata.TVDB, Value: strconv.FormatInt(x.TVDB, 10)})
	}
	return ids
}

// aliases builds a title's other names from alternative titles and
// translations, skipping the main names and repeats.
func aliases(main []string, alts []altTitle, trans []translation) []metadata.AltTitle {
	var out []metadata.AltTitle
	seen := map[metadata.AltTitle]bool{}
	add := func(a metadata.AltTitle) {
		a.Name = strings.TrimSpace(a.Name)
		if a.Name == "" || slices.Contains(main, a.Name) || seen[a] || len(out) == maxAliases {
			return
		}
		seen[a] = true
		out = append(out, a)
	}
	for _, a := range alts {
		add(metadata.AltTitle{Name: a.Title, Country: country(a.Country), Type: metadata.AltRegional})
	}
	for _, t := range trans {
		n := t.Data.Name
		if n == "" {
			n = t.Data.Title
		}
		add(metadata.AltTitle{Name: n, Language: lang(t.Language), Country: country(t.Country), Type: metadata.AltTranslation})
	}
	return out
}

// tags turns TMDB keywords into tags. TMDB doesn't rank keywords or mark
// spoilers, so Rank stays 0 and Spoiler false.
func tags(list []keyword) []metadata.Tag {
	var out []metadata.Tag
	seen := map[string]bool{}
	for _, k := range list {
		s := strings.TrimSpace(k.Name)
		if s == "" || seen[s] || len(s) > 200 {
			continue
		}
		if len(out) == maxKeywords {
			break
		}
		seen[s] = true
		out = append(out, metadata.Tag{Name: s})
	}
	return out
}

// links keeps the homepage if it's an absolute https URL.
func links(homepage string) []metadata.Link {
	if u := httpsURL(homepage); u != "" {
		return []metadata.Link{{Site: "Official Site", URL: u}}
	}
	return nil
}

func httpsURL(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "https://") || len(s) > 2048 || strings.ContainsFunc(s, func(r rune) bool { return r < 0x21 || r == 0x7f }) {
		return ""
	}
	return s
}

func seriesStatus(s string) metadata.Status {
	switch s {
	case "Returning Series":
		return metadata.StatusAiring
	case "Planned", "In Production", "Pilot":
		return metadata.StatusUpcoming
	case "Ended":
		return metadata.StatusEnded
	case "Canceled", "Cancelled":
		return metadata.StatusCancelled
	}
	return metadata.StatusUnknown
}

func movieStatus(s string) metadata.Status {
	switch s {
	case "Released":
		return metadata.StatusEnded
	case "Rumored", "Planned", "In Production", "Post Production":
		return metadata.StatusUpcoming
	case "Canceled", "Cancelled":
		return metadata.StatusCancelled
	}
	return metadata.StatusUnknown
}

// clean trims s, turns control characters into spaces and cuts it to max
// runes.
func clean(s string, max int) string {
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

type credits struct {
	Cast []struct{ Name, Character string }
	Crew []struct{ Name, Job string }
}

func (c credits) apply(t *metadata.Title, rating float64) {
	if rating > 0 && rating <= 10 {
		t.Rating = rating
	}
	for _, v := range c.Cast {
		if strings.TrimSpace(v.Name) != "" {
			t.Cast = append(t.Cast, metadata.Credit{Name: v.Name, Role: v.Character})
		}
		if len(t.Cast) == maxNames {
			break
		}
	}
	for _, v := range c.Crew {
		if strings.TrimSpace(v.Name) != "" {
			t.Crew = append(t.Crew, metadata.Credit{Name: v.Name, Role: v.Job})
		}
		if len(t.Crew) == maxNames {
			break
		}
	}
}
