// Package migrate reads library inventories without modifying the source.
package migrate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

type Source struct {
	OnlyPath       string                      `json:",omitempty"`
	RootLibraries  map[string]metadata.Library `json:",omitempty"`
	IncludeWanted  bool                        `json:",omitempty"`
	ImportProfiles bool
	ImportHistory  bool
	App            string
	URL            string
	Roots          map[string]string
	Library        metadata.Library
}

type Entry struct {
	ExpectedFiles int  `json:",omitempty"`
	NoFiles       bool `json:",omitempty"`
	Wanted        bool `json:",omitempty"`
	episodeError  string
	sourceKey     string // the source's own ID, if it isn't a number
	RootLibrary   metadata.Library
	MixedRoot     bool
	SourceID      int
	Episodes      []Episode `json:"-"`
	Name          string
	Year          int
	Library       metadata.Library
	IDs           []metadata.ID
	Monitored     bool
	TrackNew      *bool `json:",omitempty"`
	Profile       string
	SourcePath    string
	Root          string
	Folder        string
	Problem       string
}

var sourceClient = &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

const maxResponse = 128 << 20

// The source only receives GET requests and the fixed Scryer inventory query.
// Redirects must never forward an API key, including to another LAN service.
func (s Source) fetch(ctx context.Context, key, endpoint string, body []byte, out any) error {
	return s.read(ctx, key, endpoint, body, func(r io.Reader) error {
		data, err := io.ReadAll(io.LimitReader(r, maxResponse+1))
		if err != nil || len(data) > maxResponse {
			return errors.New("source response incomplete or over 128 MiB")
		}
		if bytes.Equal(bytes.TrimSpace(data), []byte("null")) || json.Unmarshal(data, out) != nil {
			return errors.New("unexpected source response, check the API base path and version")
		}
		return nil
	})
}

func (s Source) read(ctx context.Context, key, endpoint string, body []byte, consume func(io.Reader) error) error {
	u, err := url.Parse(s.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("use an HTTP or HTTPS base URL without credentials, query or fragment")
	}
	if strings.TrimSpace(key) == "" {
		return errors.New("set CURATOR_MIGRATION_KEY to the source API key")
	}
	client := sourceClient

	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	route, query, _ := strings.Cut(endpoint, "?")
	target := u.JoinPath(route)
	target.RawQuery = query
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid source address")
	}
	if s.App == "scryer" {
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.Header.Set("X-Api-Key", key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("could not reach source, check URL, TLS and timeout")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("source returned HTTP %d for %s", resp.StatusCode, endpoint)
	}
	return consume(resp.Body)
}

