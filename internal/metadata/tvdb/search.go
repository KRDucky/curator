package tvdb

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

// SearchOptions narrows a search.
type SearchOptions struct {
	Kind     metadata.Kind // Series or Movie; required
	Year     int           // 0 for any year
	Language string        // names and overviews in this language; "" means English
	Limit    int           // 0 means 20; at most 50
}

type searchHit struct {
	TVDBID           string            `json:"tvdb_id"`
	Type             string            `json:"type"`
	Name             string            `json:"name"`
	Year             string            `json:"year"`
	Overview         string            `json:"overview"`
	Overviews        map[string]string `json:"overviews"`
	Translations     map[string]string `json:"translations"`
	Aliases          []string          `json:"aliases"`
	ImageURL         string            `json:"image_url"`
	Thumbnail        string            `json:"thumbnail"`
	PrimaryLanguage  string            `json:"primary_language"`
	FirstAirTime     string            `json:"first_air_time"`
	TranslationLangs []string          `json:"translations_with_lang"`
}

// Search finds series or movies by name, in TVDB's order.
func (c *Client) Search(ctx context.Context, query string, opt SearchOptions) ([]metadata.SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 200 {
		return nil, errors.New("TVDB: search needs a name of 1 to 200 characters")
	}
	var typ string
	switch opt.Kind {
	case metadata.Series:
		typ = "series"
	case metadata.Movie:
		typ = "movie"
	default:
		return nil, fmt.Errorf("TVDB: search kind must be series or movie, not %q", opt.Kind)
	}
	code, err := langCode(opt.Language)
	if err != nil {
		return nil, err
	}
	limit := opt.Limit
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, maxResults)
	q := url.Values{"query": {query}, "type": {typ}, "limit": {strconv.Itoa(limit)}}
	if opt.Year > 0 {
		q.Set("year", strconv.Itoa(opt.Year))
	}
	var resp struct {
		Data []searchHit `json:"data"`
	}
	if err := c.get(ctx, "/search", q, &resp); err != nil {
		return nil, fmt.Errorf("TVDB search: %w", err)
	}
	var out []metadata.SearchResult
	for _, h := range resp.Data {
		if len(out) >= limit {
			break
		}
		if h.Type != typ || !validID(h.TVDBID) {
			continue
		}
		r := metadata.SearchResult{
			Kind:             opt.Kind,
			ID:               metadata.ID{Provider: metadata.TVDB, Value: h.TVDBID},
			Name:             strings.TrimSpace(h.Name),
			OriginalName:     strings.TrimSpace(h.Name),
			OriginalLanguage: isoLanguage(h.PrimaryLanguage),
			Year:             parseYear(h.Year),
			Overview:         strings.TrimSpace(h.Overview),
			Poster:           imageURL(h.ImageURL),
			Rank:             len(out),
		}
		if v := strings.TrimSpace(h.Translations[code]); v != "" {
			r.Name = v
		}
		if v := strings.TrimSpace(h.Overviews[code]); v != "" {
			r.Overview = v
		}
		if r.Poster == "" {
			r.Poster = imageURL(h.Thumbnail)
		}
		if r.Year == 0 {
			if d := parseDate(h.FirstAirTime); !d.IsZero() {
				r.Year = d.Year()
			}
		}
		r.Aliases = hitAliases(h, code)
		out = append(out, r)
	}
	return out, nil
}

// hitAliases lists the other names a hit carries: aliases, then
// translations other than the one shown, in a stable order.
func hitAliases(h searchHit, code string) []metadata.AltTitle {
	var out []metadata.AltTitle
	add := func(a metadata.AltTitle) {
		a.Name = strings.TrimSpace(a.Name)
		if a.Name != "" && len(a.Name) <= 500 && len(out) < maxAliases && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	for _, a := range h.Aliases {
		add(metadata.AltTitle{Name: a, Type: metadata.AltSynonym})
	}
	langs := make([]string, 0, len(h.Translations))
	for l := range h.Translations {
		langs = append(langs, l)
	}
	slices.Sort(langs)
	for _, l := range langs {
		if l != code {
			add(metadata.AltTitle{Name: h.Translations[l], Language: isoLanguage(l), Type: metadata.AltTranslation})
		}
	}
	return out
}

var remoteIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type baseRecord struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	Year             string `json:"year"`
	Image            string `json:"image"`
	Overview         string `json:"overview"`
	OriginalLanguage string `json:"originalLanguage"`
	FirstAired       string `json:"firstAired"`
}

