package connections

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/google/uuid"
)

// Membership identifies one addition. Never create, rename, remove or
// replace a collection, or infer a match by title.
type Membership struct {
	Collection, Movie, CollectionName, MovieName string
}

func (s Store) Membership(ctx context.Context, connection, title uuid.UUID, approved *Membership) (Membership, error) {
	var empty Membership
	d, err := s.read(ctx, connection)
	if err != nil || d.Kind != "jellyfin" || !d.Enabled {
		return empty, errors.New("choose an enabled Jellyfin connection")
	}
	t, err := library.NewStore(s.DB).Title(ctx, title)
	if err != nil || t.Kind != metadata.Movie || string(t.Library) != d.Library {
		return empty, errors.New("choose a movie from this library")
	}
	if err := t.Live(); err != nil {
		return empty, err
	}
	folder, ok := d.mapped(t.Path)
	if !ok {
		return empty, errors.New("movie outside the mapped root")
	}
	p, err := metadata.NewStore(s.DB).Presentation(ctx, t.ItemID, t.Source(), t.EpisodeSource(), t.Ordering, t.Library)
	if err != nil {
		return empty, errors.New("cannot read movie metadata")
	}
	for _, src := range p.Sources {
		if src.Source == metadata.TMDB && src.Collection != nil {
			return d.membership(ctx, src.SourceID, src.Collection.ID, folder, approved)
		}
	}
	return empty, errors.New("check linked providers for a verified TMDB collection")
}

func (d Destination) jellyfin(ctx context.Context, method, route string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(d.URL, "/")+route, nil)
	if err != nil {
		return errors.New("check the Jellyfin URL")
	}
	req.Header.Set("X-Emby-Token", d.Credential)
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return errors.New("cannot reach Jellyfin")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return errors.New("collection request refused by Jellyfin. Check permissions")
	}
	if out != nil && json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return errors.New("unexpected Jellyfin reply")
	}
	return nil
}

func (d Destination) membership(ctx context.Context, movie, collection, folder string, approved *Membership) (Membership, error) {
	var result Membership
	for _, kind := range []string{"Movie", "BoxSet"} {
		id := movie
		if kind == "BoxSet" {
			id = collection
		}
		if n, e := strconv.ParseUint(id, 10, 32); e != nil || n == 0 {
			return Membership{}, errors.New("missing TMDB ID")
		}
		// Jellyfin 10.11 ignores AnyProviderIdEquals on /Items. Check the
		// actual provider fields across bounded pages, including later duplicates.
		q := url.Values{"Recursive": {"true"}, "IncludeItemTypes": {kind}, "Fields": {"Path,ProviderIds"}, "Limit": {"200"}, "EnableImages": {"false"}, "EnableUserData": {"false"}, "SortBy": {"SortName"}}
		type record struct {
			ID, Name, Path, Type string
			ProviderIDs          map[string]string
		}
		var item record
		total := -1
		for start := 0; ; {
			q.Set("StartIndex", strconv.Itoa(start))
			var reply struct {
				TotalRecordCount int
				Items            []record
			}
			if err := d.jellyfin(ctx, "GET", "/Items?"+q.Encode(), &reply); err != nil {
				return Membership{}, err
			}
			if total < 0 {
				total = reply.TotalRecordCount
			}
			if total != reply.TotalRecordCount || len(reply.Items) == 0 || len(reply.Items) > 200 || start+len(reply.Items) > total {
				return Membership{}, errors.New("incomplete or changed Jellyfin listing. Check library access and retry")
			}
			for _, r := range reply.Items {
				if r.ProviderIDs["Tmdb"] != id {
					continue
				}
				if item.ID != "" {
					return Membership{}, errors.New("multiple Jellyfin " + kind + " records have the same TMDB ID")
				}
				item = r
			}
			start += len(reply.Items)
			if start >= total {
				break
			}
		}
		if item.ID == "" {
			return Membership{}, errors.New("no matching Jellyfin " + kind + " by TMDB ID")
		}
		uid, err := uuid.Parse(item.ID)
		if err != nil || uid == uuid.Nil || item.Type != kind || item.ProviderIDs["Tmdb"] != id {
			return Membership{}, errors.New("unexpected Jellyfin identity")
		}
		if kind == "Movie" {
			if !path.IsAbs(item.Path) || strings.Contains(item.Path, "\\") {
				return Membership{}, errors.New("use a POSIX mount on Jellyfin for collection sync. Windows drive and UNC paths are unsupported")
			}
			directory, filename := path.Split(item.Path)
			if filename == "" || strings.TrimSuffix(directory, "/") != folder || path.Clean(item.Path) != item.Path {
				return Membership{}, errors.New("movie path in Jellyfin differs from the configured mapping")
			}
			result.Movie, result.MovieName = uid.String(), item.Name
		} else {
			result.Collection, result.CollectionName = uid.String(), item.Name
		}
	}
	if approved == nil {
		return result, nil
	}
	if *approved != result {
		return Membership{}, errors.New("collection or movie changed. Preview again")
	}
	return result, d.jellyfin(ctx, "POST", "/Collections/"+result.Collection+"/Items?ids="+result.Movie, nil)
}