// Sonarr and Radarr send the entire catalogue in one array. Limit both
// the decompressed response and reads for any single record so a huge
// unneeded field cannot exhaust memory before the decoder returns.
func readCatalogue(r io.Reader, consume func(*json.Decoder) error) error {
	total := &io.LimitedReader{R: r, N: 1<<30 + 1}
	const window = 8 << 20
	record := &io.LimitedReader{R: total, N: window}
	d := json.NewDecoder(record)
	invalid := errors.New("incomplete or invalid catalogue (limits are 1 GiB, 500000 titles and 8 MiB per record)")
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return invalid
	}
	for count := 0; ; count++ {
		record.N = window
		if !d.More() {
			break
		}
		if count >= 500000 {
			return invalid
		}
		start := d.InputOffset()
		if err := consume(d); err != nil {
			return err
		}
		if d.InputOffset()-start > window {
			return invalid
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim(']') {
		return invalid
	}
	if _, err := d.Token(); err != io.EOF || total.N == 0 || record.N == 0 {
		return invalid
	}
	return nil
}

func Inventory(ctx context.Context, s Source, key string) ([]Entry, error) {
	var rows []Entry
	switch s.App {
	case "sonarr", "radarr":
		endpoint := "api/v3/series"
		if s.App == "radarr" {
			endpoint = "api/v3/movie"
		}
		used := map[int]bool{}
		err := s.read(ctx, key, endpoint, nil, func(r io.Reader) error {
			return readCatalogue(r, func(d *json.Decoder) error {
				var t struct {
					HasFile                                          *bool
					Statistics                                       struct{ EpisodeFileCount *int }
					Title, Path, SeriesType, MonitorNewItems, ImdbID string
					ID, Year, TmdbID, TvdbID, QualityProfileID       int
					Monitored                                        bool
				}
				if err := d.Decode(&t); err != nil {
					return errors.New("invalid or oversized source title")
				}
				if t.ID <= 0 || used[t.ID] {
					return errors.New("missing or repeated source title ID")
				}
				used[t.ID] = true
				e := Entry{SourceID: t.ID, Name: t.Title, Year: t.Year, SourcePath: t.Path, Monitored: t.Monitored, Profile: strconv.Itoa(t.QualityProfileID), Library: metadata.LibraryTV}
				if s.App == "radarr" {
					e.Library = metadata.LibraryMovies
					if t.HasFile != nil && *t.HasFile {
						e.ExpectedFiles = 1
					}
					e.NoFiles = t.HasFile != nil && !*t.HasFile
				} else {
					switch strings.ToLower(t.MonitorNewItems) {
					case "all", "none":
						e.TrackNew = new(strings.EqualFold(t.MonitorNewItems, "all"))
					case "":
					default:
						return errors.New("unsupported Sonarr monitorNewItems setting")
					}
					if n := t.Statistics.EpisodeFileCount; n != nil && *n > 0 {
						e.ExpectedFiles = *n
					}
					e.NoFiles = t.Statistics.EpisodeFileCount != nil && *t.Statistics.EpisodeFileCount == 0
				}
				if s.App == "sonarr" && t.SeriesType == "anime" {
					e.Library = metadata.LibraryAnime
				}
				if t.TvdbID > 0 {
					e.IDs = append(e.IDs, metadata.ID{Provider: metadata.TVDB, Value: strconv.Itoa(t.TvdbID)})
				}
				if t.TmdbID > 0 {
					e.IDs = append(e.IDs, metadata.ID{Provider: metadata.TMDB, Value: strconv.Itoa(t.TmdbID)})
				}
				if t.ImdbID != "" {
					e.IDs = append(e.IDs, metadata.ID{Provider: metadata.IMDb, Value: t.ImdbID})
				}
				rows = append(rows, e)
				return nil
			})
		})
		if err != nil {
			return nil, err
		}
	case "scryer":
		seen := map[string]bool{}
		for {
			body, _ := json.Marshal(map[string]any{"query": inventoryQuery, "variables": map[string]int{"offset": len(rows)}})
			var result struct {
				Errors []json.RawMessage
				Data   struct {
					Titles *struct {
						HasMore bool
						Items   []scryerTitle
					}
				}
			}
			if err := s.fetch(ctx, key, "graphql", body, &result); err != nil {
				return nil, err
			}
			page := result.Data.Titles
			if len(result.Errors) > 0 || page == nil || page.Items == nil {
				return nil, errors.New("could not read Scryer inventory, check key permissions and GraphQL schema")
			}
			for _, t := range page.Items {
				if t.ID == "" || seen[t.ID] {
					return nil, errors.New("received a missing or repeated title ID, retry outside library edits")
				}
				seen[t.ID] = true
				rows = append(rows, t.entry())
			}
			if !page.HasMore {
				break
			}
			if len(page.Items) == 0 || len(rows) >= 500000 {
				return nil, errors.New("pagination for Scryer stalled or exceeded 500000 titles")
			}
		}
	default:
		return nil, errors.New("source app must be sonarr, radarr or scryer")
	}
	// The order of a reply means nothing. Everything after this, including
	// which title an interrupted import continues with, relies on one order.
	for i := range rows {
		slices.SortFunc(rows[i].IDs, byProvider)
		rows[i].IDs = slices.Compact(rows[i].IDs)
	}
	slices.SortStableFunc(rows, byKey)
	return rows, nil
}

const inventoryQuery = `query CuratorInventory($offset: Int!) {
 titles(offset:$offset,limit:50) {
  hasMore
  items { id name year facet monitored qualityProfileId rootFolderPath
   externalIds { source kind value } mediaFiles { filePath } }
 }
}`

type scryerTitle struct {
	ID, Name, Facet, QualityProfileID, RootFolderPath string
	Year                                              int
	Monitored                                         bool
	ExternalIDs                                       []struct{ Source, Kind, Value string }
	MediaFiles                                        []struct{ FilePath string }
}

func (t scryerTitle) entry() Entry {
	e := Entry{sourceKey: t.ID, Name: t.Name, Year: t.Year, Profile: t.QualityProfileID, Monitored: t.Monitored}
	switch strings.ToLower(t.Facet) {
	case "movie", "movies":
		e.Library = metadata.LibraryMovies
	case "series", "tv":
		e.Library = metadata.LibraryTV
	case "anime":
		e.Library = metadata.LibraryAnime
	case "anime_movie", "anime_movies":
		e.Library = metadata.LibraryAnimeMovies
	default:
		e.Problem = "unknown Scryer media facet"
		return e
	}
	for _, x := range t.ExternalIDs {
		kind := strings.ToLower(x.Kind)
		if kind != "" && kind != "title" && kind != "anime" && kind != string(e.Library.Kind()) {
			continue
		}
		id := metadata.ID{Provider: metadata.Provider(strings.ToLower(x.Source)), Value: x.Value}
		if id.Check() == nil {
			e.IDs = append(e.IDs, id)
		}
	}
	root := strings.TrimRight(strings.ReplaceAll(t.RootFolderPath, "\\", "/"), "/")
	slices.SortFunc(t.MediaFiles, func(a, b struct{ FilePath string }) int { return strings.Compare(a.FilePath, b.FilePath) })
	for _, f := range t.MediaFiles {
		p := strings.ReplaceAll(f.FilePath, "\\", "/")
		rel, ok := strings.CutPrefix(p, root+"/")
		folder, _, nested := strings.Cut(rel, "/")
		if root == "" || !ok || !nested || path.Clean(p) != p || folder == "" || e.SourcePath != "" && e.SourcePath != root+"/"+folder {
			e.Problem = "Scryer files do not identify one title folder below the root"
			return e
		}
		e.SourcePath = root + "/" + folder
	}
	if e.SourcePath == "" {
		e.Problem = "Scryer has no visible media file to identify the title folder"
	}
	return e
}

// DiscoverRoots reads source paths only. User confirmation of a destination
// is required before Plan performs any filesystem checks.
func (s Source) DiscoverRoots(ctx context.Context, key string) ([]string, error) {
	var paths []string
	switch s.App {
	case "sonarr", "radarr":
		var roots []struct{ Path string }
		if err := s.fetch(ctx, key, "api/v3/rootfolder", nil, &roots); err != nil {
			return nil, err
		}
		for _, r := range roots {
			paths = append(paths, r.Path)
		}
	case "scryer":
		rows, err := Inventory(ctx, s, key)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.Problem == "" && row.SourcePath != "" {
				paths = append(paths, path.Dir(row.SourcePath))
			}
		}
	default:
		return nil, errors.New("unknown source")
	}
	unique := map[string]bool{}
	out := []string{}
	for _, p := range paths {
		p = strings.TrimRight(strings.ReplaceAll(p, "\\", "/"), "/")
		if p == "" || strings.ContainsAny(p, "\r\n\x00") || unique[rootKey(p)] {
			continue
		}
		unique[rootKey(p)] = true
		if len(p) == 2 && p[1] == ':' {
			p += "/"
		}
		out = append(out, p)
	}
	slices.Sort(out)
	return out, nil
}

func normalizeRoot(p string) string {
	return rootKey(strings.TrimRight(strings.ReplaceAll(p, "\\", "/"), "/"))
}

// Drive-letter paths and Windows network shares are case insensitive.
// Keep the original spelling for display and for the relative folder.
func rootKey(p string) string {
	if (len(p) >= 2 && p[1] == ':') || strings.HasPrefix(p, "//") {
		return strings.ToLower(p)
	}
	return p
}
