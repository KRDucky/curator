// Package nfo reads and writes the local metadata format used by Kodi and
// Jellyfin. It extracts evidence, not identities: the library domain must
// reconcile the IDs and numbering with its metadata store. No provider is
// contacted and the codec is independent of filesystem and database access.
package nfo

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Kind describes the document's scope. An IMDb URL alone, for example, does
// not establish whether the referenced title is a movie or a series.
type Kind string

const (
	Unknown Kind = ""
	Movie   Kind = "movie"
	Show    Kind = "tvshow"
	Season  Kind = "season"
	Episode Kind = "episodedetails"
)

// Limits apply to all input, including unknown XML fields.
const (
	MaxBytes   = 2 << 20
	MaxDepth   = 32
	MaxTokens  = 100000
	MaxRecords = 256
)

var (
	ErrNotMetadata = errors.New("not a recognised media metadata NFO")
	ErrInvalid     = errors.New("invalid NFO metadata")
	ErrTooLarge    = errors.New("NFO exceeds the metadata size or complexity limit")
	ErrConflict    = errors.New("NFO metadata conflicts with the requested update")
	ErrProtected   = errors.New("existing NFO is protected")
	ErrChanged     = errors.New("NFO changed since it was read")
)

// ProviderID includes where the candidate came from, so callers can explain
// a conflict. It does not prove that the provider holds this ID or that it
// belongs to the title. Scope is the containing Record's Kind and numbering.
type ProviderID struct {
	Provider string
	Value    string
	Default  bool
	Source   string // uniqueid, legacy tag, or url
}

// Rating is a Kodi named rating. A legacy plain <rating> is held separately.
type Rating struct {
	Name    string `xml:"name,attr,omitempty"`
	Max     string `xml:"max,attr,omitempty"`
	Default string `xml:"default,attr,omitempty"`
	Value   string `xml:"value"`
	Votes   string `xml:"votes,omitempty"`
}

// Record holds known metadata from a single movie, show, season or episode.
// Number pointers distinguish an absent number from season/episode zero.
// Notes explain invalid fields; all conflicting recognised IDs are returned.
type Record struct {
	Kind          Kind
	IDs           []ProviderID
	Title         string
	OriginalTitle string
	SortTitle     string
	ShowTitle     string
	Aliases       []string
	Plot          string
	Tagline       string
	Language      string
	Year          int
	Runtime       int
	Premiered     string
	Aired         string
	ReleaseDate   string
	EndDate       string
	Status        string
	MPAA          string
	Genres        []string
	Tags          []string
	Studios       []string
	Countries     []string
	Season        *int
	Episode       *int
	// EpisodeEnd is the last episode of a file holding several, when one
	// record covers them all (Jellyfin's episodenumberend). It is only set
	// when it is after Episode.
	EpisodeEnd   *int
	Absolute     *int
	LegacyRating string
	Ratings      []Rating
	Locked       bool // lockdata or lockedfields; never automatically modify
	Notes        []string
}

// Document can contain several consecutive episode records. URLOnly is
// true for a recognised standalone provider URL, not XML. A URL is evidence
// only: never make an HTTP request based on this field.
type Document struct {
	Records []Record
	URLOnly bool
	// Reader is the ReaderVersion that read the document, so one stored by
	// an older reader is read again rather than trusted.
	Reader int
}

// ReaderVersion goes up whenever the same file would be read differently.
const ReaderVersion = 2

// Detail controls the amount of metadata in an export.
type Detail int

const (
	Full Detail = iota
	IdentificationOnly
)

// Names returns the possible sidecar names in precedence order for a media
// basename. Callers should check all existing candidates for conflicts;
// do not generate movie.nfo in addition to an existing movie-basename NFO.
func Names(kind Kind, basename string) ([]string, error) {
	switch kind {
	case Show:
		return []string{"tvshow.nfo"}, nil
	case Season:
		return []string{"season.nfo"}, nil
	case Movie, Episode:
		if basename == "" || basename == "." || basename == ".." ||
			strings.ContainsAny(basename, "/\\\x00") {
			return nil, fmt.Errorf("%w: expected a media basename", ErrInvalid)
		}
		stem := strings.TrimSuffix(basename, filepath.Ext(basename))
		if stem == "" || stem == "." || stem == ".." {
			return nil, fmt.Errorf("%w: expected a media basename", ErrInvalid)
		}
		name := stem + ".nfo"
		if kind == Movie && name != "movie.nfo" {
			return []string{name, "movie.nfo"}, nil
		}
		return []string{name}, nil
	default:
		return nil, fmt.Errorf("%w: unknown NFO kind %q", ErrInvalid, kind)
	}
}
