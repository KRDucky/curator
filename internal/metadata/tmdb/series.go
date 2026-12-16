package tmdb

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/metadata"
)

// Details is a series or movie with the TMDB extras Title has no field for.
type Details struct {
	Title metadata.Title
	// Ratings are age ratings by country: TV content ratings, or movie
	// certifications from release dates.
	Ratings []Rating
}

type seasonSummary struct {
	ID           int64  `json:"id"`
	SeasonNumber int    `json:"season_number"`
	Name         string `json:"name"`
	Overview     string `json:"overview"`
	AirDate      string `json:"air_date"`
	PosterPath   string `json:"poster_path"`
}

type episodeGroupSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type int    `json:"type"`
}

type seriesAnswer struct {
	ID                  int64           `json:"id"`
	Name                string          `json:"name"`
	OriginalName        string          `json:"original_name"`
	OriginalLanguage    string          `json:"original_language"`
	Overview            string          `json:"overview"`
	FirstAirDate        string          `json:"first_air_date"`
	Status              string          `json:"status"`
	EpisodeRunTime      []int           `json:"episode_run_time"`
	Genres              []named         `json:"genres"`
	OriginCountry       []string        `json:"origin_country"`
	Networks            []named         `json:"networks"`
	ProductionCompanies []named         `json:"production_companies"`
	NumberOfEpisodes    int             `json:"number_of_episodes"`
	Adult               bool            `json:"adult"`
	Homepage            string          `json:"homepage"`
	PosterPath          string          `json:"poster_path"`
	BackdropPath        string          `json:"backdrop_path"`
	Seasons             []seasonSummary `json:"seasons"`
	LastEpisodeToAir    *struct {
		Runtime int `json:"runtime"`
	} `json:"last_episode_to_air"`

	ExternalIDs       externalIDs `json:"external_ids"`
	AlternativeTitles struct {
		Results []altTitle `json:"results"`
	} `json:"alternative_titles"`
	Translations struct {
		Translations []translation `json:"translations"`
	} `json:"translations"`
	ContentRatings struct {
		Results []struct {
			Country string `json:"iso_3166_1"`
			Rating  string `json:"rating"`
		} `json:"results"`
	} `json:"content_ratings"`
	Keywords struct {
		Results []keyword `json:"results"`
	} `json:"keywords"`
	Images        images `json:"images"`
	EpisodeGroups struct {
		Results []episodeGroupSummary `json:"results"`
	} `json:"episode_groups"`
}

// Series returns a series with its external IDs, other names, keywords
// (as Tags), artwork,
// season list (without episodes; see Season) and episode groups (see
// EpisodeGroup), in one call, or two when the original language's images
// need fetching separately.
func (c *Client) Series(ctx context.Context, id string) (*Details, error) {
	if !idRe.MatchString(id) {
		return nil, fmt.Errorf("TMDB series: %q isn't a TMDB ID", id)
	}
	path := "tv/" + id
	q := c.langQuery()
	q.Set("append_to_response", strings.Join(seriesAppend, ","))
	q.Set("include_image_language", c.imageLanguages())
	var a seriesAnswer
	if err := c.get(ctx, path, q, &a); err != nil {
		return nil, err
	}
	if idString(a.ID) != id {
		return nil, badResponse("GET", path, "answer is for another series")
	}
	ol := lang(a.OriginalLanguage)
	if err := c.originalImages(ctx, path, ol, &a.Images); err != nil {
		return nil, err
	}

	t := metadata.Title{
		Kind:             metadata.Series,
		Source:           metadata.TMDB,
		SourceID:         id,
		IDs:              extIDs(id, a.ExternalIDs, ""),
		Name:             a.Name,
		OriginalName:     a.OriginalName,
		OriginalLanguage: ol,
		Aliases:          aliases([]string{a.Name, a.OriginalName}, a.AlternativeTitles.Results, a.Translations.Translations),
		Overview:         a.Overview,
		FirstAired:       date(a.FirstAirDate),
		Status:           seriesStatus(a.Status),
		Genres:           names(a.Genres),
		Tags:             tags(a.Keywords.Results),
		Countries:        countries(a.OriginCountry),
		Networks:         names(a.Networks),
		Studios:          names(a.ProductionCompanies),
		EpisodeCount:     max(a.NumberOfEpisodes, 0),
		Adult:            a.Adult,
		Artwork:          c.imageSet(a.Images, a.PosterPath, a.BackdropPath),
		Links:            links(a.Homepage),
	}
	t.Year = year(t.FirstAired)
	if len(a.EpisodeRunTime) > 0 && a.EpisodeRunTime[0] > 0 {
		t.Runtime = a.EpisodeRunTime[0]
	} else if a.LastEpisodeToAir != nil && a.LastEpisodeToAir.Runtime > 0 {
		t.Runtime = a.LastEpisodeToAir.Runtime
	}
	for _, s := range a.Seasons {
		if len(t.Seasons) == maxSeasons {
			break
		}
		if s.SeasonNumber < 0 {
			continue
		}
		t.Seasons = append(t.Seasons, metadata.Season{
			Number:   s.SeasonNumber,
			Name:     s.Name,
			Overview: s.Overview,
			Aired:    date(s.AirDate),
			Artwork:  c.artwork(metadata.ArtSeason, []image{{FilePath: s.PosterPath}}),
		})
	}
	t.Orderings = orderings(a.EpisodeGroups.Results)

	d := &Details{Title: t}
	for _, r := range a.ContentRatings.Results {
		if cc := country(r.Country); cc != "" && strings.TrimSpace(r.Rating) != "" && len(d.Ratings) < maxRatings {
			d.Ratings = append(d.Ratings, Rating{Country: cc, Rating: strings.TrimSpace(r.Rating)})
		}
	}
	return d, nil
}

