package anilist

import (
	"context"
	"fmt"
	"strconv"
)

// ScheduleBatch bounds both the GraphQL cost and the work done by one job.
const ScheduleBatch = 25

// Airing is a broadcast notice, not a library episode or a season mapping.
type Airing struct {
	MediaID int   `json:"mediaId"`
	Episode int   `json:"episode"`
	At      int64 `json:"airingAt"`
}

const scheduleQuery = `query ($ids: [Int], $page: Int) {
 Page(page: 1, perPage: 25) {
  media(id_in: $ids, type: ANIME) {
   id
   airingSchedule(notYetAired: true, page: $page, perPage: 50) {
    pageInfo { hasNextPage }
    nodes { mediaId episode airingAt }
   }
  }
 }
}`

// Airings uses the same limiter, quota headers and retry policy as title lookups.
// An absent ID differs from a title with a confirmed empty schedule.
func (c *Client) Airings(ctx context.Context, ids []string) (map[string][]Airing, error) {
	if len(ids) > ScheduleBatch {
		return nil, fmt.Errorf("AniList: at most %d schedules per request", ScheduleBatch)
	}
	out := make(map[string][]Airing)
	pending := make([]int, 0, len(ids))
	for _, id := range ids {
		n, err := parseID(id)
		if err != nil || n > 2147483647 || strconv.Itoa(n) != id {
			return nil, fmt.Errorf("invalid AniList schedule ID %q", id)
		}
		pending = append(pending, n)
	}
	for page := 1; len(pending) > 0; page++ {
		if page > 4 {
			return nil, c.badResponse("too many schedule pages")
		}
		var data struct {
			Page *struct {
				Media []struct {
					ID             int
					AiringSchedule *struct {
						PageInfo *struct{ HasNextPage bool }
						Nodes    []Airing
					}
				}
			}
		}
		if err := c.query(ctx, scheduleQuery, map[string]any{"ids": pending, "page": page}, &data); err != nil {
			return nil, err
		}
		if data.Page == nil || data.Page.Media == nil {
			return nil, c.badResponse("missing schedule page")
		}
		requested := make(map[int]bool)
		for _, n := range pending {
			requested[n] = true
		}
		pending = nil
		for _, m := range data.Page.Media {
			s := m.AiringSchedule
			if !requested[m.ID] || s == nil || s.PageInfo == nil || s.Nodes == nil {
				return nil, c.badResponse("invalid media schedule")
			}
			delete(requested, m.ID)
			key := strconv.Itoa(m.ID)
			if page == 1 {
				out[key] = []Airing{}
			}
			for _, a := range s.Nodes {
				if a.MediaID != m.ID || a.Episode <= 0 || a.At <= 0 || a.At > 2147483647 {
					return nil, c.badResponse("invalid airing")
				}
				out[key] = append(out[key], a)
			}
			if s.PageInfo.HasNextPage {
				pending = append(pending, m.ID)
			}
		}
		if page > 1 && len(requested) > 0 {
			return nil, c.badResponse("incomplete schedule")
		}
	}
	return out, nil
}
