// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Parser/QualityParser.cs. Copyright the Radarr
// contributors. GPL-3.0.
// Curator changes: names over rx.MaxNameLength characters are Unknown;
// results use Curator's quality list (TELESYNC's parsed
// resolution is written to the returned copy, as upstream mutates its fresh
// Quality instance); no logging; a non-ASCII version digit is ignored
// instead of throwing; BR-DISK needs disc evidence beyond a bare "BD" tag,
// and the 1080p HEVC exemption applies wherever the name starts (see
// curatorDiscEvidence).

package quality

import (
	"strings"

	"github.com/KRDucky/curator/internal/parser/rx"
)

var (
	radarrSourceRegex = rx.New(`\b(?:
                                                            (?<bluray>M?Blu[-_. ]?Ray|HD[-_. ]?DVD|BD(?!$)|UHD2?BD|BDISO|BDMux|BD25|BD50|BR[-_. ]?DISK)|
                                                            (?<webdl>WEB[-_. ]?DL(?:mux)?|AmazonHD|AmazonSD|iTunesHD|MaxdomeHD|NetflixU?HD|WebHD|HBOMaxHD|DisneyHD|[. ]WEB[. ](?:[xh][ .]?26[456]|AVC|HEVC|DDP?5[. ]1)|[. ](?-i:WEB)$|(?:\d{3,4}0p)[-. ](?:Hybrid[-_. ]?)?WEB[-. ]|[-. ]WEB[-. ]\d{3,4}0p|\b\s\/\sWEB\s\/\s\b|(?:AMZN|NF|DP)[. -]WEB[. -](?!Rip))|
                                                            (?<webrip>WebRip|Web-Rip|WEBMux)|
                                                            (?<hdtv>HDTV)|
                                                            (?<bdrip>BDRip|BDLight|HD[-_. ]?DVDRip|UHDBDRip)|
                                                            (?<brrip>BRRip)|
                                                            (?<dvdr>\d?x?M?DVD-?[R59])|
                                                            (?<dvd>DVD(?!-R)|DVDRip|xvidvd)|
                                                            (?<dsr>WS[-_. ]DSR|DSR)|
                                                            (?<regional>R[0-9]{1}|REGIONAL)|
                                                            (?<scr>SCR|SCREENER|DVDSCR|DVDSCREENER)|
                                                            (?<ts>TS[-_. ]|TELESYNCH?|HD-TS|HDTS|PDVD|TSRip|HDTSRip)|
                                                            (?<tc>TC|TELECINE|HD-TC|HDTC)|
                                                            (?<cam>CAMRIP|(?:NEW)?CAM|HD-?CAM(?:Rip)?|HQCAM)|
                                                            (?<wp>WORKPRINT|WP)|
                                                            (?<pdtv>PDTV)|
                                                            (?<sdtv>SDTV)|
                                                            (?<tvrip>TVRip)
                                                            )(?:\b|$|[ .])`,
		rx.IgnoreCase|rx.IgnorePatternWhitespace)

	radarrRawHDRegex  = rx.I(`\b(?<rawhd>RawHD|Raw[-_. ]HD)\b`)
	radarrMPEG2Regex  = rx.C(`\b(?<mpeg2>MPEG[-_. ]?2)\b`)
	radarrBRDiskRegex = rx.I(`^(?!.*\b((?<!HD[._ -]|HD)DVD|BDRip|720p|MKV|XviD|WMV|d3g|(BD)?REMUX|^(?=.*1080p)(?=.*HEVC)|[xh][-_. ]?26[456]|German.*[DM]L|((?<=\d{4}).*German.*([DM]L)?)(?=.*\b(AVC|HEVC|VC[-_. ]?1|MVC|MPEG[-_. ]?2)\b))\b)(((?=.*\b(Blu[-_. ]?ray|BD|HD[-_. ]?DVD)\b)(?=.*\b(AVC|HEVC|VC[-_. ]?1|MVC|MPEG[-_. ]?2|BDMV|ISO)\b))|^((?=.*\b(((?=.*\b((.*_)?COMPLETE.*|Dis[ck])\b)(?=.*(Blu[-_. ]?ray|HD[-_. ]?DVD)))|3D[-_. ]?BD|BR[-_. ]?DISK|Full[-_. ]?Blu[-_. ]?ray|^((?=.*((BD|UHD)[-_. ]?(25|50|66|100|ISO)))))))).*`)

	// Curator: Radarr's BR-DISK pattern counts a bare "BD" tag next to a
	// codec as a disc, and its "1080p and HEVC is an encode" exemption only
	// works when the name starts with a letter or digit. Fansub encodes such
	// as "[Group] Title (2016) [BD 1080p HEVC FLAC]" became BR-DISK, which
	// TRaSH profiles block. A disc now also needs disc evidence: Blu-ray or
	// HD-DVD spelled out, BDMV, ISO, BD25/50/66/100, BD-R, UHD-50 and the
	// like, COMPLETE, UNTOUCHED, Disc, BR-DISK or 3D BD; and 1080p with HEVC
	// anywhere is an encode (no 1080p Blu-ray disc uses HEVC).
	curatorDiscEvidence = rx.I(`\b(?:Blu[-_. ]?ray|HD[-_. ]?DVD|BDMV|ISO|(?:BD|UHD)[-_. ]?(?:25|50|66|100|ISO)|BD[-_. ]?R|BR[-_. ]?DISK|3D[-_. ]?BD|COMPLETE|UNTOUCHED|Dis[ck])\b`)
	curator1080p        = rx.I(`\b1080[pi]\b`)
	curatorHEVC         = rx.I(`\bHEVC\b`)
	radarrProperRegex   = rx.I(`\b(?<proper>proper)\b`)
	radarrRepackRegex   = rx.I(`\b(?<repack>repack\d?|rerip\d?)\b`)
	radarrVersionRegex  = rx.I(`\d[-._ ]?v(?<version>\d)[-._ ]|\[v(?<version>\d)\]|repack(?<version>\d)|rerip(?<version>\d)`)
	radarrRealRegex     = rx.C(`\b(?<real>REAL)\b`)
	radarrResolutionRx  = rx.I(`\b(?:(?<R360p>360p)|(?<R480p>480p|480i|640x480|848x480)|(?<R540p>540p)|(?<R576p>576p)|(?<R720p>720p|1280x720|960p)|(?<R1080p>1080p|1920x1080|1440p|FHD|1080i|4kto1080p)|(?<R2160p>2160p|3840x2160|4k[-_. ](?:UHD|HEVC|BD|H\.?26[56])|(?:UHD|HEVC|BD|H\.?26[56])[-_. ]4k))\b`)
	radarrAltResRegex   = rx.I(`\b(?<R2160p>UHD)\b|(?<R2160p>\[4K\])`)
	radarrCodecRegex    = rx.I(`\b(?:(?<x264>x264)|(?<h264>h264)|(?<xvidhd>XvidHD)|(?<xvid>X-?vid)|(?<divx>divx))\b`)
	radarrOtherSourceRx = rx.I(`(?<hdtv>HD[-_. ]TV)|(?<sdtv>SD[-_. ]TV)`)
	radarrAnimeBlurayRx = rx.I(`bd(?:720|1080|2160)|(?<=[-_. (\[])bd(?=[-_. )\]])`)
	radarrAnimeWebDlRx  = rx.I(`\[WEB\]|[\[\(]WEB[ .]`)
	radarrHighDefPdtvRx = rx.I(`hr[-_. ]ws`)
	radarrRemuxRegex    = rx.I(`(?:[_. \[]|\d{4}p-|\bHybrid-)(?<remux>(?:(BD|UHD)[-_. ]?)?Remux)\b|(?<remux>(?:(BD|UHD)[-_. ]?)?Remux[_. ]\d{4}p)`)
	radarrGermanRemuxRx = rx.I(`((?<=\d{4}).*German.*([DM]L)?)(?=.*\b(AVC|HEVC|VC[_. -]?1|MVC|MPEG[_. -]?2))(?=.*Blu-?ray)`)
)