// originalImages fetches images in the original language when the detail
// call's include_image_language didn't cover it (an anime's Japanese
// posters, say) and merges them in.
func (c *Client) originalImages(ctx context.Context, path, original string, im *images) error {
	if original == "" || slices.Contains(strings.Split(c.imageLanguages(), ","), original) {
		return nil
	}
	var extra images
	q := url.Values{"include_image_language": {original}}
	if err := c.get(ctx, path+"/images", q, &extra); err != nil {
		return err
	}
	*im = mergeImages(*im, extra)
	return nil
}

// Season returns one season with its episodes in TMDB's default (aired)
// order. Season 0 holds specials.
func (c *Client) Season(ctx context.Context, seriesID string, number int) (*metadata.Season, error) {
	if !idRe.MatchString(seriesID) {
		return nil, fmt.Errorf("TMDB season: %q isn't a TMDB ID", seriesID)
	}
	if number < 0 || number > 10000 {
		return nil, fmt.Errorf("TMDB season: season %d is out of range", number)
	}
	path := "tv/" + seriesID + "/season/" + strconv.Itoa(number)
	var a struct {
		SeasonNumber int       `json:"season_number"`
		Name         string    `json:"name"`
		Overview     string    `json:"overview"`
		AirDate      string    `json:"air_date"`
		PosterPath   string    `json:"poster_path"`
		Episodes     []episode `json:"episodes"`
	}
	if err := c.get(ctx, path, c.langQuery(), &a); err != nil {
		return nil, err
	}
	if a.SeasonNumber != number {
		return nil, badResponse("GET", path, "answer is for another season")
	}
	s := &metadata.Season{
		Number:   number,
		Name:     a.Name,
		Overview: a.Overview,
		Aired:    date(a.AirDate),
		Artwork:  c.artwork(metadata.ArtSeason, []image{{FilePath: a.PosterPath}}),
	}
	for _, e := range a.Episodes {
		if len(s.Episodes) == maxEpisodes {
			break
		}
		if ep, ok := c.episode(e, e.SeasonNumber, e.EpisodeNumber); ok {
			s.Episodes = append(s.Episodes, ep)
		}
	}
	return s, nil
}

