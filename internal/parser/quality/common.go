// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271 and
// Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Parser/QualityParser.cs (ParseResolution,
// OtherSourceMatch, ParseQualityModifiers and the Resolution enum, which are
// the same in both apps apart from their regexes).
// Copyright the Sonarr and Radarr contributors. GPL-3.0.
// Curator changes: shared between the two parsers, with each app's regexes
// passed in.

package quality

import (
	"strconv"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/parser/rx"
)

// Resolutions as the upstream Resolution enum.
const (
	resUnknown = 0
	res360p    = 360
	res480p    = 480
	res540p    = 540
	res576p    = 576
	res720p    = 720
	res1080p   = 1080
	res2160p   = 2160
)

func isSD(res int) bool {
	return res == res360p || res == res480p || res == res540p || res == res576p
}

func pick(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

// has is Groups[name].Success on a match that may have failed (nil).
func has(m *rx.Match, name string) bool { return m != nil && m.Has(name) }

// lastMatch is Matches(s).LastOrDefault().
func lastMatch(r *rx.Regex, s string) *rx.Match {
	ms := r.Matches(s)
	if len(ms) == 0 {
		return nil
	}
	return ms[len(ms)-1]
}

// parseResolution is QualityParser.ParseResolution.
func parseResolution(name string, resRx, altRx *rx.Regex) int {
	m := resRx.Match(name)
	alt := altRx.Match(name)
	if m == nil && alt == nil {
		return resUnknown
	}
	switch {
	case has(m, "R360p"):
		return res360p
	case has(m, "R480p"):
		return res480p
	case has(m, "R540p"):
		return res540p
	case has(m, "R576p"):
		return res576p
	case has(m, "R720p"):
		return res720p
	case has(m, "R1080p"):
		return res1080p
	case has(m, "R2160p"), has(alt, "R2160p"):
		return res2160p
	}
	return resUnknown
}

// otherSourceMatch is QualityParser.OtherSourceMatch.
func otherSourceMatch(name string, r *rx.Regex) string {
	m := r.Match(name)
	switch {
	case m == nil:
		return KeyUnknown
	case m.Has("sdtv"):
		return KeySDTV
	case m.Has("hdtv"):
		return KeyHDTV720p
	}
	return KeyUnknown
}

// parseRevision is QualityParser.ParseQualityModifiers: version from v2 /
// [v2] / repack2 tags, proper and repack bumps, and one Real per
// case-sensitive REAL in the raw name.
func parseRevision(name, normalizedName string, versionRx, properRx, repackRx, realRx *rx.Regex) Model {
	result := newModel()

	version, hasVersion := 0, false
	if m := versionRx.Match(normalizedName); m != nil {
		// Upstream's Convert.ToInt32 throws on a non-ASCII digit that \d
		// matched; Curator ignores the tag instead.
		if v, err := strconv.Atoi(m.Group("version")); err == nil {
			version, hasVersion = v, true
			result.Revision.Version = v
			result.RevisionDetectionSource = DetectedName
		}
	}
	bumped := func() int {
		if hasVersion {
			return version + 1
		}
		return 2
	}

	if properRx.IsMatch(normalizedName) {
		result.Revision.Version = bumped()
		result.RevisionDetectionSource = DetectedName
	}

	if repackRx.IsMatch(normalizedName) {
		result.Revision.Version = bumped()
		result.Revision.IsRepack = true
		result.RevisionDetectionSource = DetectedName
	}

	if n := len(realRx.Matches(name)); n > 0 {
		result.Revision.Real = n
		result.RevisionDetectionSource = DetectedName
	}
	return result
}

// tooLong reports whether a name is over rx.MaxNameLength characters.
func tooLong(name string) bool { return utf8.RuneCountInString(name) > rx.MaxNameLength }
