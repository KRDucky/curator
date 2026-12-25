package tvdb

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/metadata"
)

// SeasonTypes are the episode orders TVDB lists, as used in
// /series/{id}/episodes/{season-type}. "default" is the series' own default
// order, usually "official" (aired).
var SeasonTypes = []string{"default", "official", "dvd", "absolute", "alternate", "regional", "altdvd", "alttwo"}

func orderingType(t string) metadata.OrderingType {
	switch t {
	case "official":
		return metadata.OrderAired
	case "dvd", "altdvd":
		return metadata.OrderDVD
	case "absolute":
		return metadata.OrderAbsolute
	case "alternate", "alttwo":
		return metadata.OrderAlternate
	case "regional":
		return metadata.OrderRegional
	}
	return metadata.OrderOther
}

type seriesRecord struct {
	ID                int64           `json:"id"`
	Name              string          `json:"name"`
	Overview          string          `json:"overview"`
	Year              string          `json:"year"`
	FirstAired        string          `json:"firstAired"`
	Image             string          `json:"image"`
	OriginalCountry   string          `json:"originalCountry"`
	OriginalLanguage  string          `json:"originalLanguage"`
	AverageRuntime    *int            `json:"averageRuntime"`
	DefaultSeasonType int64           `json:"defaultSeasonType"`
	LastUpdated       string          `json:"lastUpdated"`
	Status            status          `json:"status"`
	Aliases           []alias         `json:"aliases"`
	Artworks          []artwork       `json:"artworks"`
	Genres            []genre         `json:"genres"`
	Companies         []company       `json:"companies"`
	OriginalNetwork   *company        `json:"originalNetwork"`
	LatestNetwork     *company        `json:"latestNetwork"`
	RemoteIDs         []remoteID      `json:"remoteIds"`
	Seasons           []season        `json:"seasons"`
	SeasonTypes       []seasonType    `json:"seasonTypes"`
	Translations      translations    `json:"translations"`
	Tags              []tagOption     `json:"tags"`
	ContentRatings    []contentRating `json:"contentRatings"`
}

// Series returns a series with its seasons and episodes in the series'
// default order, and the other orders TVDB has for it in Orderings. lang is
// the language for names and overviews: ISO 639-1 ("en") or a TVDB code
// ("eng"); empty means English.
func (c *Client) Series(ctx context.Context, id, lang string) (*metadata.Title, error) {
	if !validID(id) {
		return nil, fmt.Errorf("TVDB: %q isn't a series ID", id)
	}
	code, err := langCode(lang)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data seriesRecord `json:"data"`
	}
	q := url.Values{"meta": {"translations"}, "short": {"false"}, "language": {code}}
	if err := c.get(ctx, "/series/"+id+"/extended", q, &resp); err != nil {
		return nil, fmt.Errorf("TVDB series %s: %w", id, err)
	}
	r := resp.Data
	if tvdbID(r.ID) == "" {
		return nil, badData("/series/"+id+"/extended", "series record has no ID")
	}
	t := seriesTitle(r, code)

	seasons, err := c.episodes(ctx, tvdbID(r.ID), "default", code)
	if err != nil {
		return nil, err
	}
	// Season names and posters come from the extended record's seasons of
	// the default type.
	_, seasonArt := titleArtwork(r.Artworks, "")
	for i := range seasons {
		for _, s := range r.Seasons {
			if s.Number != seasons[i].Number || s.Type.ID != r.DefaultSeasonType {
				continue
			}
			seasons[i].Name = strings.TrimSpace(s.Name)
			seasons[i].Artwork = seasonArt[s.ID]
			if len(seasons[i].Artwork) == 0 {
				if u := imageURL(s.Image); u != "" {
					seasons[i].Artwork = []metadata.Artwork{{Type: metadata.ArtSeason, URL: u}}
				}
			}
		}
		if seasons[i].Number > 0 {
			t.EpisodeCount += len(seasons[i].Episodes)
		}
	}
	t.Seasons = seasons
	return t, nil
}

