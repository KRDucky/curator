// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Parser/QualityParser.cs. Copyright the Sonarr
// contributors. GPL-3.0.
// Curator changes: results use Curator's quality list; no logging; a
// non-ASCII version digit is ignored instead of throwing; names over
// rx.MaxNameLength characters are Unknown.

package quality

import (
	"strings"

	"github.com/KRDucky/curator/internal/parser/rx"
)

var (
	sonarrSourceRegex = rx.New(`\b(?:
                                                                (?<bluray>BluRay|Blu-Ray|HD-?DVD|BDMux|BD(?!$))|
                                                                (?<webdl>WEB[-_. ]DL(?:mux)?|WEBDL|AmazonHD|AmazonSD|iTunesHD|MaxdomeHD|NetflixU?HD|WebHD|HBOMaxHD|DisneyHD|[. ]WEB[. ](?:[xh][ .]?26[456]|AVC|HEVC|EAC3|DDP?[ .]?5[. ]1)|[. ](?-i:WEB)$|(?:720|1080|2160)p[-. ]WEB[-. ]|[-. ]WEB[-. ](?:720|1080|2160)p|\b\s\/\sWEB\s\/\s\b|(?:AMZN|ATVP|DP|NF)[. -]WEB[. -](?!Rip))|
                                                                (?<webrip>WebRip|Web-Rip|WEBMux)|
                                                                (?<hdtv>HDTV)|
                                                                (?<bdrip>BDRip|BDLight)|
                                                                (?<brrip>BRRip)|
                                                                (?<dvd>DVD|DVDRip|NTSC|PAL|xvidvd)|
                                                                (?<dsr>WS[-_. ]DSR|DSR)|
                                                                (?<pdtv>PDTV)|
                                                                (?<sdtv>SDTV)|
                                                                (?<tvrip>TVRip)
                                                                )(?:\b|$|[ .])`,
		rx.IgnoreCase|rx.IgnorePatternWhitespace)

	sonarrRawHDRegex    = rx.I(`\b(?<rawhd>RawHD|Raw[-_. ]HD)\b`)
	sonarrMPEG2Regex    = rx.C(`\b(?<mpeg2>MPEG[-_. ]?2)\b`)
	sonarrProperRegex   = rx.I(`\b(?<proper>proper)\b`)
	sonarrRepackRegex   = rx.I(`\b(?<repack>repack\d?|rerip\d?)\b`)
	sonarrVersionRegex  = rx.I(`\d[-._ ]?v(?<version>\d)[-._ ]|\[v(?<version>\d)\]|repack(?<version>\d)|rerip(?<version>\d)|(?:480|576|720|1080|2160)p[._ ]v(?<version>\d)`)
	sonarrRealRegex     = rx.C(`\b(?<real>REAL)\b`)
	sonarrResolutionRx  = rx.I(`\b(?:(?<R360p>360p)|(?<R480p>480p|480i|640x480|848x480)|(?<R540p>540p)|(?<R576p>576p)|(?<R720p>720p|1280x720|960p)|(?<R1080p>1080p|1920x1080|1440p|FHD|1080i|4kto1080p)|(?<R2160p>2160p|3840x2160|4k[-_. ](?:UHD|HEVC|BD|H26[56])|(?:UHD|HEVC|BD|H26[56])[-_. ]4k))\b`)
	sonarrAltResRegex   = rx.I(`\b(?<R2160p>UHD)\b|(?<R2160p>\[4K\])`)
	sonarrCodecRegex    = rx.I(`\b(?:(?<x264>x264)|(?<h264>h264)|(?<xvidhd>XvidHD)|(?<xvid>Xvid)|(?<divx>divx))\b`)
	sonarrOtherSourceRx = rx.I(`(?<hdtv>HD[-_. ]TV)|(?<sdtv>SD[-_. ]TV)`)
	sonarrAnimeBlurayRx = rx.I(`bd(?:720|1080|2160)|(?<=[-_. (\[])bd(?=[-_. )\]])`)
	sonarrAnimeWebDlRx  = rx.I(`\[WEB\]|[\[\(]WEB[ .]`)
	sonarrHighDefPdtvRx = rx.I(`hr[-_. ]ws`)
	sonarrRemuxRegex    = rx.I(`(?:[_. ]|\d{4}p-|\bHybrid-)(?<remux>(?:(BD|UHD)[-_. ]?)?Remux)\b|(?<remux>(?:(BD|UHD)[-_. ]?)?Remux[_. ]\d{4}p)`)
)

