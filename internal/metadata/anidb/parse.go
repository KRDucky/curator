package anidb

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

const imageURL = "https://cdn.anidb.net/images/main/"

type xmlName struct {
	Lang string `xml:"lang,attr"`
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

type xmlAnime struct {
	XMLName    xml.Name  `xml:"anime"`
	ID         int       `xml:"id,attr"`
	Restricted bool      `xml:"restricted,attr"`
	Type       string    `xml:"type"`
	Count      int       `xml:"episodecount"`
	Start      string    `xml:"startdate"`
	End        string    `xml:"enddate"`
	Titles     []xmlName `xml:"titles>title"`
	Text       string    `xml:"description"`
	Picture    string    `xml:"picture"`
	Episodes   []struct {
		ID   string `xml:"id,attr"`
		Epno struct {
			Type string `xml:"type,attr"`
			Text string `xml:",chardata"`
		} `xml:"epno"`
		Length  int       `xml:"length"`
		Aired   string    `xml:"airdate"`
		Titles  []xmlName `xml:"title"`
		Summary string    `xml:"summary"`
	} `xml:"episodes>episode"`
}

var formats = map[string]metadata.Format{
	"tv series": metadata.FormatTV, "movie": metadata.FormatMovie, "ova": metadata.FormatOVA,
	"web": metadata.FormatONA, "tv special": metadata.FormatSpecial, "music video": metadata.FormatMusic,
}

var (
	pictureRe = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}\.(?:jpe?g|png|webp)$`)
	// AniDB's text links names as `http://anidb.net/ch123 [Name]`.
	linkRe = regexp.MustCompile(`https?://anidb\.net/\S+ \[([^\]]*)\]`)
)

// parseAnime reads an answer. Regular episodes are season 1 and specials
// season 0, as AniDB numbers them; credits, trailers and parodies are left
// out.
func parseAnime(body []byte, aid int, now time.Time) (metadata.Title, error) {
	var a xmlAnime
	if err := xml.NewDecoder(bytes.NewReader(body)).Decode(&a); err != nil {
		return metadata.Title{}, fmt.Errorf("AniDB's answer can't be read: %w", err)
	}
	if a.ID != aid {
		return metadata.Title{}, fmt.Errorf("AniDB answered for anime %d instead of %d", a.ID, aid)
	}
	id := anidbID(aid)
	t := metadata.Title{
		Kind: metadata.Series, Source: metadata.AniDB, SourceID: id.Value, IDs: []metadata.ID{id},
		Format: formats[strings.ToLower(strings.TrimSpace(a.Type))], EpisodeCount: max(a.Count, 0), Adult: a.Restricted,
		Overview: cut(strings.TrimSpace(linkRe.ReplaceAllString(a.Text, "$1")), 8000),
	}
	if t.Format == metadata.FormatMovie {
		t.Kind = metadata.Movie
	}
	for _, n := range a.Titles {
		name := cut(strings.TrimSpace(n.Text), 500)
		if name == "" {
			continue
		}
		if n.Type == "main" && t.Name == "" {
			t.Name = name
			continue
		}
		if len(t.Aliases) < 200 {
			t.Aliases = append(t.Aliases, metadata.AltTitle{Name: name, Language: language(n.Lang), Type: metadata.AltSynonym})
		}
	}
	if t.Name == "" {
		return metadata.Title{}, errors.New("AniDB's answer has no title")
	}
	start, whole := date(a.Start)
	t.Year = 0
	if !start.IsZero() {
		t.Year = start.Year()
	}
	if whole {
		t.FirstAired = start
	}
	end, endWhole := date(a.End)
	switch {
	case start.IsZero() || start.After(now):
		t.Status = metadata.StatusUpcoming
	case endWhole && end.Before(now):
		t.Status = metadata.StatusEnded
	default:
		t.Status = metadata.StatusAiring
	}
	if pictureRe.MatchString(a.Picture) {
		t.Artwork = []metadata.Artwork{{Type: metadata.ArtPoster, URL: imageURL + a.Picture}}
	}

	seasons := map[int]*metadata.Season{}
	seen := map[[2]int]bool{}
	for _, e := range a.Episodes {
		season, num := 1, strings.TrimSpace(e.Epno.Text)
		switch e.Epno.Type {
		case "1":
		case "2":
			season, num = 0, strings.TrimPrefix(strings.ToUpper(num), "S")
		default:
			continue
		}
		n, err := strconv.Atoi(num)
		if err != nil || n < 1 || n > 100000 || seen[[2]int{season, n}] {
			continue
		}
		seen[[2]int{season, n}] = true
		ep := metadata.Episode{SourceID: e.ID, Season: season, Number: n, Name: episodeName(e.Titles), Runtime: max(e.Length, 0),
			Overview: cut(strings.TrimSpace(linkRe.ReplaceAllString(e.Summary, "$1")), 8000)}
		if season == 1 {
			ep.Absolute = n
		}
		if at, whole := date(e.Aired); whole {
			ep.Aired = at
		}
		if seasons[season] == nil {
			seasons[season] = &metadata.Season{Number: season}
		}
		seasons[season].Episodes = append(seasons[season].Episodes, ep)
	}
	for _, n := range []int{0, 1} {
		if s := seasons[n]; s != nil {
			slices.SortFunc(s.Episodes, func(a, b metadata.Episode) int { return a.Number - b.Number })
			t.Seasons = append(t.Seasons, *s)
		}
	}
	return t, nil
}

// language turns AniDB's codes into ISO 639-1: x-jat is romanised Japanese.
func language(l string) string {
	l = strings.ToLower(l)
	if strings.HasPrefix(l, "x-") {
		return ""
	}
	l, _, _ = strings.Cut(l, "-")
	if len(l) != 2 {
		return ""
	}
	return l
}

// episodeName picks English, then romanised, then any title.
func episodeName(names []xmlName) string {
	for _, want := range []string{"en", "x-jat", ""} {
		for _, n := range names {
			if name := strings.TrimSpace(n.Text); name != "" && (want == "" || strings.EqualFold(n.Lang, want)) {
				return cut(name, 500)
			}
		}
	}
	return ""
}