func seriesTitle(r seriesRecord, code string) *metadata.Title {
	id := tvdbID(r.ID)
	ext, ls := externalIDs(r.RemoteIDs)
	n := pickNames(r.Name, r.Overview, code, r.OriginalLanguage, r.Translations, r.Aliases)
	t := &metadata.Title{
		Kind:             metadata.Series,
		Source:           metadata.TVDB,
		SourceID:         id,
		IDs:              append([]metadata.ID{{Provider: metadata.TVDB, Value: id}}, ext...),
		Name:             n.Name,
		OriginalName:     n.Original,
		OriginalLanguage: isoLanguage(r.OriginalLanguage),
		Aliases:          n.Aliases,
		Overview:         n.Overview,
		FirstAired:       parseDate(r.FirstAired),
		Year:             parseYear(r.Year),
		Status:           seriesStatus(r.Status.Name),
		Links:            ls,
		UpdatedAt:        parseDate(r.LastUpdated),
	}
	if t.Year == 0 && !t.FirstAired.IsZero() {
		t.Year = t.FirstAired.Year()
	}
	if r.AverageRuntime != nil && *r.AverageRuntime > 0 && *r.AverageRuntime < 1000 {
		t.Runtime = *r.AverageRuntime
	}
	for _, g := range r.Genres {
		t.Genres = addName(t.Genres, g.Name)
	}
	t.Tags = tags(r.Tags)
	t.Certifications = certifications(r.ContentRatings)
	if cc := isoCountry(r.OriginalCountry); cc != "" {
		t.Countries = []string{cc}
	}
	for _, n := range []*company{r.OriginalNetwork, r.LatestNetwork} {
		if n != nil {
			t.Networks = addName(t.Networks, n.Name)
		}
	}
	for _, co := range r.Companies {
		switch squash(co.CompanyType.Name) {
		case "network":
			t.Networks = addName(t.Networks, co.Name)
		case "studio", "productioncompany":
			t.Studios = addName(t.Studios, co.Name)
		}
	}
	t.Artwork, _ = titleArtwork(r.Artworks, r.Image)

	defaultType := ""
	for _, st := range r.SeasonTypes {
		if st.ID == r.DefaultSeasonType {
			defaultType = st.Type
		}
	}
	for _, st := range r.SeasonTypes {
		typ := strings.TrimSpace(st.Type)
		if typ == defaultType || typ == "default" || !slices.Contains(SeasonTypes, typ) {
			continue
		}
		if slices.ContainsFunc(t.Orderings, func(o metadata.Ordering) bool { return o.ID == typ }) {
			continue
		}
		name := strings.TrimSpace(st.AlternateName)
		if name == "" {
			name = strings.TrimSpace(st.Name)
		}
		t.Orderings = append(t.Orderings, metadata.Ordering{ID: typ, Type: orderingType(typ), Name: name})
	}
	return t
}

// Episodes returns a series' seasons and episodes in one TVDB season type
// (an Ordering ID, or "default"). Episode Season and Number are in that
// order. lang works as for Series.
func (c *Client) Episodes(ctx context.Context, id, seasonType, lang string) ([]metadata.Season, error) {
	if !validID(id) {
		return nil, fmt.Errorf("TVDB: %q isn't a series ID", id)
	}
	if !slices.Contains(SeasonTypes, seasonType) {
		return nil, fmt.Errorf("TVDB: unknown season type %q; use one of %s", seasonType, strings.Join(SeasonTypes, ", "))
	}
	code, err := langCode(lang)
	if err != nil {
		return nil, err
	}
	return c.episodes(ctx, id, seasonType, code)
}

func (c *Client) episodes(ctx context.Context, id, seasonType, code string) ([]metadata.Season, error) {
	path := "/series/" + id + "/episodes/" + seasonType + "/" + code
	var all []episode
	for page := 0; ; page++ {
		if page >= c.maxEpisodePages {
			return nil, fmt.Errorf("TVDB series %s: more than %d pages of episodes; not reading further", id, c.maxEpisodePages)
		}
		var resp struct {
			Data struct {
				Episodes []episode `json:"episodes"`
			} `json:"data"`
			Links *links `json:"links"`
		}
		if err := c.get(ctx, path, url.Values{"page": {strconv.Itoa(page)}}, &resp); err != nil {
			return nil, fmt.Errorf("TVDB series %s episodes (%s): %w", id, seasonType, err)
		}
		all = append(all, resp.Data.Episodes...)
		if len(all) > maxEpisodes {
			return nil, badData(path, fmt.Sprintf("more than %d episodes", maxEpisodes))
		}
		if len(resp.Data.Episodes) == 0 || (resp.Links != nil && (resp.Links.Next == nil || *resp.Links.Next == "")) {
			break
		}
	}
	return group(all), nil
}

