package tmdb

import (
	"context"
	"fmt"
	"strings"

	"github.com/KRDucky/curator/internal/metadata"
)

type movieAnswer struct {
	Credits             credits  `json:"credits"`
	Rating              float64  `json:"vote_average"`
	ID                  int64    `json:"id"`
	IMDbID              string   `json:"imdb_id"`
	Title               string   `json:"title"`
	OriginalTitle       string   `json:"original_title"`
	OriginalLanguage    string   `json:"original_language"`
	Overview            string   `json:"overview"`
	ReleaseDate         string   `json:"release_date"`
	Status              string   `json:"status"`
	Runtime             int      `json:"runtime"`
	Genres              []named  `json:"genres"`
	OriginCountry       []string `json:"origin_country"`
	ProductionCountries []struct {
		Country string `json:"iso_3166_1"`
	} `json:"production_countries"`
	ProductionCompanies []named `json:"production_companies"`
	Adult               bool    `json:"adult"`
	Homepage            string  `json:"homepage"`
	PosterPath          string  `json:"poster_path"`
	BackdropPath        string  `json:"backdrop_path"`
	BelongsToCollection *struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"belongs_to_collection"`

	ExternalIDs       externalIDs `json:"external_ids"`
	AlternativeTitles struct {
		Titles []altTitle `json:"titles"`
	} `json:"alternative_titles"`
	Translations struct {
		Translations []translation `json:"translations"`
	} `json:"translations"`
	ReleaseDates struct {
		Results []struct {
			Country      string `json:"iso_3166_1"`
			ReleaseDates []struct {
				Certification string `json:"certification"`
				Type          int    `json:"type"`
				Note          string `json:"note"`
			} `json:"release_dates"`
		} `json:"results"`
	} `json:"release_dates"`
	Keywords struct {
		Keywords []keyword `json:"keywords"`
	} `json:"keywords"`
	Images images `json:"images"`
}

// theatrical is TMDB's release type for a cinema release.
const theatrical = 3

// Movie returns a movie with its external IDs, other names, artwork,
// collection, keywords (as Tags) and certifications: per country the
// theatrical one, else the first one given.
func (c *Client) Movie(ctx context.Context, id string) (*metadata.Title, error) {
	if !idRe.MatchString(id) {
		return nil, fmt.Errorf("TMDB movie: %q isn't a TMDB ID", id)
	}
	path := "movie/" + id
	q := c.langQuery()
	q.Set("append_to_response", strings.Join(movieAppend, ","))
	q.Set("include_image_language", c.imageLanguages())
	var a movieAnswer
	if err := c.get(ctx, path, q, &a); err != nil {
		return nil, err
	}
	if idString(a.ID) != id {
		return nil, badResponse("GET", path, "answer is for another movie")
	}
	ol := lang(a.OriginalLanguage)
	if err := c.originalImages(ctx, path, ol, &a.Images); err != nil {
		return nil, err
	}

	cs := a.OriginCountry
	if len(cs) == 0 {
		for _, p := range a.ProductionCountries {
			cs = append(cs, p.Country)
		}
	}
	t := metadata.Title{
		Kind:             metadata.Movie,
		Source:           metadata.TMDB,
		SourceID:         id,
		IDs:              extIDs(id, a.ExternalIDs, a.IMDbID),
		Name:             a.Title,
		OriginalName:     a.OriginalTitle,
		OriginalLanguage: ol,
		Aliases:          aliases([]string{a.Title, a.OriginalTitle}, a.AlternativeTitles.Titles, a.Translations.Translations),
		Overview:         a.Overview,
		FirstAired:       date(a.ReleaseDate),
		Status:           movieStatus(a.Status),
		Runtime:          max(a.Runtime, 0),
		Genres:           names(a.Genres),
		Tags:             tags(a.Keywords.Keywords),
		Countries:        countries(cs),
		Studios:          names(a.ProductionCompanies),
		Adult:            a.Adult,
		Artwork:          c.imageSet(a.Images, a.PosterPath, a.BackdropPath),
		Links:            links(a.Homepage),
	}
	t.Year = year(t.FirstAired)
	if b := a.BelongsToCollection; b != nil {
		if cid := idString(b.ID); cid != "" {
			t.Collection = &metadata.Collection{ID: cid, Name: b.Name}
		}
	}

	for _, r := range a.ReleaseDates.Results {
		cc := country(r.Country)
		if cc == "" || len(t.Certifications) == maxRatings {
			continue
		}
		var cert *metadata.Certification
		for _, rd := range r.ReleaseDates {
			v := strings.TrimSpace(rd.Certification)
			if v == "" {
				continue
			}
			if cert == nil || rd.Type == theatrical {
				cert = &metadata.Certification{Country: cc, Rating: v, Note: clean(rd.Note, 100)}
			}
			if rd.Type == theatrical {
				break
			}
		}
		if cert != nil {
			t.Certifications = append(t.Certifications, *cert)
		}
	}
	a.Credits.apply(&t, a.Rating)
	return &t, nil
}
