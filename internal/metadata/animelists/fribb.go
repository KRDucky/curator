package animelists

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// FribbEntry is one object of Fribb's anime-list-full.json. Numeric IDs
// are 0 when absent.
type FribbEntry struct {
	Type       string // TV, MOVIE, OVA, ONA, SPECIAL, UNKNOWN or "" (absent)
	AniDBID    int
	AniListID  int
	MALID      int
	KitsuID    int
	TVDBID     int
	TMDBTV     int
	TMDBMovies []int
	IMDbIDs    []string
	TVDBSeason Season
	TMDBSeason Season
	TVDBOffset int
	TMDBOffset int
	// IDs at sites Curator has no provider for, kept as given.
	AniSearchID      string
	AnimePlanetID    string
	LiveChartID      string
	AnimeNewsNetwork string
	SimklID          string
	AnimeCountdownID string
	// Notes say which values were dropped as malformed.
	Notes []string
}

// fribbRaw keeps every field raw so one odd value costs that value, not
// the whole file.
type fribbRaw struct {
	Type           json.RawMessage `json:"type"`
	AniDB          json.RawMessage `json:"anidb_id"`
	AniList        json.RawMessage `json:"anilist_id"`
	MAL            json.RawMessage `json:"mal_id"`
	Kitsu          json.RawMessage `json:"kitsu_id"`
	TVDB           json.RawMessage `json:"tvdb_id"`
	TMDB           json.RawMessage `json:"themoviedb_id"`
	IMDb           json.RawMessage `json:"imdb_id"`
	Season         json.RawMessage `json:"season"`
	EpisodeOffset  json.RawMessage `json:"episode_offset"`
	AniSearch      json.RawMessage `json:"anisearch_id"`
	AnimePlanet    json.RawMessage `json:"anime-planet_id"`
	LiveChart      json.RawMessage `json:"livechart_id"`
	ANN            json.RawMessage `json:"animenewsnetwork_id"`
	Simkl          json.RawMessage `json:"simkl_id"`
	AnimeCountdown json.RawMessage `json:"animecountdown_id"`
}

// ParseFribb reads anime-list-full.json, a JSON array of objects, with a
// streaming decoder. A file over MaxInput, with more than MaxEntries
// entries, that isn't an array of objects, or that has no entries is
// refused. Unknown fields are ignored; malformed values are dropped with a
// note on the entry, and entries with no usable AniDB, AniList, MAL or
// Kitsu ID are dropped.
func ParseFribb(r io.Reader) ([]FribbEntry, error) {
	return parseFribb(r, MaxInput, MaxEntries)
}

