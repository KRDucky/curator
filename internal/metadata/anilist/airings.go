package anilist

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ScheduleBatch bounds both the GraphQL cost and the work done by one job.
const ScheduleBatch = 25

// Airing is a broadcast notice, not a library episode or a season mapping.
type Airing struct {
	MediaID int   `json:"mediaId"`
	Episode int   `json:"episode"`
	At      int64 `json:"airingAt"`
}

// Use a fixed lower bound across pages. A moving notYetAired filter can
// drop a row from the next page as the first broadcast starts. Only validated
// numeric IDs enter the aliases. All titles on a page share one HTTP call.
func (c *Client) Airings(ctx context.Context, ids []string) (map[string][]Airing, error) {
	if len(ids) > ScheduleBatch {
		return nil, fmt.Errorf("AniList: at most %d schedules per request", ScheduleBatch)
	}
	pending := make(map[string]int)
	for _, id := range ids {
		n, err := parseID(id)
		if err != nil || n > 2147483647 || strconv.Itoa(n) != id {
			return nil, fmt.Errorf("invalid AniList schedule ID %q", id)
		}
		pending["m"+id] = n
	}
	out := make(map[string][]Airing)
	from := time.Now().Unix() - 1
	// AniList permits a maximum depth of 5,000 entries. Incomplete
	// schedules keep their previous cache without blocking the other titles.
	for page := 1; len(pending) > 0 && page <= 100; page++ {
		var query strings.Builder
		query.WriteString("query($from:Int,$page:Int){")
		for alias, n := range pending {
			fmt.Fprintf(&query, "%s:Page(page:$page,perPage:50){pageInfo{hasNextPage} airingSchedules(mediaId:%d,airingAt_greater:$from,sort:TIME){mediaId episode airingAt}}\n", alias, n)
		}
		query.WriteString("}")
		var data map[string]struct {
			PageInfo        *struct{ HasNextPage bool }
			AiringSchedules []Airing
		}
		if err := c.query(ctx, query.String(), map[string]any{"from": from, "page": page}, &data); err != nil {
			return nil, err
		}
		for alias, id := range pending {
			m := data[alias]
			if m.PageInfo == nil || m.AiringSchedules == nil {
				return nil, c.badResponse("missing schedule page")
			}
			key := strconv.Itoa(id)
			if page == 1 {
				out[key] = []Airing{}
			}
			for _, a := range m.AiringSchedules {
				if a.MediaID != id || a.Episode <= 0 || a.At <= 0 || a.At > 2147483647 {
					return nil, c.badResponse("invalid airing")
				}
				out[key] = append(out[key], a)
			}
			if !m.PageInfo.HasNextPage {
				delete(pending, alias)
			}
		}
	}
	for _, id := range pending {
		delete(out, strconv.Itoa(id))
	}
	return out, nil
}
