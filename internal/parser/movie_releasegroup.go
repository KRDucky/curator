// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Parser/ReleaseGroupParser.cs and
// src/NzbDrone.Core/MediaFiles/FileExtensions.cs (RemoveFileExtension with
// Radarr's MediaFileExtensions, which adds ".mk3d").
// Copyright the Radarr contributors. GPL-3.0.
// Curator changes: returns "" instead of null for "no group"; names over
// MaxNameLength characters have no group (the patterns slow down on long
// crafted input; the movie parser itself calls the uncapped version, as its
// simplified title can be a few characters longer than the name). Radarr has no
// pre-substitutions (ParserCommon.PreSubstitutionRegex is empty), so none run.
// Provider ID tags are left out (StripIDs).

package parser

import (
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/parser/rx"
)

var (
	movieReleaseGroupRegex = rx.I(`-(?<releasegroup>[a-z0-9]+(?<part2>-[a-z0-9]+)?(?!.+?(?:480p|576p|720p|1080p|2160p)))(?<!(?:WEB-(DL|Rip)|Blu-Ray|480p|576p|720p|1080p|2160p|DTS-HD|DTS-X|DTS-MA|DTS-ES|-ES|-EN|-CAT|-ENG|-JAP|-GER|-FRA|-FRE|-ITA|-HDRip|\d{1,2}-bit|[ ._]\d{4}-\d{2}|-\d{2}|tmdb(id)?-(?<tmdbid>\d+)|(?<imdbid>tt\d{7,8}))(?:\k<part2>)?)(?:\b|[-._ ]|$)|[-._ ]\[(?<releasegroup>[a-z0-9]+)\]$`)

	// Handle Exception Release Groups that don't follow -RlsGrp; Manual List
	// name only...be very careful with this last; high chance of false positives
	movieExceptionReleaseGroupRegexExact = rx.I(`\b(?<releasegroup>KRaLiMaRKo|E\.N\.D|D\-Z0N3|Koten_Gars|BluDragon|ZØNEHD|HQMUX|VARYG|YIFY|YTS(.(MX|LT|AG))?|TMd|Eml HDTeam|LMain|DarQ|BEN THE MEN|TAoE|QxR|126811)\b`)

	// groups whose releases end with RlsGroup) or RlsGroup]
	movieExceptionReleaseGroupRegex = rx.I(`(?<=[._ \[])(?<releasegroup>(Silence|afm72|Panda|Ghost|MONOLITH|Tigole|Joy|ImE|UTR|t3nzin|Anime Time|Project Angel|Hakata Ramen|HONE|GiLG|Vyndros|SEV|Garshasp|Kappa|Natty|RCVR|SAMPA|YOGI|r00t|EDGE2020|RZeroX|FreetheFish|Anna|Bandi|Qman|theincognito|HDO|DusIctv|DHD|CtrlHD|-ZR-|ADC|XZVN|RH|Kametsu|Celdra)(?=\]|\)))`)

	movieCleanReleaseGroupRegex = newReplace(rx.I(`(-(RP|1|NZBGeek|Obfuscated|Obfuscation|Scrambled|sample|Pre|postbot|xpost|Rakuv[a-z0-9]*|WhiteRev|BUYMORE|AsRequested|AlternativeToRequested|GEROV|Z0iDS3N|Chamele0n|4P|4Planet|AlteZachen|RePACKPOST))+$`), "")
)

// RemoveMovieFileExtension is RemoveFileExtension with Radarr's list of
// media extensions, which also strips ".mk3d".
func RemoveMovieFileExtension(title string) string {
	return fileExtensionRegex.ReplaceFunc(title, func(m *rx.Match) string {
		ext := strings.ToLower(m.String())
		if removableExtensions[ext] || ext == ".mk3d" {
			return ""
		}
		return m.String()
	})
}

// ParseMovieReleaseGroup returns the release group of a movie release name
// the way Radarr's ReleaseGroupParser does: the leading [SubGroup] of a
// fansub name, a known group that doesn't use the "-GROUP" suffix (YIFY,
// "Tigole)" ...), or the "-GROUP" suffix itself. It returns "" when there is
// none or when the candidate is a number, an episode token (S01, E05) or an
// 8-digit CRC.
//
// Radarr's list of exception groups, the words it refuses as a group
// (-ENG, -HDRip, IMDb/TMDb IDs) and the check order differ from Sonarr's, so
// this is separate from ParseReleaseGroup. A name over MaxNameLength
// characters returns "" without being read.
func ParseMovieReleaseGroup(title string) string {
	if tooLong(title) {
		return ""
	}
	return parseMovieReleaseGroup(StripIDs(title))
}

func parseMovieReleaseGroup(title string) string {
	title = strings.TrimSpace(title)
	title = RemoveMovieFileExtension(title)

	title = websitePrefix.Replace(title)
	title = cleanTorrentSuffix.Replace(title)

	if m := animeReleaseGroupRegex.Match(title); m != nil {
		return m.Group("subgroup")
	}

	title = movieCleanReleaseGroupRegex.Replace(title)

	if ms := movieExceptionReleaseGroupRegexExact.Matches(title); len(ms) > 0 {
		return ms[len(ms)-1].Group("releasegroup")
	}

	if ms := movieExceptionReleaseGroupRegex.Matches(title); len(ms) > 0 {
		return ms[len(ms)-1].Group("releasegroup")
	}

	if ms := movieReleaseGroupRegex.Matches(title); len(ms) > 0 {
		group := ms[len(ms)-1].Group("releasegroup")
		if _, err := strconv.ParseInt(strings.TrimSpace(group), 10, 32); err == nil {
			return ""
		}
		if invalidReleaseGroupRegex.IsMatch(group) {
			return ""
		}
		return group
	}

	return ""
}