// FindByRemoteID finds TVDB series and movies by another site's ID: an IMDb
// ID ("tt0944947") or a TMDB ID. A bare TMDB number can match both a series
// and a movie; check Kind.
func (c *Client) FindByRemoteID(ctx context.Context, remoteID string) ([]metadata.SearchResult, error) {
	remoteID = strings.TrimSpace(remoteID)
	if !remoteIDPattern.MatchString(remoteID) {
		return nil, fmt.Errorf("TVDB: %q isn't an ID TVDB can look up", remoteID)
	}
	var resp struct {
		Data []struct {
			Series *baseRecord `json:"series"`
			Movie  *baseRecord `json:"movie"`
		} `json:"data"`
	}
	if err := c.get(ctx, "/search/remoteid/"+remoteID, nil, &resp); err != nil {
		return nil, fmt.Errorf("TVDB remote ID lookup: %w", err)
	}
	var out []metadata.SearchResult
	add := func(b *baseRecord, kind metadata.Kind) {
		id := ""
		if b != nil {
			id = tvdbID(b.ID)
		}
		if id == "" || len(out) >= maxResults {
			return
		}
		r := metadata.SearchResult{
			Kind:             kind,
			ID:               metadata.ID{Provider: metadata.TVDB, Value: id},
			Name:             strings.TrimSpace(b.Name),
			OriginalName:     strings.TrimSpace(b.Name),
			OriginalLanguage: isoLanguage(b.OriginalLanguage),
			Year:             parseYear(b.Year),
			Overview:         strings.TrimSpace(b.Overview),
			Poster:           imageURL(b.Image),
			Rank:             len(out),
		}
		if r.Year == 0 {
			if d := parseDate(b.FirstAired); !d.IsZero() {
				r.Year = d.Year()
			}
		}
		if !slices.ContainsFunc(out, func(o metadata.SearchResult) bool { return o.ID == r.ID && o.Kind == kind }) {
			out = append(out, r)
		}
	}
	for _, d := range resp.Data {
		add(d.Series, metadata.Series)
		add(d.Movie, metadata.Movie)
	}
	return out, nil
}

// ErrUpdatesTooOld means the asked-for change window starts further back
// than /updates reaches.
var ErrUpdatesTooOld = errors.New("TVDB keeps changes for 90 days only")

// Updated returns the IDs of series or movies TVDB changed since the given
// time, oldest change first, each once. since must be less than 89 days ago:
// TVDB keeps 90 days of changes, so a copy older than that must refresh its
// titles one by one instead.
func (c *Client) Updated(ctx context.Context, kind metadata.Kind, since time.Time) ([]string, error) {
	var typ string
	switch kind {
	case metadata.Series:
		typ = "series"
	case metadata.Movie:
		typ = "movies"
	default:
		return nil, fmt.Errorf("TVDB: updates kind must be series or movie, not %q", kind)
	}
	now := c.now()
	if now.Sub(since) > MaxUpdatesAge {
		return nil, fmt.Errorf("%w: changes since %s are out of reach; refresh the titles one by one instead", ErrUpdatesTooOld, since.UTC().Format(time.DateOnly))
	}
	if since.After(now) {
		return nil, fmt.Errorf("TVDB: updates since %s is in the future", since.UTC().Format(time.DateTime))
	}

	seen := map[string]bool{}
	var out []string
	for page := 0; ; page++ {
		if page >= c.maxUpdatePages {
			return nil, fmt.Errorf("TVDB: more than %d pages of %s changes; refresh the titles one by one instead", c.maxUpdatePages, typ)
		}
		var resp struct {
			Data []struct {
				RecordType string `json:"recordType"`
				EntityType string `json:"entityType"`
				RecordID   int64  `json:"recordId"`
			} `json:"data"`
			Links *links `json:"links"`
		}
		q := url.Values{
			"since":  {strconv.FormatInt(since.Unix(), 10)},
			"type":   {typ},
			"action": {"update"},
			"page":   {strconv.Itoa(page)},
		}
		if err := c.get(ctx, "/updates", q, &resp); err != nil {
			return nil, fmt.Errorf("TVDB updates: %w", err)
		}
		for _, u := range resp.Data {
			et := u.EntityType
			if et == "" {
				et = u.RecordType
			}
			id := tvdbID(u.RecordID)
			if et != typ || id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
		if len(resp.Data) == 0 || (resp.Links != nil && (resp.Links.Next == nil || *resp.Links.Next == "")) {
			break
		}
	}
	return out, nil
}
