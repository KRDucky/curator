// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/MediaFiles/MediaFileExtensions.cs,
// src/NzbDrone.Core/Qualities/QualityFinder.cs and the path helpers used by
// QualityParser (NzbDrone.Common PathExtensions). Copyright the Sonarr
// contributors. GPL-3.0.
// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// the same files. Copyright the Radarr contributors. GPL-3.0.
// Curator changes: the finders work on per-app tables built from Curator's
// list; .NET's Linux path rules are applied (only NUL is an invalid path
// character, only '/' separates directories); no logging.

package quality

import (
	"slices"
	"strings"
)

var commonExtensions = map[string]string{
	".webm": KeyUnknown,

	".m4v": KeySDTV, ".3gp": KeySDTV, ".nsv": KeySDTV, ".ty": KeySDTV, ".strm": KeySDTV,
	".rm": KeySDTV, ".rmvb": KeySDTV, ".m3u": KeySDTV, ".ifo": KeySDTV, ".mov": KeySDTV,
	".qt": KeySDTV, ".divx": KeySDTV, ".xvid": KeySDTV, ".bivx": KeySDTV, ".nrg": KeySDTV,
	".pva": KeySDTV, ".wmv": KeySDTV, ".asf": KeySDTV, ".asx": KeySDTV, ".ogm": KeySDTV,
	".ogv": KeySDTV, ".m2v": KeySDTV, ".avi": KeySDTV, ".bin": KeySDTV, ".dat": KeySDTV,
	".dvr-ms": KeySDTV, ".mpg": KeySDTV, ".mpeg": KeySDTV, ".mp4": KeySDTV, ".avc": KeySDTV,
	".vp3": KeySDTV, ".svq3": KeySDTV, ".nuv": KeySDTV, ".viv": KeySDTV, ".dv": KeySDTV,
	".fli": KeySDTV, ".flv": KeySDTV, ".wpl": KeySDTV,

	".img": KeyDVD, ".iso": KeyDVD, ".vob": KeyDVD,

	".m2ts": KeyBluray720p,
}

// Sonarr and Radarr differ only on these.
var sonarrExtensions = map[string]string{
	".mkv": KeyHDTV720p, ".ts": KeyHDTV720p, ".wtv": KeyHDTV720p,
}

var radarrExtensions = map[string]string{
	".mkv": KeyWEBDL720p, ".mk3d": KeyWEBDL720p, ".ts": KeySDTV, ".wtv": KeySDTV,
}

// extensionQuality is MediaFileExtensions.GetQualityForExtension
// (case-insensitive, Unknown when not listed).
func extensionQuality(ext string, movie bool) Quality {
	ext = asciiLower(ext)
	app := sonarrExtensions
	if movie {
		app = radarrExtensions
	}
	if k, ok := app[ext]; ok {
		return mustKey(k)
	}
	if k, ok := commonExtensions[ext]; ok {
		return mustKey(k)
	}
	return Unknown()
}

// IsVideoExtension reports whether ext (with its dot) is a video file
// extension the app recognises (MediaFileExtensions.Extensions).
func IsVideoExtension(ext string, movie bool) bool {
	ext = asciiLower(ext)
	if _, ok := commonExtensions[ext]; ok {
		return true
	}
	app := sonarrExtensions
	if movie {
		app = radarrExtensions
	}
	_, ok := app[ext]
	return ok
}

// dotnetGetExtension is System.IO.Path.GetExtension on Linux: the text from
// the last '.' after the last '/', or "" when there is none or the '.' ends
// the path.
func dotnetGetExtension(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		switch path[i] {
		case '.':
			if i == len(path)-1 {
				return ""
			}
			return path[i:]
		case '/':
			return ""
		}
	}
	return ""
}

// getPathExtension is NzbDrone's string.GetPathExtension: the text from the
// last '.' anywhere in the string.
func getPathExtension(path string) string {
	i := strings.LastIndexByte(path, '.')
	if i == -1 || i == len(path)-1 {
		return ""
	}
	return path[i:]
}

// containsInvalidPathChars is NzbDrone's ContainsInvalidPathChars on Linux,
// where Path.GetInvalidPathChars() is just NUL.
func containsInvalidPathChars(s string) bool {
	return strings.IndexByte(s, 0) >= 0
}

