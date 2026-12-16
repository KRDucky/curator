// Package anilist is Curator's client for the AniList GraphQL API
// (https://graphql.anilist.co): anime search, one title by AniList ID, and a
// batch lookup of up to 50 IDs for refreshes. It returns Curator's metadata
// types; it doesn't cache or store anything itself.
//
// AniList needs no key for public data. Its terms
// (https://docs.anilist.co/guide/terms-of-use) forbid using the API as a
// backup or data store and forbid hoarding or mass collection: Curator must
// not mirror AniList in bulk, and stores only the titles users look up or
// have in their library. The rate limit is 90 requests a minute, currently
// lowered to 30; clients that ignore 429 and Retry-After get blocked.
package anilist

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/provider"
)

// DefaultBaseURL is AniList's GraphQL endpoint.
const DefaultBaseURL = "https://graphql.anilist.co"

// MaxBatch is the most IDs Titles accepts in one call (AniList's page size).
const MaxBatch = 50

// MaxPerPage is the most search results asked for.
const MaxPerPage = 25

var (
	//go:embed media.graphql
	mediaFragment string
	//go:embed title.graphql
	titleQuery string
	//go:embed batch.graphql
	batchQuery string
	//go:embed search.graphql
	searchQuery string
)

// Config sets up a Client. Zero fields get defaults.
type Config struct {
	BaseURL   string // DefaultBaseURL if empty; tests point it at httptest
	UserAgent string
	HTTP      *http.Client
	Log       *slog.Logger
	// Rate and Burst override the default limit of one request every two
	// seconds with a burst of 3 (AniList's degraded 30 a minute). Tests set
	// Rate to rate.Inf.
	Rate  rate.Limit
	Burst int
}

// Client calls AniList.
type Client struct {
	p *provider.Client
}

// New returns a client.
func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if cfg.Rate == 0 {
		cfg.Rate = rate.Every(2 * time.Second)
	}
	if cfg.Burst <= 0 {
		cfg.Burst = 3
	}
	p, err := provider.New(provider.Config{
		Name:        "AniList",
		BaseURL:     cfg.BaseURL,
		Rate:        cfg.Rate,
		Burst:       cfg.Burst,
		UserAgent:   cfg.UserAgent,
		HTTP:        cfg.HTTP,
		Log:         cfg.Log,
		Inspect:     func(_ int, h http.Header) time.Duration { return holdBack(h, time.Now()) },
		ErrorDetail: errorMessage,
	})
	if err != nil {
		return nil, err
	}
	return &Client{p: p}, nil
}

// holdBack pauses calls when AniList says the budget is all but spent: until
// X-RateLimit-Reset, or a minute (its timeout window) if that's missing.
func holdBack(h http.Header, now time.Time) time.Duration {
	switch h.Get("X-RateLimit-Remaining") {
	case "0", "1":
	default:
		return 0
	}
	const window = time.Minute
	if v, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		d := time.Unix(v, 0).Sub(now)
		if d <= 0 {
			return 0
		}
		return min(d, window)
	}
	return window
}

// SearchOptions narrows a search.
type SearchOptions struct {
	// Formats limits results to these formats; empty means any.
	Formats []metadata.Format
	// Adult includes adult titles; they're left out by default.
	Adult bool
	// PerPage is how many results to return, 1 to MaxPerPage (default 10).
	PerPage int
}

