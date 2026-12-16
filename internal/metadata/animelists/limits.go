package animelists

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Caps on what a list may hold. The real files (December 2026) are 3.5 MB
// with 17k entries (Anime-Lists) and 7.6 MB with 40k entries (Fribb), so
// each cap leaves generous room while stopping a hostile or broken file
// from using unbounded memory.
const (
	MaxInput      = 64 << 20 // bytes read from one list
	MaxEntries    = 100_000  // entries in one list
	maxName       = 512      // bytes in a title
	maxListIDs    = 32       // IMDb or TMDB IDs on one entry
	maxMappings   = 256      // mapping rows on one entry
	maxEpisodeMap = 1024     // ";a-b;" pairs in one mapping row
	maxTargets    = 16       // "+" targets in one pair
	maxEpisode    = 100_000  // episode numbers (AniDB "other" episodes start at 401)
	maxOffset     = 100_000  // absolute value of an offset
	maxSeason     = 1000     // TVDB/TMDB season numbers
	maxID         = 1 << 31  // numeric provider IDs
	maxNotes      = 8        // notes kept on one entry
	maxSupplement = 32       // values per supplemental-info field
)

var (
	// ErrTooLarge means the list is bigger than MaxInput.
	ErrTooLarge = fmt.Errorf("the list is larger than %d MiB", MaxInput>>20)
	// ErrTooManyEntries means the list has more than MaxEntries entries.
	ErrTooManyEntries = fmt.Errorf("the list has more than %d entries", MaxEntries)
	// ErrEmpty means the list parsed but held no usable entry; a list
	// that suddenly empties is broken, and the previous copy should stay.
	ErrEmpty = errors.New("the list has no entries")
)

// capped reads at most n bytes and fails with ErrTooLarge past that.
type capped struct {
	r io.Reader
	n int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.n < 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > c.n+1 {
		p = p[:c.n+1]
	}
	k, err := c.r.Read(p)
	c.n -= int64(k)
	if c.n < 0 {
		return k, ErrTooLarge
	}
	return k, err
}

// notes collects why values were dropped from one entry.
type notes []string

func (n *notes) add(format string, args ...any) {
	if len(*n) < maxNotes {
		*n = append(*n, fmt.Sprintf(format, args...))
	}
}

// positiveID parses a numeric provider ID: digits only, 1 to maxID-1.
func positiveID(s string) (int, bool) {
	if s == "" || len(s) > 10 || strings.TrimLeft(s, "0123456789") != "" {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 || v >= maxID {
		return 0, false
	}
	return v, true
}

// smallInt parses an episode number or offset within ±limit.
func smallInt(s string, limit int) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 8 {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < -limit || v > limit {
		return 0, false
	}
	return v, true
}

// imdbID reports whether s looks like an IMDb title ID.
func imdbID(s string) bool {
	if len(s) < 3 || len(s) > 12 || !strings.HasPrefix(s, "tt") {
		return false
	}
	return strings.TrimLeft(s[2:], "0123456789") == ""
}

// cleanText trims s, drops control characters and cuts it to max bytes on a
// rune boundary.
func cleanText(s string, max int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s))
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

// cleanID accepts a short printable ID string (Fribb's anime-planet slug).
func cleanID(s string) (string, bool) {
	if s == "" || len(s) > 256 || strings.ContainsFunc(s, func(r rune) bool { return r < 0x21 || r == 0x7f }) {
		return "", false
	}
	return s, true
}
