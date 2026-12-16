// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Parser/Model/ParsedEpisodeInfo.cs, Model/SeriesTitleInfo.cs,
// Model/ReleaseType.cs, SeasonNumbersFormatter.cs and ValidateParsedEpisodeInfo.cs.
// Copyright the Sonarr contributors. GPL-3.0.
// Curator changes: Quality and Languages are not part of EpisodeInfo yet
// (integration: quality/languages); ValidateForSeriesType takes the series
// type instead of a Series and doesn't log; String omits the quality.

package parser

import (
	"fmt"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
)

// ReleaseType classifies an episode release (Sonarr's ReleaseType, used by
// the "Release Type" custom-format condition).
type ReleaseType int

const (
	ReleaseTypeUnknown ReleaseType = iota
	ReleaseTypeSingleEpisode
	ReleaseTypeMultiEpisode
	ReleaseTypeSeasonPack
	ReleaseTypeMultiSeasonPack
)

// String returns the Sonarr enum name.
func (r ReleaseType) String() string {
	switch r {
	case ReleaseTypeSingleEpisode:
		return "SingleEpisode"
	case ReleaseTypeMultiEpisode:
		return "MultiEpisode"
	case ReleaseTypeSeasonPack:
		return "SeasonPack"
	case ReleaseTypeMultiSeasonPack:
		return "MultiSeasonPack"
	}
	return "Unknown"
}

// SeriesTitleInfo splits the parsed series title into the parts used to
// look the series up.
type SeriesTitleInfo struct {
	// Title is the series title as parsed ("Series Title 2004").
	Title string
	// TitleWithoutYear drops a trailing year ("Series Title").
	TitleWithoutYear string
	// Year is the trailing year, or 0.
	Year int
	// AllTitles holds each alternative title when the name carries several
	// ("Title (Other Title)", "A | B", "A AKA B", "A / B"); nil otherwise.
	// Curator: native-script titles are listed too, including ones the name
	// writes next to the Latin title ("葬送的芙莉莲 Sousou no Frieren") or that
	// Sonarr's Chinese pre-substitutions drop.
	AllTitles []string
}

// EpisodeInfo is what a TV release name says about itself (Sonarr's
// ParsedEpisodeInfo).
type EpisodeInfo struct {
	// ReleaseTitle is the input without a media file extension.
	ReleaseTitle    string
	SeriesTitle     string
	SeriesTitleInfo SeriesTitleInfo

	// Quality comes from quality.ParseSeries on the whole name.
	Quality quality.Model
	// Languages come from language.ParseSeries on the part after the episode
	// numbers (ReleaseTokens); never empty, language.Unknown when none found.
	Languages []language.Language

	SeasonNumbers  []int
	EpisodeNumbers []int
	// AbsoluteEpisodeNumbers are anime-style absolute numbers.
	AbsoluteEpisodeNumbers []int
	// SpecialAbsoluteEpisodeNumbers are fractional absolute numbers such as
	// 13.5 (recaps); Sonarr stores them as decimal.
	SpecialAbsoluteEpisodeNumbers []float64
	// AirDate is "yyyy-MM-dd" for daily releases, else "".
	AirDate string

	FullSeason      bool
	IsPartialSeason bool
	IsSeasonExtra   bool
	IsSeasonTitle   bool
	IsSplitEpisode  bool
	IsMiniSeries    bool
	Special         bool

	// ReleaseGroup is "" when there is none.
	ReleaseGroup string
	// ReleaseHash is the CRC32 of a fansub release ("ABCD1234"), or "".
	ReleaseHash string
	SeasonPart  int
	// ReleaseTokens is the part of the name after the season/episode
	// numbers, which the language parser reads.
	ReleaseTokens string
	// DailyPart is the "Part N" of a daily episode, or 0.
	DailyPart int
}

// IsDaily reports whether the release is identified by air date.
func (e *EpisodeInfo) IsDaily() bool { return strings.TrimSpace(e.AirDate) != "" }

// IsAbsoluteNumbering reports whether the release uses absolute numbers.
func (e *EpisodeInfo) IsAbsoluteNumbering() bool { return len(e.AbsoluteEpisodeNumbers) > 0 }

// IsMultiSeason reports whether the release spans several seasons.
func (e *EpisodeInfo) IsMultiSeason() bool { return len(e.SeasonNumbers) > 1 }

