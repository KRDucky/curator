// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Parser/ReleaseGroupParser.cs. Copyright the Sonarr contributors. GPL-3.0.
// Curator changes: returns "" instead of null for "no group"; names over
// MaxNameLength characters have no group (the patterns slow down on long
// crafted input); provider ID tags are left out, so a leading "[tvdbid-1]"
// isn't a fansub group.

package parser

import (
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/parser/rx"
)

var (
	releaseGroupRegex = rx.I(`-(?<releasegroup>[A-Za-zÀ-ÖØ-öø-ÿ0-9]+(?<part2>-[A-Za-zÀ-ÖØ-öø-ÿ0-9]+)?(?!.+?(?:HDTV|SDTV|480p|576p|720p|1080p|2160p)))(?<!(?:HDTV|SDTV|WEB-DL|Blu-Ray|480p|576p|720p|1080p|2160p|DTS-HD|DTS-X|DTS-MA|DTS-ES|-ES|-EN|-CAT|-GER|-FRA|-FRE|-ITA|\d{1,2}-bit|[ ._]\d{4}-\d{2}|-\d{2})(?:\k<part2>)?)(?:\b|[-._ ]|$)|[-._ ]\[(?<releasegroup>[A-Za-zÀ-ÖØ-öø-ÿ0-9]+)\]$`)

	invalidReleaseGroupRegex = rx.I(`^([se]\d+|[0-9a-f]{8})$`)

	animeReleaseGroupRegex = rx.I(`^(?:\[(?<subgroup>(?!\s).+?(?<!\s))\](?:_|-|\s|\.)?)`)

	// Handle Exception Release Groups that don't follow -RlsGrp; Manual List
	// name only...be very careful with this last; high chance of false positives
	exceptionReleaseGroupRegexExact = rx.I(`(?:(?<releasegroup>Fight-BB|VARYG|E\.N\.D|KRaLiMaRKo|BluDragon|DarQ|KCRT|BEN[_. ]THE[_. ]MEN|TAoE|QxR|Vialle)\b)`)

	// groups whose releases end with RlsGroup) or RlsGroup]
	exceptionReleaseGroupRegex = rx.I(`(?<=[._ \[])(?<releasegroup>(Joy|ImE|UTR|t3nzin|Anime Time|Project Angel|Hakata Ramen|HONE|Vyndros|SEV|Garshasp|Kappa|Natty|RCVR|SAMPA|YOGI|r00t|EDGE2020|Celdra)(?=\]|\)))`)

	cleanReleaseGroupRegex = newReplace(rx.I(`^(.*?[-._ ](S\d+E\d+)[-._ ])|(-(RP|1|NZBGeek|\[N-Z-B\]|Obfuscated|Scrambled|sample|Pre|postbot|xpost|Rakuv[a-z0-9]*|WhiteRev|BUYMORE|AsRequested|AlternativeToRequested|GEROV|Z0iDS3N|Chamele0n|4P|4Planet|AlteZachen|RePACKPOST))+$`), "")
)

// ParseReleaseGroup returns the release group of a release name: the
// leading [SubGroup] of a fansub name, a known group that doesn't use the
// "-GROUP" suffix, or the "-GROUP" suffix itself. It returns "" when there is
// none or when the candidate is a number, an episode token (S01, E05) or an
// 8-digit CRC. It is shared by series and movie names. A name over
// MaxNameLength characters returns "" without being read.
func ParseReleaseGroup(title string) string {
	if tooLong(title) {
		return ""
	}
	title = strings.TrimSpace(StripIDs(title))
	title = RemoveFileExtension(title)
	for _, r := range preSubstitutions {
		if r.TryReplace(&title) {
			break
		}
	}

	title = websitePrefix.Replace(title)
	title = cleanTorrentSuffix.Replace(title)

	if m := animeReleaseGroupRegex.Match(title); m != nil {
		return m.Group("subgroup")
	}

	title = cleanReleaseGroupRegex.Replace(title)

	if ms := exceptionReleaseGroupRegex.Matches(title); len(ms) > 0 {
		return ms[len(ms)-1].Group("releasegroup")
	}

	if ms := exceptionReleaseGroupRegexExact.Matches(title); len(ms) > 0 {
		return ms[len(ms)-1].Group("releasegroup")
	}

	if ms := releaseGroupRegex.Matches(title); len(ms) > 0 {
		group := ms[len(ms)-1].Group("releasegroup")
		if _, err := strconv.ParseInt(group, 10, 32); err == nil {
			return ""
		}
		if invalidReleaseGroupRegex.IsMatch(group) {
			return ""
		}
		return group
	}

	return ""
}
