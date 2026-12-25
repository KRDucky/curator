// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Parser/Model/ParsedMovieInfo.cs.
// Copyright the Radarr contributors. GPL-3.0.
// Curator changes: "" instead of null for a missing release group,
// hardcoded-subs tag and IMDb ID; MovieTitle is not duplicated (use
// PrimaryMovieTitle); LatinMovieTitle is a Curator addition.

package parser

import (
	"strconv"

	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
)

// MovieInfo is what a movie release name says about itself (Radarr's
// ParsedMovieInfo).
type MovieInfo struct {
	// MovieTitles holds the title as parsed first, then each alternative
	// title when the name carries several ("Title AKA Other", "Title / Other",
	// "Title (aka Other)"). Never empty for a successful parse.
	MovieTitles []string
	// OriginalTitle is the input exactly as given.
	OriginalTitle string
	// ReleaseTitle is the input without a media file extension, trailing
	// "-"/"_" trimmed and 【】 turned into []. It keeps provider ID tags.
	ReleaseTitle string
	// SimpleReleaseTitle is ReleaseTitle with the movie title replaced by
	// "A Movie" (or "A.Movie") and "<>?*|" and provider ID tags removed. Radarr runs release-title
	// custom formats against it, so words in the movie title don't match.
	SimpleReleaseTitle string

	Quality quality.Model
	// Languages is never empty: language.Unknown when none was recognised.
	Languages []language.Language

	// ReleaseGroup is "" when there is none.
	ReleaseGroup string
	// ReleaseHash is the CRC32 of a fansub release ("97681524"), or "".
	ReleaseHash string
	// Edition is the edition text as written, dots turned into spaces
	// ("Directors Cut", "Extended Theatrical Version IMAX"), or "".
	Edition string
	// Year is 0 when the name has none.
	Year int
	// ImdbID is "tt" plus at least 7 digits, or "": the first in this name.
	// ExtractPathIDs returns every provider's IDs, the folders' included.
	ImdbID string
	// TmdbID is 0 when the name has none.
	TmdbID int
	// HardcodedSubs is the hardcoded-subtitles tag ("KORSUB"),
	// "Generic Hardcoded Subs" for a bare HC/SUBBED tag, or "".
	HardcodedSubs string
}

// PrimaryMovieTitle is the first title, or "" when there is none.
func (m *MovieInfo) PrimaryMovieTitle() string {
	if len(m.MovieTitles) > 0 {
		return m.MovieTitles[0]
	}
	return ""
}

// LatinMovieTitle returns the first title written only in Latin letters
// ("Your Name" for "君の名は。 Your Name"), or "" when every title uses another
// script. Curator addition: title lookups against TMDb English or romaji
// titles can start from it.
func (m *MovieInfo) LatinMovieTitle() string {
	for _, t := range m.MovieTitles {
		if scriptClass(t) == 1 {
			return t
		}
	}
	return ""
}

// String describes the parse for logs and the release tester, like Radarr's
// ToString ("Movie Title - 2017 Bluray-1080p v1").
func (m *MovieInfo) String() string {
	return m.PrimaryMovieTitle() + " - " + strconv.Itoa(m.Year) + " " + m.Quality.String()
}