// Search finds anime by name, best match first.
func (c *Client) Search(ctx context.Context, query string, opt SearchOptions) ([]metadata.SearchResult, error) {
	if query == "" {
		return nil, errors.New("AniList search: the search text is empty")
	}
	per := opt.PerPage
	if per <= 0 {
		per = 10
	}
	per = min(per, MaxPerPage)
	vars := map[string]any{"search": query, "perPage": per}
	if len(opt.Formats) > 0 {
		var fs []string
		for _, f := range opt.Formats {
			af, ok := formatToAniList[f]
			if !ok {
				return nil, fmt.Errorf("AniList search: unknown format %q", f)
			}
			fs = append(fs, af)
		}
		vars["formats"] = fs
	}
	if !opt.Adult {
		vars["isAdult"] = false
	}
	var data struct {
		Page *struct {
			Media []searchMedia `json:"media"`
		} `json:"Page"`
	}
	if err := c.query(ctx, searchQuery, vars, &data); err != nil {
		return nil, err
	}
	if data.Page == nil {
		return nil, c.badResponse("search answer has no page")
	}
	var out []metadata.SearchResult
	for _, m := range data.Page.Media {
		if len(out) == per {
			break
		}
		if r, ok := m.result(len(out)); ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// Title returns one anime by AniList ID. An unknown ID is provider.ErrNotFound.
func (c *Client) Title(ctx context.Context, id string) (metadata.Title, error) {
	n, err := parseID(id)
	if err != nil {
		return metadata.Title{}, err
	}
	var data struct {
		Media *media `json:"Media"`
	}
	if err := c.query(ctx, titleQuery+mediaFragment, map[string]any{"id": n}, &data); err != nil {
		return metadata.Title{}, err
	}
	if data.Media == nil {
		return metadata.Title{}, &provider.Error{Provider: "AniList", Kind: provider.NotFound, Method: http.MethodPost, Path: "/", Detail: "no anime with ID " + id}
	}
	t, ok := data.Media.title()
	if !ok {
		return metadata.Title{}, c.badResponse("answer has no valid anime")
	}
	return t, nil
}

// Titles looks up to MaxBatch anime by AniList ID in one request, for
// refreshes. IDs AniList doesn't know are simply missing from the result;
// the order follows AniList's answer, not ids.
func (c *Client) Titles(ctx context.Context, ids []string) ([]metadata.Title, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > MaxBatch {
		return nil, fmt.Errorf("AniList: %d IDs asked for at once; the limit is %d", len(ids), MaxBatch)
	}
	nums := make([]int, 0, len(ids))
	for _, id := range ids {
		n, err := parseID(id)
		if err != nil {
			return nil, err
		}
		nums = append(nums, n)
	}
	var data struct {
		Page *struct {
			Media []media `json:"media"`
		} `json:"Page"`
	}
	if err := c.query(ctx, batchQuery+mediaFragment, map[string]any{"ids": nums, "perPage": MaxBatch}, &data); err != nil {
		return nil, err
	}
	if data.Page == nil {
		return nil, c.badResponse("batch answer has no page")
	}
	var out []metadata.Title
	for _, m := range data.Page.Media {
		if len(out) == MaxBatch {
			break
		}
		if t, ok := m.title(); ok {
			out = append(out, t)
		}
	}
	return out, nil
}

func parseID(id string) (int, error) {
	n, err := strconv.Atoi(id)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("AniList ID %q isn't a positive number", id)
	}
	return n, nil
}

// gqlError is one entry of a GraphQL "errors" array.
type gqlError struct {
	Message string `json:"message"`
	Status  int    `json:"status"`
}

// errorMark starts the part of an error's Detail that errorMessage added.
const errorMark = "AniList says: "

// errorMessage is the provider client's ErrorDetail hook: it keeps the first
// GraphQL error message of a refused query. It sees only the answer body.
func errorMessage(_ int, body []byte) string {
	var env struct {
		Errors []gqlError `json:"errors"`
	}
	if json.Unmarshal(body, &env) != nil || len(env.Errors) == 0 {
		return ""
	}
	m := strings.TrimSpace(clip(env.Errors[0].Message, 200))
	if m == "" {
		return ""
	}
	return errorMark + m
}

// query sends a GraphQL query and decodes "data" into out. AniList reports
// errors in an "errors" array, with HTTP 200, 400 or 404. The shared
// provider client already turns a 404 into provider.ErrNotFound and other
// 4xx into an error (without the body); an error array on a 200 answer is
// handled here.
func (c *Client) query(ctx context.Context, q string, vars map[string]any, out any) error {
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []gqlError      `json:"errors"`
	}
	in := map[string]any{"query": q, "variables": vars}
	if err := c.p.PostJSON(ctx, "/", nil, in, &env); err != nil {
		var pe *provider.Error
		if errors.As(err, &pe) && pe.Kind == provider.Failed && pe.Status == http.StatusBadRequest {
			if _, msg, ok := strings.Cut(pe.Detail, errorMark); ok {
				pe.Detail = "AniList refused the query: " + msg
			} else {
				pe.Detail = "AniList refused the query (a Curator bug or an AniList schema change)"
			}
		}
		return err
	}
	if len(env.Errors) > 0 {
		e := env.Errors[0]
		kind := provider.Failed
		if e.Status == http.StatusNotFound || e.Message == "Not Found." {
			kind = provider.NotFound
		}
		return &provider.Error{Provider: "AniList", Kind: kind, Method: http.MethodPost, Path: "/", Status: e.Status, Detail: "AniList error: " + clip(e.Message, 200)}
	}
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return c.badResponse("answer has no data")
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return &provider.Error{Provider: "AniList", Kind: provider.BadResponse, Method: http.MethodPost, Path: "/", Detail: "answer isn't the expected JSON", Err: err}
	}
	return nil
}

func (c *Client) badResponse(detail string) error {
	return &provider.Error{Provider: "AniList", Kind: provider.BadResponse, Method: http.MethodPost, Path: "/", Detail: detail}
}