type episode struct {
	ID            int64  `json:"id"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	Order         int    `json:"order"` // position in an episode group, from 0
	Name          string `json:"name"`
	Overview      string `json:"overview"`
	AirDate       string `json:"air_date"`
	Runtime       int    `json:"runtime"`
	StillPath     string `json:"still_path"`
	EpisodeType   string `json:"episode_type"`
}

// episode converts e, numbered season/number. ok is false if e has no ID.
func (c *Client) episode(e episode, season, number int) (metadata.Episode, bool) {
	id := idString(e.ID)
	if id == "" || season < 0 || number < 0 {
		return metadata.Episode{}, false
	}
	ep := metadata.Episode{
		SourceID: id,
		Season:   season,
		Number:   number,
		Name:     e.Name,
		Overview: e.Overview,
		Aired:    date(e.AirDate),
		Runtime:  max(e.Runtime, 0),
		Still:    c.ImageURL(e.StillPath),
	}
	switch e.EpisodeType {
	case "finale":
		ep.Finale = "season"
	case "mid_season":
		ep.Finale = "mid-season"
	}
	return ep, true
}

// orderingTypes maps TMDB episode group types to Curator's.
var orderingTypes = map[int]metadata.OrderingType{
	1: metadata.OrderAired,      // Original air date
	2: metadata.OrderAbsolute,   // Absolute
	3: metadata.OrderDVD,        // DVD
	4: metadata.OrderDigital,    // Digital
	5: metadata.OrderStoryArc,   // Story arc
	6: metadata.OrderProduction, // Production
	7: metadata.OrderAlternate,  // TV: a network's own broadcast order
}

func orderingType(t int) metadata.OrderingType {
	if o, ok := orderingTypes[t]; ok {
		return o
	}
	return metadata.OrderOther
}

func orderings(list []episodeGroupSummary) []metadata.Ordering {
	var out []metadata.Ordering
	for _, g := range list {
		if len(out) == maxGroups {
			break
		}
		if !groupIDRe.MatchString(g.ID) {
			continue
		}
		out = append(out, metadata.Ordering{ID: g.ID, Type: orderingType(g.Type), Name: g.Name})
	}
	return out
}

// EpisodeGroups lists a series' episode groups: its other episode orders.
func (c *Client) EpisodeGroups(ctx context.Context, seriesID string) ([]metadata.Ordering, error) {
	if !idRe.MatchString(seriesID) {
		return nil, fmt.Errorf("TMDB episode groups: %q isn't a TMDB ID", seriesID)
	}
	var a struct {
		Results []episodeGroupSummary `json:"results"`
	}
	if err := c.get(ctx, "tv/"+seriesID+"/episode_groups", nil, &a); err != nil {
		return nil, err
	}
	return orderings(a.Results), nil
}

// EpisodeGroup returns one episode group as an ordering and its seasons.
// Each group becomes a season numbered by its order (a group at order 0 is
// usually specials); episodes are numbered from 1 within it. Episode
// SourceIDs are TMDB episode IDs, the same as in Season, which is how an
// episode's place in this order maps to its aired season and number. In an
// absolute ordering, Absolute counts episodes across groups, specials
// (order 0) excluded.
func (c *Client) EpisodeGroup(ctx context.Context, groupID string) (metadata.Ordering, []metadata.Season, error) {
	if !groupIDRe.MatchString(groupID) {
		return metadata.Ordering{}, nil, fmt.Errorf("TMDB episode group: %q isn't an episode group ID", groupID)
	}
	path := "tv/episode_group/" + groupID
	var a struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Type   int    `json:"type"`
		Groups []struct {
			Name     string    `json:"name"`
			Order    int       `json:"order"`
			Episodes []episode `json:"episodes"`
		} `json:"groups"`
	}
	if err := c.get(ctx, path, nil, &a); err != nil {
		return metadata.Ordering{}, nil, err
	}
	if a.ID != groupID {
		return metadata.Ordering{}, nil, badResponse("GET", path, "answer is for another episode group")
	}
	o := metadata.Ordering{ID: a.ID, Type: orderingType(a.Type), Name: a.Name}
	var seasons []metadata.Season
	total, absolute := 0, 0
	for _, g := range a.Groups {
		if len(seasons) == maxGroups {
			break
		}
		if g.Order < 0 {
			continue
		}
		s := metadata.Season{Number: g.Order, Name: g.Name}
		slices.SortStableFunc(g.Episodes, func(x, y episode) int { return x.Order - y.Order })
		for i, e := range g.Episodes {
			if total == maxEpisodes {
				break
			}
			ep, ok := c.episode(e, g.Order, i+1)
			if !ok {
				continue
			}
			if o.Type == metadata.OrderAbsolute && g.Order > 0 {
				absolute++
				ep.Absolute = absolute
			}
			s.Episodes = append(s.Episodes, ep)
			total++
		}
		seasons = append(seasons, s)
	}
	return o, seasons, nil
}