// IsPossibleSpecialEpisode reports whether the release might be a special
// that the series lookup should try to match by title.
func (e *EpisodeInfo) IsPossibleSpecialEpisode() bool {
	noTitle := strings.TrimSpace(e.SeriesTitle) == ""
	firstSeason := -1
	if len(e.SeasonNumbers) > 0 {
		firstSeason = e.SeasonNumbers[0]
	}
	return (strings.TrimSpace(e.AirDate) == "" && noTitle &&
		(len(e.EpisodeNumbers) == 0 || firstSeason == 0)) ||
		(!noTitle && e.Special) ||
		(len(e.EpisodeNumbers) == 1 && e.EpisodeNumbers[0] == 0)
}

// IsPossibleSceneSeasonSpecial reports an "SxxE00" release in a regular
// season, which scene groups use for specials.
func (e *EpisodeInfo) IsPossibleSceneSeasonSpecial() bool {
	first := 0
	if len(e.SeasonNumbers) > 0 {
		first = e.SeasonNumbers[0]
	}
	return first != 0 && len(e.EpisodeNumbers) == 1 && e.EpisodeNumbers[0] == 0
}

// ReleaseType classifies the release.
func (e *EpisodeInfo) ReleaseType() ReleaseType {
	switch {
	case len(e.EpisodeNumbers) > 1 || len(e.AbsoluteEpisodeNumbers) > 1:
		return ReleaseTypeMultiEpisode
	case len(e.EpisodeNumbers) == 1 || len(e.AbsoluteEpisodeNumbers) == 1:
		return ReleaseTypeSingleEpisode
	case e.FullSeason && e.IsMultiSeason():
		return ReleaseTypeMultiSeasonPack
	case e.FullSeason:
		return ReleaseTypeSeasonPack
	}
	return ReleaseTypeUnknown
}

// String describes the parse for logs and the release tester, like Sonarr's
// ToString without the quality ("Series Title - S02E05-06").
func (e *EpisodeInfo) String() string {
	ep := "[Unknown Episode]"
	firstSeason := 0
	if len(e.SeasonNumbers) > 0 {
		firstSeason = e.SeasonNumbers[0]
	}
	switch {
	case e.IsDaily() && len(e.EpisodeNumbers) == 0:
		ep = e.AirDate
	case e.FullSeason:
		if len(e.SeasonNumbers) > 0 {
			ep = FormatSeasonNumbers(e.SeasonNumbers, 2)
		} else {
			ep = "[Unknown Season]"
		}
	case len(e.EpisodeNumbers) > 0:
		nums := make([]string, len(e.EpisodeNumbers))
		for i, n := range e.EpisodeNumbers {
			nums[i] = fmt.Sprintf("%02d", n)
		}
		ep = fmt.Sprintf("S%02dE%s", firstSeason, strings.Join(nums, "-"))
	case len(e.AbsoluteEpisodeNumbers) > 0:
		nums := make([]string, len(e.AbsoluteEpisodeNumbers))
		for i, n := range e.AbsoluteEpisodeNumbers {
			nums[i] = fmt.Sprintf("%03d", n)
		}
		ep = strings.Join(nums, "-")
	case e.Special:
		if firstSeason != 0 {
			ep = fmt.Sprintf("[Unknown Season %02d Special]", firstSeason)
		} else {
			ep = "[Unknown Special]"
		}
	}
	return e.SeriesTitle + " - " + ep
}

// FormatSeasonNumbers renders seasons (deduplicated and sorted) as
// "Season 2", "Seasons 1-3" for a consecutive run, or "Seasons 1, 3, 5",
// zero-padding each number to width digits (Sonarr's SeasonNumbersFormatter;
// width 2 is its "00" format).
func FormatSeasonNumbers(seasonNumbers []int, width int) string {
	seasons := slices.Clone(seasonNumbers)
	slices.Sort(seasons)
	seasons = slices.Compact(seasons)
	switch {
	case len(seasons) == 0:
		return ""
	case len(seasons) == 1:
		return "Season " + pad(seasons[0], width)
	case seasons[len(seasons)-1]-seasons[0]+1 == len(seasons):
		return "Seasons " + pad(seasons[0], width) + "-" + pad(seasons[len(seasons)-1], width)
	}
	parts := make([]string, len(seasons))
	for i, s := range seasons {
		parts[i] = pad(s, width)
	}
	return "Seasons " + strings.Join(parts, ", ")
}

// SeriesType is how a series numbers its episodes.
type SeriesType int

const (
	SeriesTypeStandard SeriesType = iota
	SeriesTypeDaily
	SeriesTypeAnime
)

// ValidateForSeriesType reports whether the parse fits a series of the
// given type: a daily-style (air date) release doesn't fit a standard series.
func ValidateForSeriesType(info *EpisodeInfo, seriesType SeriesType) bool {
	return !(info.IsDaily() && seriesType == SeriesTypeStandard)
}