// ParseSeries parses the quality of a TV or Anime release name or file name
// the way Sonarr's QualityParser.ParseQuality does, falling back to the file
// extension.
//
// Curator: a name over rx.MaxNameLength characters is Unknown without being
// read (some patterns slow down sharply on long crafted input).
func ParseSeries(name string) Model {
	if strings.TrimSpace(name) == "" || tooLong(name) {
		return newModel()
	}
	name = strings.TrimSpace(name)

	result := ParseSeriesName(name)

	// Based on extension.
	if result.Quality.Key == KeyUnknown && !containsInvalidPathChars(name) {
		result.Quality = extensionQuality(dotnetGetExtension(name), false)
		result.SourceDetectionSource = DetectedExtension
		result.ResolutionDetectionSource = DetectedExtension
	}
	return result
}

// ParseSeriesName parses the quality from the name alone, without the
// extension fallback (Sonarr's QualityParser.ParseQualityName).
// Curator: a name over rx.MaxNameLength characters is Unknown.
func ParseSeriesName(name string) Model {
	if tooLong(name) {
		return newModel()
	}
	normalizedName := strings.TrimSpace(strings.ReplaceAll(name, "_", " "))
	result := parseRevision(name, normalizedName, sonarrVersionRegex, sonarrProperRegex, sonarrRepackRegex, sonarrRealRegex)
	set := func(k string) Model {
		result.Quality = mustKey(k)
		return result
	}

	if sonarrRawHDRegex.IsMatch(normalizedName) {
		result.SourceDetectionSource = DetectedName
		result.ResolutionDetectionSource = DetectedName
		return set(KeyRawHD)
	}

	sourceMatch := lastMatch(sonarrSourceRegex, normalizedName)
	resolution := parseResolution(normalizedName, sonarrResolutionRx, sonarrAltResRegex)
	codec := sonarrCodecRegex.Match(normalizedName)
	remuxMatch := sonarrRemuxRegex.IsMatch(normalizedName)

	if resolution != resUnknown {
		result.ResolutionDetectionSource = DetectedName
	}

	if sourceMatch != nil {
		result.SourceDetectionSource = DetectedName

		switch {
		case sourceMatch.Has("bluray"):
			if has(codec, "xvid") || has(codec, "divx") {
				return set(KeyBluray480p)
			}
			switch resolution {
			case res2160p:
				return set(pick(remuxMatch, KeyRemux2160p, KeyBluray2160p))
			case res1080p:
				return set(pick(remuxMatch, KeyRemux1080p, KeyBluray1080p))
			case res576p:
				return set(KeyBluray576p)
			case res360p, res480p, res540p:
				return set(KeyBluray480p)
			}
			// Treat a remux without a source as 1080p, not 720p.
			// 720p remux should fallback as 720p BluRay.
			if remuxMatch && resolution != res720p {
				return set(KeyRemux1080p)
			}
			return set(KeyBluray720p)

		case sourceMatch.Has("webdl"):
			switch resolution {
			case res2160p:
				return set(KeyWEBDL2160p)
			case res1080p:
				return set(KeyWEBDL1080p)
			case res720p:
				return set(KeyWEBDL720p)
			}
			if strings.Contains(name, "[WEBDL]") {
				return set(KeyWEBDL720p)
			}
			return set(KeyWEBDL480p)

		case sourceMatch.Has("webrip"):
			switch resolution {
			case res2160p:
				return set(KeyWEBRip2160p)
			case res1080p:
				return set(KeyWEBRip1080p)
			case res720p:
				return set(KeyWEBRip720p)
			}
			return set(KeyWEBRip480p)

		case sourceMatch.Has("hdtv"):
			if sonarrMPEG2Regex.IsMatch(normalizedName) {
				return set(KeyRawHD)
			}
			switch resolution {
			case res2160p:
				return set(KeyHDTV2160p)
			case res1080p:
				return set(KeyHDTV1080p)
			case res720p:
				return set(KeyHDTV720p)
			}
			if strings.Contains(name, "[HDTV]") {
				return set(KeyHDTV720p)
			}
			return set(KeySDTV)

		case sourceMatch.Has("bdrip") || sourceMatch.Has("brrip"):
			switch resolution {
			case res720p:
				return set(KeyBluray720p)
			case res1080p:
				return set(KeyBluray1080p)
			case res2160p:
				return set(KeyBluray2160p)
			}
			return set(KeyBluray480p)

		case sourceMatch.Has("dvd"):
			return set(KeyDVD)

		case sourceMatch.Has("pdtv") || sourceMatch.Has("sdtv") || sourceMatch.Has("dsr") || sourceMatch.Has("tvrip"):
			if resolution == res1080p || containsIgnoreCase(normalizedName, "1080p") {
				return set(KeyHDTV1080p)
			}
			if resolution == res720p || containsIgnoreCase(normalizedName, "720p") {
				return set(KeyHDTV720p)
			}
			if sonarrHighDefPdtvRx.IsMatch(normalizedName) {
				result.ResolutionDetectionSource = DetectedName
				return set(KeyHDTV720p)
			}
			return set(KeySDTV)
		}
	}

	if sourceMatch == nil && remuxMatch && resolution != resUnknown {
		result.SourceDetectionSource = DetectedUnknown
		switch resolution {
		case res480p:
			return set(KeyBluray480p)
		case res720p:
			return set(KeyBluray720p)
		case res2160p:
			return set(KeyRemux2160p)
		case res1080p:
			return set(KeyRemux1080p)
		}
	}

	// Anime Bluray matching.
	if sonarrAnimeBlurayRx.IsMatch(normalizedName) {
		result.SourceDetectionSource = DetectedName
		if isSD(resolution) || containsIgnoreCase(normalizedName, "480p") {
			result.ResolutionDetectionSource = DetectedName
			return set(KeyDVD)
		}
		if resolution == res1080p || containsIgnoreCase(normalizedName, "1080p") {
			result.ResolutionDetectionSource = DetectedName
			return set(pick(remuxMatch, KeyRemux1080p, KeyBluray1080p))
		}
		if resolution == res2160p || containsIgnoreCase(normalizedName, "2160p") {
			result.ResolutionDetectionSource = DetectedName
			return set(pick(remuxMatch, KeyRemux2160p, KeyBluray2160p))
		}
		// Treat a remux without a source as 1080p, not 720p.
		// 720p remux should fallback as 720p BluRay.
		if remuxMatch && resolution != res720p {
			return set(KeyRemux1080p)
		}
		return set(KeyBluray720p)
	}

	if sonarrAnimeWebDlRx.IsMatch(normalizedName) {
		result.SourceDetectionSource = DetectedName
		if isSD(resolution) || containsIgnoreCase(normalizedName, "480p") {
			result.ResolutionDetectionSource = DetectedName
			return set(KeyWEBDL480p)
		}
		if resolution == res1080p || containsIgnoreCase(normalizedName, "1080p") {
			result.ResolutionDetectionSource = DetectedName
			return set(KeyWEBDL1080p)
		}
		if resolution == res2160p || containsIgnoreCase(normalizedName, "2160p") {
			result.ResolutionDetectionSource = DetectedName
			return set(KeyWEBDL2160p)
		}
		return set(KeyWEBDL720p)
	}

	if resolution != resUnknown {
		source := -1 // QualitySource.Unknown
		if remuxMatch {
			result.SourceDetectionSource = DetectedName
			source = 7 // BlurayRaw
		} else if q := extensionQuality(getPathExtension(name), false); q.Key != KeyUnknown {
			result.SourceDetectionSource = DetectedExtension
			source = sonarrSource(q)
		}

		find := func(fallback string, res int) Model {
			result.ResolutionDetectionSource = DetectedName
			if source == -1 {
				return set(fallback)
			}
			result.Quality = findSonarr(source, res)
			return result
		}
		switch {
		case resolution == res2160p:
			return find(KeyHDTV2160p, 2160)
		case resolution == res1080p:
			return find(KeyHDTV1080p, 1080)
		case resolution == res720p:
			return find(KeyHDTV720p, 720)
		case isSD(resolution):
			return find(KeySDTV, 480)
		}
	}

	if has(codec, "x264") {
		return set(KeySDTV)
	}

	if strings.Contains(normalizedName, "848x480") {
		result.ResolutionDetectionSource = DetectedName
		if strings.Contains(normalizedName, "dvd") {
			result.SourceDetectionSource = DetectedName
			return set(KeyDVD)
		}
		if containsIgnoreCase(normalizedName, "bluray") {
			result.SourceDetectionSource = DetectedName
			return set(KeyBluray480p)
		}
		return set(KeySDTV)
	}

	if containsIgnoreCase(normalizedName, "1280x720") {
		result.ResolutionDetectionSource = DetectedName
		if containsIgnoreCase(normalizedName, "bluray") {
			result.SourceDetectionSource = DetectedName
			return set(KeyBluray720p)
		}
		return set(KeyHDTV720p)
	}

	if containsIgnoreCase(normalizedName, "1920x1080") {
		result.ResolutionDetectionSource = DetectedName
		if containsIgnoreCase(normalizedName, "bluray") {
			result.SourceDetectionSource = DetectedName
			return set(KeyBluray1080p)
		}
		return set(KeyHDTV1080p)
	}

	for _, b := range []struct{ needle, key string }{
		{"bluray720p", KeyBluray720p},
		{"bluray1080p", KeyBluray1080p},
		{"bluray2160p", KeyBluray2160p},
	} {
		if containsIgnoreCase(normalizedName, b.needle) {
			result.SourceDetectionSource = DetectedName
			result.ResolutionDetectionSource = DetectedName
			return set(b.key)
		}
	}

	if k := otherSourceMatch(normalizedName, sonarrOtherSourceRx); k != KeyUnknown {
		result.SourceDetectionSource = DetectedName
		return set(k)
	}
	return result
}
