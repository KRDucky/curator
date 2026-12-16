package tvdb

import (
	"context"
	"fmt"
	"net/url"

	"github.com/KRDucky/curator/internal/metadata"
)

type release struct {
	Country string `json:"country"`
	Date    string `json:"date"`
}

type movieRecord struct {
	ID               int64      `json:"id"`
	Name             string     `json:"name"`
	Year             string     `json:"year"`
	Image            string     `json:"image"`
	Runtime          *int       `json:"runtime"`
	OriginalCountry  string     `json:"originalCountry"`
	OriginalLanguage string     `json:"originalLanguage"`
	LastUpdated      string     `json:"lastUpdated"`
	Status           status     `json:"status"`
	FirstRelease     *release   `json:"first_release"`
	Releases         []release  `json:"releases"`
	Aliases          []alias    `json:"aliases"`
	Artworks         []artwork  `json:"artworks"`
	Genres           []genre    `json:"genres"`
	RemoteIDs        []remoteID `json:"remoteIds"`
	Studios          []struct {
		Name string `json:"name"`
	} `json:"studios"`
	Companies struct {
		Studio     []company `json:"studio"`
		Network    []company `json:"network"`
		Production []company `json:"production"`
	} `json:"companies"`
	ProductionCountries []struct {
		Country string `json:"country"`
	} `json:"production_countries"`
	Translations   translations    `json:"translations"`
	TagOptions     []tagOption     `json:"tagOptions"`
	ContentRatings []contentRating `json:"contentRatings"`
}

// Movie returns a movie. lang works as for Series.
func (c *Client) Movie(ctx context.Context, id, lang string) (*metadata.Title, error) {
	if !validID(id) {
		return nil, fmt.Errorf("TVDB: %q isn't a movie ID", id)
	}
	code, err := langCode(lang)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data movieRecord `json:"data"`
	}
	q := url.Values{"meta": {"translations"}, "short": {"false"}}
	if err := c.get(ctx, "/movies/"+id+"/extended", q, &resp); err != nil {
		return nil, fmt.Errorf("TVDB movie %s: %w", id, err)
	}
	r := resp.Data
	sid := tvdbID(r.ID)
	if sid == "" {
		return nil, badData("/movies/"+id+"/extended", "movie record has no ID")
	}
	ext, ls := externalIDs(r.RemoteIDs)
	n := pickNames(r.Name, "", code, r.OriginalLanguage, r.Translations, r.Aliases)
	t := &metadata.Title{
		Kind:             metadata.Movie,
		Source:           metadata.TVDB,
		SourceID:         sid,
		IDs:              append([]metadata.ID{{Provider: metadata.TVDB, Value: sid}}, ext...),
		Name:             n.Name,
		OriginalName:     n.Original,
		OriginalLanguage: isoLanguage(r.OriginalLanguage),
		Aliases:          n.Aliases,
		Overview:         n.Overview,
		Year:             parseYear(r.Year),
		Status:           movieStatus(r.Status.Name),
		Links:            ls,
		UpdatedAt:        parseDate(r.LastUpdated),
	}
	if r.FirstRelease != nil {
		t.FirstAired = parseDate(r.FirstRelease.Date)
	}
	if t.FirstAired.IsZero() {
		for _, rel := range r.Releases {
			if d := parseDate(rel.Date); !d.IsZero() && (t.FirstAired.IsZero() || d.Before(t.FirstAired)) {
				t.FirstAired = d
			}
		}
	}
	if t.Year == 0 && !t.FirstAired.IsZero() {
		t.Year = t.FirstAired.Year()
	}
	if r.Runtime != nil && *r.Runtime > 0 && *r.Runtime < 1000 {
		t.Runtime = *r.Runtime
	}
	for _, g := range r.Genres {
		t.Genres = addName(t.Genres, g.Name)
	}
	for _, code := range append([]string{r.OriginalCountry}, countryCodes(r.ProductionCountries)...) {
		if cc := isoCountry(code); cc != "" {
			t.Countries = addName(t.Countries, cc)
		}
	}
	t.Tags = tags(r.TagOptions)
	t.Certifications = certifications(r.ContentRatings)
	for _, s := range r.Studios {
		t.Studios = addName(t.Studios, s.Name)
	}
	for _, list := range [][]company{r.Companies.Studio, r.Companies.Production} {
		for _, co := range list {
			t.Studios = addName(t.Studios, co.Name)
		}
	}
	for _, co := range r.Companies.Network {
		t.Networks = addName(t.Networks, co.Name)
	}
	t.Artwork, _ = titleArtwork(r.Artworks, r.Image)
	return t, nil
}

func countryCodes(pcs []struct {
	Country string `json:"country"`
}) []string {
	out := make([]string, 0, len(pcs))
	for _, p := range pcs {
		out = append(out, p.Country)
	}
	return out
}
