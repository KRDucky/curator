// Package parser reads release names and file paths: series titles, season
// and episode numbers (TV and Anime), movie titles, years and editions
// (Movies and Anime Movies), release groups, hashes, quality and languages.
//
// The rules are ported from Sonarr (episodes) and Radarr (movies), then
// improved where they misparse; see NOTICE and testdata/parser/README.md.
// Parse and ParsePath are the entry points for the rest of Curator. They pick
// the right parser for a library kind and refuse over-long input, because
// names come from indexers and download clients and are untrusted.
package parser

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/parser/rx"
)

// Kind is the kind of library a name is parsed for.
type Kind int

const (
	TV Kind = iota
	Anime
	Movies
	AnimeMovies
)

// String is the library name as the UI shows it.
func (k Kind) String() string {
	switch k {
	case TV:
		return "TV"
	case Anime:
		return "Anime"
	case Movies:
		return "Movies"
	case AnimeMovies:
		return "Anime Movies"
	}
	return "unknown"
}

// IsMovie reports whether the kind holds movies rather than series.
func (k Kind) IsMovie() bool { return k == Movies || k == AnimeMovies }

// MaxNameLength is the longest release, file or folder name the parsers
// accept, in characters. Real names stay well under it; a few upstream
// patterns slow down sharply on long crafted input, so every full parse
// (Parse, ParsePath, ParseEpisode*, ParseMovie*, ParseSeasonTitle,
// ParseSeriesName, ParseSeasonFolder, the scene checks) refuses longer names
// as not recognised. The lighter helpers (quality, language, release group,
// Clean*/Normalize*) don't check it: callers must cap their input.
const MaxNameLength = rx.MaxNameLength

// MaxPathLength is the longest path ParsePath accepts, in bytes (PATH_MAX).
// Its file and folder names are each held to MaxNameLength as well.
const MaxPathLength = 4096

var (
	// ErrTooLong means the name or path is over the length limit.
	ErrTooLong = errors.New("name is too long to be a release name")
	// ErrNotRecognised means no rule understood the name, or the name
	// can't be a release name (it contains a NUL character).
	ErrNotRecognised = errors.New("name not recognised as a release")
	// ErrUnknownKind means the Kind isn't one of the four libraries.
	ErrUnknownKind = errors.New("unknown library kind")
)

// Release is a parsed name. Exactly one of Episode and Movie is set:
// Episode for TV and Anime, Movie for Movies and Anime Movies.
type Release struct {
	Name    string
	Kind    Kind
	Episode *EpisodeInfo
	Movie   *MovieInfo
}

// Parse parses a release name for a library kind. TV and Anime use the
// same episode rules (as Sonarr does); whether a numbering style fits the
// series is decided when the release is matched to a title. The error says
// why a name was refused, for the decision trace.
func Parse(name string, kind Kind) (Release, error) { return ParseAt(name, kind, time.Time{}) }

// ParseAt is Parse as of a given time, which decides whether an air date in
// the name is too far ahead to be one. Zero is the current time.
func ParseAt(name string, kind Kind, now time.Time) (Release, error) {
	r := Release{Name: name, Kind: kind}
	if utf8.RuneCountInString(name) > MaxNameLength {
		return r, ErrTooLong
	}
	if strings.ContainsRune(name, 0) {
		return r, ErrNotRecognised
	}
	var ok bool
	switch kind {
	case TV, Anime:
		opts := defaultOptions
		opts.Now = now
		r.Episode, ok = ParseEpisodeWith(name, opts)
	case Movies, AnimeMovies:
		r.Movie, ok = ParseMovie(name)
	default:
		return r, ErrUnknownKind
	}
	if !ok {
		return r, ErrNotRecognised
	}
	return r, nil
}

// ParsePath parses a file path ("/data/tv/Show/Season 1/file.mkv") for a
// library kind, using folder names when the file name alone isn't enough.
// Paths use "/".
func ParsePath(path string, kind Kind) (Release, error) {
	r := Release{Name: path, Kind: kind}
	if len(path) > MaxPathLength {
		return r, ErrTooLong
	}
	for _, part := range strings.Split(path, "/") {
		if utf8.RuneCountInString(part) > MaxNameLength {
			return r, ErrTooLong
		}
	}
	if strings.ContainsRune(path, 0) {
		return r, ErrNotRecognised
	}
	var ok bool
	switch kind {
	case TV, Anime:
		r.Episode, ok = ParseEpisodePath(path)
	case Movies, AnimeMovies:
		r.Movie, ok = ParseMoviePath(path)
	default:
		return r, ErrUnknownKind
	}
	if !ok {
		return r, ErrNotRecognised
	}
	return r, nil
}