// ParseMovie parses the quality of a Movie or Anime Movie release name or
// file name the way Radarr's QualityParser.ParseQuality does, falling back to
// the file extension.
//
// Curator: a name over rx.MaxNameLength characters is Unknown without being
// read (some patterns slow down sharply on long crafted input).
func ParseMovie(name string) Model {
	if strings.TrimSpace(name) == "" || tooLong(name) {
		return newModel()
	}
	name = strings.TrimSpace(name)

	result := ParseMovieName(name)

	// Based on extension.
	if result.Quality.Key == KeyUnknown && !containsInvalidPathChars(name) {
		result.Quality = extensionQuality(dotnetGetExtension(name), true)
		result.SourceDetectionSource = DetectedExtension
		result.ResolutionDetectionSource = DetectedExtension
		result.ModifierDetectionSource = DetectedExtension
	}
	return result
}

// ParseMovieName parses the quality from the name alone, without the
// extension fallback (Radarr's QualityParser.ParseQualityName).
// Curator: a name over rx.MaxNameLength characters is Unknown.
func ParseMovieName(name string) Model {
	if tooLong(name) {
		return newModel()
	}
	normalizedName := strings.TrimSpace(strings.ReplaceAll(name, "_", " "))
	result := parseRevision(name, normalizedName, radarrVersionRegex, radarrProperRegex, radarrRepackRegex, radarrRealRegex)
	set := func(k string) Model {
		result.Quality = mustKey(k)
		return result
	}

	sourceMatch := lastMatch(radarrSourceRegex, normalizedName)
	resolution := parseResolution(normalizedName, radarrResolutionRx, radarrAltResRegex)
	codec := radarrCodecRegex.Match(normalizedName)
	remuxMatch := radarrRemuxRegex.IsMatch(normalizedName) || radarrGermanRemuxRx.IsMatch(normalizedName)
	brDiskMatch := radarrBRDiskRegex.IsMatch(normalizedName) &&
		curatorDiscEvidence.IsMatch(normalizedName) &&
		!(curator1080p.IsMatch(normalizedName) && curatorHEVC.IsMatch(normalizedName))

	if radarrRawHDRegex.IsMatch(normalizedName) && !brDiskMatch {
		result.SourceDetectionSource = DetectedName
		result.ResolutionDetectionSource = DetectedName
		return set(KeyRawHD)
	}

	if resolution != resUnknown {
		result.ResolutionDetectionSource = DetectedName
	}

	if sourceMatch != nil {
		result.SourceDetectionSource = DetectedName

		switch {
		case sourceMatch.Has("bluray"):
			if brDiskMatch {
				return set(KeyBRDisk)
			}
			if has(codec, "xvid") || has(codec, "divx") {
				return set(KeyBluray480p)
			}
			switch resolution {
			case res2160p:
				return set(pick(remuxMatch, KeyRemux2160p, KeyBluray2160p))
			case res1080p:
				return set(pick(remuxMatch, KeyRemux1080p, KeyBluray1080p))
			case res720p:
				return set(KeyBluray720p)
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

		case sourceMatch.Has("scr"):
			return set(KeyDVDSCR)

		case sourceMatch.Has("cam"):
			return set(KeyCam)

		case sourceMatch.Has("ts"):
			result.Quality = mustKey(KeyTelesync)
			result.Quality.Resolution = resolution
			result.Quality.RadarrResolution = resolution
			return result

		case sourceMatch.Has("tc"):
			return set(KeyTelecine)

		case sourceMatch.Has("wp"):
			return set(KeyWorkprint)

		case sourceMatch.Has("regional"):
			return set(KeyRegional)

		case sourceMatch.Has("hdtv"):
			if radarrMPEG2Regex.IsMatch(normalizedName) {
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
			case res576p:
				return set(KeyBluray576p)
			}
			return set(KeyBluray480p)

		case sourceMatch.Has("dvdr"):
			return set(KeyDVDR)

		case sourceMatch.Has("dvd"):
			return set(KeyDVD)

		case sourceMatch.Has("pdtv") || sourceMatch.Has("sdtv") || sourceMatch.Has("dsr") || sourceMatch.Has("tvrip"):
			if resolution == res1080p || containsIgnoreCase(normalizedName, "1080p") {
				return set(KeyHDTV1080p)
			}
			if resolution == res720p || containsIgnoreCase(normalizedName, "720p") {
				return set(KeyHDTV720p)
			}
			if radarrHighDefPdtvRx.IsMatch(normalizedName) {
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
	if radarrAnimeBlurayRx.IsMatch(normalizedName) {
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

	if radarrAnimeWebDlRx.IsMatch(normalizedName) {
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
		source, modifier := SourceUnknown, ModifierNone
		if remuxMatch {
			result.SourceDetectionSource = DetectedName
			source, modifier = SourceBluray, ModifierRemux
		} else if q := extensionQuality(getPathExtension(name), true); q.Key != KeyUnknown {
			result.SourceDetectionSource = DetectedExtension
			source = q.Source
		}

		find := func(fallback string, res int) Model {
			result.ResolutionDetectionSource = DetectedName
			if source == SourceUnknown {
				return set(fallback)
			}
			result.Quality = findRadarr(source, res, modifier)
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

	if containsIgnoreCase(normalizedName, "848x480") {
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

	if k := otherSourceMatch(normalizedName, radarrOtherSourceRx); k != KeyUnknown {
		result.SourceDetectionSource = DetectedName
		return set(k)
	}
	return result
}