func asciiLower(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// containsIgnoreCase is NzbDrone's ContainsIgnoreCase for the ASCII needles
// the parsers use.
func containsIgnoreCase(s, sub string) bool {
	return strings.Contains(asciiLower(s), asciiLower(sub))
}

// sonarrOrder is Sonarr's Quality.All order, which QualityFinder walks.
var sonarrOrder = []string{
	KeyUnknown, KeySDTV, KeyDVD, KeyWEBRip480p, KeyWEBDL480p, KeyBluray480p, KeyBluray576p,
	KeyHDTV720p, KeyWEBRip720p, KeyWEBDL720p, KeyBluray720p, KeyBluray1080p, KeyHDTV1080p,
	KeyWEBRip1080p, KeyWEBDL1080p, KeyRawHD, KeyHDTV2160p, KeyWEBRip2160p, KeyWEBDL2160p,
	KeyBluray2160p, KeyRemux1080p, KeyRemux2160p,
}

// sonarrSource is the Sonarr QualitySource int of q (only called on
// qualities Sonarr has).
func sonarrSource(q Quality) int {
	v, _ := q.SonarrSource()
	return v
}

// findSonarr is Sonarr's QualityFinder.FindBySourceAndResolution, with
// source as a Sonarr QualitySource int.
func findSonarr(source, resolution int) Quality {
	for _, k := range sonarrOrder {
		q := mustKey(k)
		if sonarrSource(q) == source && q.Resolution == resolution {
			return q
		}
	}

	// Handle 576p releases that have a Television or Web source, so they
	// don't get rolled up to Bluray 576p.
	if resolution < 720 {
		switch source {
		case 1: // Television
			return mustKey(KeySDTV)
		case 3: // Web
			return mustKey(KeyWEBDL480p)
		case 4: // WebRip
			return mustKey(KeyWEBRip480p)
		}
	}

	var matching []Quality
	for _, k := range sonarrOrder {
		if q := mustKey(k); q.Resolution == resolution {
			matching = append(matching, q)
		}
	}
	slices.SortStableFunc(matching, func(a, b Quality) int { return sonarrSource(a) - sonarrSource(b) })
	for _, q := range matching {
		if sonarrSource(q) >= source {
			return q
		}
	}
	return Unknown()
}

// radarrOrder is Radarr's Quality.All order, which QualityFinder walks.
var radarrOrder = []string{
	KeyUnknown, KeyWorkprint, KeyCam, KeyTelesync, KeyTelecine, KeyDVDSCR, KeyRegional,
	KeySDTV, KeyDVD, KeyDVDR, KeyHDTV720p, KeyHDTV1080p, KeyHDTV2160p, KeyWEBDL480p,
	KeyWEBDL720p, KeyWEBDL1080p, KeyWEBDL2160p, KeyWEBRip480p, KeyWEBRip720p, KeyWEBRip1080p,
	KeyWEBRip2160p, KeyBluray480p, KeyBluray576p, KeyBluray720p, KeyBluray1080p, KeyBluray2160p,
	KeyRemux1080p, KeyRemux2160p, KeyBRDisk, KeyRawHD,
}

// findRadarr is Radarr's QualityFinder.FindBySourceAndResolution.
func findRadarr(source Source, resolution int, modifier Modifier) Quality {
	src := source.RadarrValue()

	// Check for a perfect 3-way match.
	for _, k := range radarrOrder {
		q := mustKey(k)
		if q.RadarrSource() == src && q.RadarrResolution == resolution && q.Modifier == modifier {
			return q
		}
	}

	// Check for Source and Modifier Match for Qualities with Unknown
	// Resolution.
	var unknownRes []Quality
	for _, k := range radarrOrder {
		q := mustKey(k)
		if q.RadarrSource() == src && q.RadarrResolution == 0 && q.Modifier == modifier && q.Key != KeyUnknown {
			unknownRes = append(unknownRes, q)
		}
	}
	if len(unknownRes) == 1 {
		return unknownRes[0]
	}
	for _, q := range unknownRes {
		if q.RadarrSource() >= src {
			return q
		}
	}

	// Check for Modifier match.
	var matching []Quality
	for _, k := range radarrOrder {
		if q := mustKey(k); q.Modifier == modifier && q.RadarrResolution == resolution {
			matching = append(matching, q)
		}
	}
	slices.SortStableFunc(matching, func(a, b Quality) int { return a.RadarrSource() - b.RadarrSource() })
	for _, q := range matching {
		if q.RadarrSource() >= src {
			return q
		}
	}
	return Unknown()
}