func parseFribb(r io.Reader, maxInput int64, maxEntries int) ([]FribbEntry, error) {
	d := json.NewDecoder(&capped{r: r, n: maxInput})
	tok, err := d.Token()
	if err != nil {
		return nil, jsonErr(err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '[' {
		return nil, errors.New("fribb: malformed JSON: the list isn't an array")
	}
	var out []FribbEntry
	for d.More() {
		if len(out) >= maxEntries {
			return nil, fmt.Errorf("fribb: %w", ErrTooManyEntries)
		}
		var raw fribbRaw
		if err := d.Decode(&raw); err != nil {
			return nil, jsonErr(err)
		}
		if e, ok := raw.entry(); ok {
			out = append(out, e)
		}
	}
	if _, err := d.Token(); err != nil {
		return nil, jsonErr(err)
	}
	if _, err := d.Token(); err != io.EOF {
		if err == nil || !errors.Is(err, ErrTooLarge) {
			return nil, errors.New("fribb: malformed JSON: data after the list")
		}
		return nil, jsonErr(err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("fribb: %w", ErrEmpty)
	}
	return out, nil
}

func jsonErr(err error) error {
	if errors.Is(err, ErrTooLarge) {
		return fmt.Errorf("fribb: %w", ErrTooLarge)
	}
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		return fmt.Errorf("fribb: malformed JSON: an entry is a %s, not an object", te.Value)
	}
	return fmt.Errorf("fribb: malformed JSON: %w", err)
}

func isNull(b json.RawMessage) bool {
	b = bytes.TrimSpace(b)
	return len(b) == 0 || string(b) == "null"
}

// rawInt reads a JSON number, or a string of digits, as a positive ID.
func rawInt(b json.RawMessage) (int, bool) {
	var s string
	if json.Unmarshal(b, &s) != nil {
		s = string(bytes.TrimSpace(b))
	}
	return positiveID(s)
}

// rawSmall reads a JSON number within ±limit (seasons, offsets).
func rawSmall(b json.RawMessage, limit int) (int, bool) {
	var v json.Number
	if json.Unmarshal(b, &v) != nil {
		return 0, false
	}
	i, err := strconv.Atoi(v.String())
	if err != nil || i < -limit || i > limit {
		return 0, false
	}
	return i, true
}

// rawString reads a JSON string, or a number as its text.
func rawString(b json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(b, &s) == nil {
		return cleanID(s)
	}
	var v json.Number
	if json.Unmarshal(b, &v) == nil {
		return cleanID(v.String())
	}
	return "", false
}

func (r *fribbRaw) entry() (FribbEntry, bool) {
	var e FribbEntry
	var n notes
	id := func(b json.RawMessage, field string) int {
		if isNull(b) {
			return 0
		}
		v, ok := rawInt(b)
		if !ok {
			n.add("%s %s isn't an ID", field, cleanText(string(b), 32))
		}
		return v
	}
	str := func(b json.RawMessage, field string) string {
		if isNull(b) {
			return ""
		}
		v, ok := rawString(b)
		if !ok {
			n.add("%s %s isn't an ID", field, cleanText(string(b), 32))
		}
		return v
	}
	if !isNull(r.Type) {
		var t string
		if json.Unmarshal(r.Type, &t) == nil && len(t) <= 32 {
			e.Type = cleanText(t, 32)
		} else {
			n.add("type %s isn't a word", cleanText(string(r.Type), 32))
		}
	}
	e.AniDBID = id(r.AniDB, "anidb_id")
	e.AniListID = id(r.AniList, "anilist_id")
	e.MALID = id(r.MAL, "mal_id")
	e.KitsuID = id(r.Kitsu, "kitsu_id")
	e.TVDBID = id(r.TVDB, "tvdb_id")
	e.AniSearchID = str(r.AniSearch, "anisearch_id")
	e.AnimePlanetID = str(r.AnimePlanet, "anime-planet_id")
	e.LiveChartID = str(r.LiveChart, "livechart_id")
	e.AnimeNewsNetwork = str(r.ANN, "animenewsnetwork_id")
	e.SimklID = str(r.Simkl, "simkl_id")
	e.AnimeCountdownID = str(r.AnimeCountdown, "animecountdown_id")

	if !isNull(r.TMDB) {
		var t struct {
			TV    json.RawMessage `json:"tv"`
			Movie json.RawMessage `json:"movie"`
		}
		if json.Unmarshal(r.TMDB, &t) != nil {
			n.add("themoviedb_id isn't an object")
		} else {
			e.TMDBTV = id(t.TV, "themoviedb_id.tv")
			e.TMDBMovies = idList(t.Movie, &n)
		}
	}
	if !isNull(r.IMDb) {
		var list []json.RawMessage
		if json.Unmarshal(r.IMDb, &list) != nil {
			list = []json.RawMessage{r.IMDb} // a bare string
		}
		for _, b := range list {
			var s string
			if json.Unmarshal(b, &s) == nil && s == "" {
				continue // [""] is Fribb's way of saying none
			}
			if !imdbID(s) {
				n.add("imdb_id %s isn't an IMDb ID", cleanText(string(b), 32))
				continue
			}
			if len(e.IMDbIDs) < maxListIDs {
				e.IMDbIDs = appendUnique(e.IMDbIDs, s)
			}
		}
	}
	e.TVDBSeason, e.TMDBSeason = seasonPair(r.Season, &n)
	e.TVDBOffset, e.TMDBOffset = offsetPair(r.EpisodeOffset, &n)
	e.Notes = n
	return e, e.AniDBID != 0 || e.AniListID != 0 || e.MALID != 0 || e.KitsuID != 0
}

// idList reads [1, 2] (or a single number) as positive IDs.
func idList(b json.RawMessage, n *notes) []int {
	if isNull(b) {
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(b, &list) != nil {
		list = []json.RawMessage{b}
	}
	var out []int
	for _, x := range list {
		v, ok := rawInt(x)
		if !ok {
			n.add("themoviedb_id.movie %s isn't an ID", cleanText(string(x), 32))
			continue
		}
		if len(out) < maxListIDs {
			out = appendUnique(out, v)
		}
	}
	return out
}

type tvdbTMDB struct {
	TVDB json.RawMessage `json:"tvdb"`
	TMDB json.RawMessage `json:"tmdb"`
}

func seasonPair(b json.RawMessage, n *notes) (tvdb, tmdb Season) {
	if isNull(b) {
		return
	}
	var p tvdbTMDB
	if json.Unmarshal(b, &p) != nil {
		n.add("season isn't an object")
		return
	}
	one := func(b json.RawMessage, field string) Season {
		if isNull(b) {
			return Season{}
		}
		if v, ok := rawSmall(b, maxSeason); ok && v >= 0 {
			return Season{Number: v, Set: true}
		}
		var s string
		if json.Unmarshal(b, &s) == nil {
			if v, ok := parseSeason(s); ok {
				return v
			}
		}
		n.add("%s %s isn't a season", field, cleanText(string(b), 32))
		return Season{}
	}
	return one(p.TVDB, "season.tvdb"), one(p.TMDB, "season.tmdb")
}

func offsetPair(b json.RawMessage, n *notes) (tvdb, tmdb int) {
	if isNull(b) {
		return
	}
	var p tvdbTMDB
	if json.Unmarshal(b, &p) != nil {
		n.add("episode_offset isn't an object")
		return
	}
	one := func(b json.RawMessage, field string) int {
		if isNull(b) {
			return 0
		}
		v, ok := rawSmall(b, maxOffset)
		if !ok {
			n.add("%s %s isn't an offset", field, cleanText(string(b), 32))
		}
		return v
	}
	return one(p.TVDB, "episode_offset.tvdb"), one(p.TMDB, "episode_offset.tmdb")
}
