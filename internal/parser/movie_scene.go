// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Parser/SceneChecker.cs. Copyright the Radarr contributors. GPL-3.0.
// Curator changes: GetSceneTitle returns ("", false) instead of null.

package parser

import (
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/parser/quality"
)

// MovieSceneTitle returns the release title of a name that looks like a
// scene movie release ("Movie.Title.2013.720p.BluRay.x264-GROUP"): dotted,
// no spaces, and it parses with a title, a release group and a known
// quality. The release title drops a media file extension and a trailing
// "_" and turns 【】 into []. It prefers false negatives: a name that might
// not be scene is reported as not scene.
func MovieSceneTitle(title string) (string, bool) {
	if !strings.Contains(title, ".") || strings.Contains(title, " ") {
		return "", false
	}

	info := parseMovieTitle(title, false, time.Time{})
	if info == nil ||
		info.ReleaseGroup == "" ||
		info.Quality.Quality.Key == quality.KeyUnknown ||
		strings.TrimSpace(info.PrimaryMovieTitle()) == "" ||
		strings.TrimSpace(info.ReleaseTitle) == "" {
		return "", false
	}

	return info.ReleaseTitle, true
}

// IsMovieSceneTitle reports whether MovieSceneTitle accepts the name.
func IsMovieSceneTitle(title string) bool {
	_, ok := MovieSceneTitle(title)
	return ok
}
