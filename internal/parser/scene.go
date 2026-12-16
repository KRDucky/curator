// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Parser/SceneChecker.cs. Copyright the Sonarr contributors. GPL-3.0.
// Curator changes: the quality test comes from Options.HasQuality.

package parser

import "strings"

// IsSceneTitle reports whether a name looks like a scene release
// ("Series.Title.S01E01.720p.HDTV.x264-GROUP"): dotted, no spaces, and it
// parses with a series title, a release group and a known quality. It prefers
// false negatives: a name that might not be scene is reported as not scene.
// Names over MaxNameLength characters report false.
func IsSceneTitle(title string) bool {
	return IsSceneTitleWith(title, defaultOptions)
}

// IsSceneTitleWith is IsSceneTitle with explicit options. Without
// opts.HasQuality the quality counts as unknown, so the answer is false.
func IsSceneTitleWith(title string, opts Options) bool {
	if !strings.Contains(title, ".") || strings.Contains(title, " ") {
		return false
	}

	info := parseTitle(title, opts)
	if info == nil || info.ReleaseGroup == "" || strings.TrimSpace(info.SeriesTitle) == "" {
		return false
	}

	return opts.HasQuality != nil && opts.HasQuality(title)
}