// group sorts episodes into seasons, in season and episode order.
func group(eps []episode) []metadata.Season {
	bySeason := map[int]*metadata.Season{}
	var nums []int
	for _, e := range eps {
		sid := tvdbID(e.ID)
		if sid == "" || e.SeasonNumber < 0 || e.Number < 0 {
			continue
		}
		ep := metadata.Episode{
			SourceID: sid,
			Season:   e.SeasonNumber,
			Number:   e.Number,
			Absolute: max(e.AbsoluteNumber, 0),
			Name:     strings.TrimSpace(e.Name),
			Overview: strings.TrimSpace(e.Overview),
			Aired:    parseDate(e.Aired),
			Still:    imageURL(e.Image),
			Finale:   finale(e.FinaleType),
		}
		if e.Runtime != nil && *e.Runtime > 0 && *e.Runtime < 1000 {
			ep.Runtime = *e.Runtime
		}
		if m := tvdbID(e.LinkedMovie); m != "" {
			ep.Film = metadata.ID{Provider: metadata.TVDB, Value: m}
		}
		s, ok := bySeason[e.SeasonNumber]
		if !ok {
			s = &metadata.Season{Number: e.SeasonNumber}
			bySeason[e.SeasonNumber] = s
			nums = append(nums, e.SeasonNumber)
		}
		s.Episodes = append(s.Episodes, ep)
		if !ep.Aired.IsZero() && (s.Aired.IsZero() || ep.Aired.Before(s.Aired)) {
			s.Aired = ep.Aired
		}
	}
	slices.Sort(nums)
	out := make([]metadata.Season, 0, len(nums))
	for _, n := range nums {
		s := bySeason[n]
		slices.SortStableFunc(s.Episodes, func(a, b metadata.Episode) int { return a.Number - b.Number })
		out = append(out, *s)
	}
	return out
}

func finale(s string) string {
	switch squash(s) {
	case "season":
		return "season"
	case "series":
		return "series"
	case "midseason":
		return "mid-season"
	}
	return ""
}

// Translation is a title's name and overview in one language.
type Translation struct {
	Language  string // ISO 639-1, "" if TVDB's code has none
	Name      string
	Overview  string
	Tagline   string // movies only
	Aliases   []string
	IsPrimary bool // the title's original language
}

// SeriesTranslation returns a series' name and overview in lang (ISO 639-1
// or a TVDB code).
func (c *Client) SeriesTranslation(ctx context.Context, id, lang string) (*Translation, error) {
	return c.translation(ctx, "series", id, lang)
}

// MovieTranslation returns a movie's name, overview and tagline in lang.
func (c *Client) MovieTranslation(ctx context.Context, id, lang string) (*Translation, error) {
	return c.translation(ctx, "movies", id, lang)
}

func (c *Client) translation(ctx context.Context, kind, id, lang string) (*Translation, error) {
	if !validID(id) {
		return nil, fmt.Errorf("TVDB: %q isn't a %s ID", id, kind)
	}
	if lang == "" {
		return nil, fmt.Errorf("TVDB: translation needs a language")
	}
	code, err := langCode(lang)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data translation `json:"data"`
	}
	if err := c.get(ctx, "/"+kind+"/"+id+"/translations/"+code, nil, &resp); err != nil {
		return nil, fmt.Errorf("TVDB %s %s translation (%s): %w", kind, id, code, err)
	}
	d := resp.Data
	tr := &Translation{
		Language:  isoLanguage(d.Language),
		Name:      strings.TrimSpace(d.Name),
		Overview:  strings.TrimSpace(d.Overview),
		Tagline:   strings.TrimSpace(d.Tagline),
		IsPrimary: d.IsPrimary,
	}
	for _, a := range d.Aliases {
		if a = strings.TrimSpace(a); a != "" && len(tr.Aliases) < maxAliases && !slices.Contains(tr.Aliases, a) {
			tr.Aliases = append(tr.Aliases, a)
		}
	}
	return tr, nil
}
