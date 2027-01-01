package anilist

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

// maxEpisodes is far above the longest anime there is.
const maxEpisodes = 5000

// EpisodeID is the ID Curator gives an episode AniList counts. AniList has
// none of its own.
func EpisodeID(media string, number int) string {
	return fmt.Sprintf("anilist-%s-%d", media, number)
}

// Episodes numbers n episodes of an anime, as one season.
func Episodes(media string, n, runtime int) []metadata.Season {
	if n < 1 || n > maxEpisodes {
		return nil
	}
	s := metadata.Season{Number: 1}
	for i := 1; i <= n; i++ {
		s.Episodes = append(s.Episodes, metadata.Episode{SourceID: EpisodeID(media, i), Season: 1, Number: i, Absolute: i, Runtime: runtime})
	}
	return []metadata.Season{s}
}

// episodes is what AniList tells about a series' episodes: how many, when
// those on its schedule air, and names from the streaming sites it links to.
func (m media) episodes(runtime int) []metadata.Season {
	airings := m.Schedule.Nodes
	if m.NextAiring != nil {
		airings = append(airings[:len(airings):len(airings)], *m.NextAiring)
	}
	n := m.Episodes
	if n <= 0 { // still running: as many as are announced
		for _, a := range airings {
			n = max(n, a.Episode)
		}
	}
	out := Episodes(strconv.Itoa(m.ID), n, runtime)
	if out == nil {
		return nil
	}
	eps := out[0].Episodes
	for _, a := range airings {
		if a.Episode >= 1 && a.Episode <= n && a.At > 0 && a.At < 1<<32 {
			eps[a.Episode-1].Aired = time.Unix(a.At, 0).UTC()
		}
	}
	for i, name := range m.names(n) {
		eps[i-1].Name = name
	}
	return out
}

var streamingRe = regexp.MustCompile(`^Episode (\d{1,4}) - (.+)$`)

// names reads "Episode 3 - The Name". Some sites count on from the season
// before, so the names only count if they start at 1 and none is beyond the
// last episode.
func (m media) names(n int) map[int]string {
	out := map[int]string{}
	for _, e := range m.Streaming {
		g := streamingRe.FindStringSubmatch(strings.TrimSpace(e.Title))
		if g == nil {
			continue
		}
		i, _ := strconv.Atoi(g[1])
		name := clip(strings.TrimSpace(g[2]), maxText)
		if was, ok := out[i]; i < 1 || i > n || ok && was != name {
			return nil
		}
		out[i] = name
	}
	if out[1] == "" {
		return nil
	}
	return out
}
