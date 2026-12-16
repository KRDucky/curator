// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Qualities/Quality.cs and QualitySource.cs.
// Copyright the Sonarr contributors. GPL-3.0.
// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Qualities/Quality.cs, QualitySource.cs and Modifier.cs.
// Copyright the Radarr contributors. GPL-3.0.
// Curator changes: one quality list for both apps, keyed by a stable string
// Key, with each app's ID and name alongside (the apps' numeric IDs clash);
// one Source enum covering both apps plus Radarr's Modifier, with methods
// giving each app's numeric values for custom-format specs. Quality
// definitions (sizes, weights) are not part of this package.

// Package quality holds Curator's quality list and the release-name quality
// parsers ported from Sonarr (ParseSeries) and Radarr (ParseMovie).
package quality

// Source is where a release was captured from. It covers both apps: Sonarr's
// TelevisionRaw and BlurayRaw are Television and Bluray with the RawHD and
// Remux modifiers, as in Radarr.
type Source int

// Sources. The numeric values are Curator's own; use SonarrValue/RadarrValue
// for the numbers the apps use.
const (
	SourceUnknown Source = iota
	SourceWorkprint
	SourceCam
	SourceTelesync
	SourceTelecine
	SourceDVD
	SourceTelevision
	SourceWeb
	SourceWebRip
	SourceBluray
)

var sourceNames = [...]string{"unknown", "workprint", "cam", "telesync", "telecine", "dvd", "television", "web", "webrip", "bluray"}

// String returns the lower-case Curator name ("television", "webrip").
func (s Source) String() string {
	if s < 0 || int(s) >= len(sourceNames) {
		return "unknown"
	}
	return sourceNames[s]
}

// ParseSource returns the Source with the given Curator name.
func ParseSource(name string) (Source, bool) {
	for i, n := range sourceNames {
		if n == name {
			return Source(i), true
		}
	}
	return SourceUnknown, false
}

// RadarrValue is the int of Radarr's QualitySource enum, as stored in a
// Radarr SourceSpecification: UNKNOWN 0, CAM 1, TELESYNC 2, TELECINE 3,
// WORKPRINT 4, DVD 5, TV 6, WEBDL 7, WEBRIP 8, BLURAY 9.
func (s Source) RadarrValue() int {
	switch s {
	case SourceCam:
		return 1
	case SourceTelesync:
		return 2
	case SourceTelecine:
		return 3
	case SourceWorkprint:
		return 4
	case SourceDVD:
		return 5
	case SourceTelevision:
		return 6
	case SourceWeb:
		return 7
	case SourceWebRip:
		return 8
	case SourceBluray:
		return 9
	}
	return 0
}

// SourceFromRadarr maps a Radarr QualitySource int to a Source.
func SourceFromRadarr(v int) (Source, bool) {
	for s := SourceUnknown; s <= SourceBluray; s++ {
		if s.RadarrValue() == v {
			return s, true
		}
	}
	return SourceUnknown, false
}

// SonarrValue is the int of Sonarr's QualitySource enum for this source and
// modifier, as stored in a Sonarr SourceSpecification: Unknown 0,
// Television 1, TelevisionRaw 2, Web 3, WebRip 4, DVD 5, Bluray 6,
// BlurayRaw 7. ok is false for sources Sonarr doesn't have (workprint, cam,
// telesync, telecine).
func SonarrValue(s Source, m Modifier) (v int, ok bool) {
	switch s {
	case SourceUnknown:
		return 0, true
	case SourceTelevision:
		if m == ModifierRawHD {
			return 2, true
		}
		return 1, true
	case SourceWeb:
		return 3, true
	case SourceWebRip:
		return 4, true
	case SourceDVD:
		return 5, true
	case SourceBluray:
		if m == ModifierRemux {
			return 7, true
		}
		return 6, true
	}
	return 0, false
}

// SourceFromSonarr maps a Sonarr QualitySource int to a Source and Modifier.
func SourceFromSonarr(v int) (Source, Modifier, bool) {
	switch v {
	case 0:
		return SourceUnknown, ModifierNone, true
	case 1:
		return SourceTelevision, ModifierNone, true
	case 2:
		return SourceTelevision, ModifierRawHD, true
	case 3:
		return SourceWeb, ModifierNone, true
	case 4:
		return SourceWebRip, ModifierNone, true
	case 5:
		return SourceDVD, ModifierNone, true
	case 6:
		return SourceBluray, ModifierNone, true
	case 7:
		return SourceBluray, ModifierRemux, true
	}
	return SourceUnknown, ModifierNone, false
}

// Modifier refines a Source, following Radarr's model.
type Modifier int

// Modifiers, in Radarr's order.
const (
	ModifierNone Modifier = iota
	ModifierRegional
	ModifierScreener
	ModifierRawHD
	ModifierBRDisk
	ModifierRemux
)

var modifierNames = [...]string{"none", "regional", "screener", "rawhd", "brdisk", "remux"}

// String returns the lower-case Curator name ("remux").
func (m Modifier) String() string {
	if m < 0 || int(m) >= len(modifierNames) {
		return "none"
	}
	return modifierNames[m]
}

// ParseModifier returns the Modifier with the given Curator name.
func ParseModifier(name string) (Modifier, bool) {
	for i, n := range modifierNames {
		if n == name {
			return Modifier(i), true
		}
	}
	return ModifierNone, false
}

// RadarrValue is the int of Radarr's Modifier enum, as stored in a Radarr
// QualityModifierSpecification: NONE 0, REGIONAL 1, SCREENER 2, RAWHD 3,
// BRDISK 4, REMUX 5.
func (m Modifier) RadarrValue() int {
	switch m {
	case ModifierRegional:
		return 1
	case ModifierScreener:
		return 2
	case ModifierRawHD:
		return 3
	case ModifierBRDisk:
		return 4
	case ModifierRemux:
		return 5
	}
	return 0
}

// ModifierFromRadarr maps a Radarr Modifier int to a Modifier.
func ModifierFromRadarr(v int) (Modifier, bool) {
	for m := ModifierNone; m <= ModifierRemux; m++ {
		if m.RadarrValue() == v {
			return m, true
		}
	}
	return ModifierNone, false
}

// Quality is one entry of Curator's quality list.
type Quality struct {
	// Key is Curator's stable identifier ("webdl-1080p", "remux-2160p").
	Key      string
	Source   Source
	Modifier Modifier
	// Resolution is the vertical resolution as Sonarr records it (0 when
	// unknown). Radarr differs only for DVD; see RadarrResolution.
	Resolution int
	// RadarrResolution is the resolution Radarr records, which its
	// ResolutionSpecification matches against: 0 for DVD, and for TELESYNC
	// whatever resolution the name carried.
	RadarrResolution int
	// SonarrID and SonarrName are Sonarr's Quality.Id and Name; SonarrID is
	// -1 when Sonarr has no such quality.
	SonarrID   int
	SonarrName string
	// RadarrID and RadarrName are Radarr's Quality.Id and Name; RadarrID is
	// -1 when Radarr has no such quality.
	RadarrID   int
	RadarrName string
}

// Name is a display name: Sonarr's name when Sonarr has the quality,
// otherwise Radarr's.
func (q Quality) Name() string {
	if q.SonarrID >= 0 {
		return q.SonarrName
	}
	return q.RadarrName
}

// String returns the Key.
func (q Quality) String() string { return q.Key }

// InSonarr reports whether Sonarr has this quality.
func (q Quality) InSonarr() bool { return q.SonarrID >= 0 }

// InRadarr reports whether Radarr has this quality.
func (q Quality) InRadarr() bool { return q.RadarrID >= 0 }

// SonarrSource is the Sonarr QualitySource int for this quality; ok is false
// when Sonarr has no equivalent source.
func (q Quality) SonarrSource() (int, bool) { return SonarrValue(q.Source, q.Modifier) }

// RadarrSource is the Radarr QualitySource int for this quality.
func (q Quality) RadarrSource() int { return q.Source.RadarrValue() }

// RadarrModifier is the Radarr Modifier int for this quality.
func (q Quality) RadarrModifier() int { return q.Modifier.RadarrValue() }

// Quality keys.
const (
	KeyUnknown     = "unknown"
	KeyWorkprint   = "workprint"
	KeyCam         = "cam"
	KeyTelesync    = "telesync"
	KeyTelecine    = "telecine"
	KeyDVDSCR      = "dvdscr"
	KeyRegional    = "regional"
	KeySDTV        = "sdtv"
	KeyDVD         = "dvd"
	KeyDVDR        = "dvd-r"
	KeyHDTV720p    = "hdtv-720p"
	KeyHDTV1080p   = "hdtv-1080p"
	KeyHDTV2160p   = "hdtv-2160p"
	KeyWEBDL480p   = "webdl-480p"
	KeyWEBDL720p   = "webdl-720p"
	KeyWEBDL1080p  = "webdl-1080p"
	KeyWEBDL2160p  = "webdl-2160p"
	KeyWEBRip480p  = "webrip-480p"
	KeyWEBRip720p  = "webrip-720p"
	KeyWEBRip1080p = "webrip-1080p"
	KeyWEBRip2160p = "webrip-2160p"
	KeyBluray480p  = "bluray-480p"
	KeyBluray576p  = "bluray-576p"
	KeyBluray720p  = "bluray-720p"
	KeyBluray1080p = "bluray-1080p"
	KeyBluray2160p = "bluray-2160p"
	KeyRemux1080p  = "remux-1080p"
	KeyRemux2160p  = "remux-2160p"
	KeyBRDisk      = "br-disk"
	KeyRawHD       = "raw-hd"
)

// all is Curator's quality list, in Radarr's Quality.All order (a superset
// of Sonarr's qualities). IDs and names are copied from both apps'
// Quality.cs.
var all = []Quality{
	{KeyUnknown, SourceUnknown, ModifierNone, 0, 0, 0, "Unknown", 0, "Unknown"},
	{KeyWorkprint, SourceWorkprint, ModifierNone, 0, 0, -1, "", 24, "WORKPRINT"},
	{KeyCam, SourceCam, ModifierNone, 0, 0, -1, "", 25, "CAM"},
	{KeyTelesync, SourceTelesync, ModifierNone, 0, 0, -1, "", 26, "TELESYNC"},
	{KeyTelecine, SourceTelecine, ModifierNone, 0, 0, -1, "", 27, "TELECINE"},
	{KeyDVDSCR, SourceDVD, ModifierScreener, 480, 480, -1, "", 28, "DVDSCR"},
	{KeyRegional, SourceDVD, ModifierRegional, 480, 480, -1, "", 29, "REGIONAL"},
	{KeySDTV, SourceTelevision, ModifierNone, 480, 480, 1, "SDTV", 1, "SDTV"},
	{KeyDVD, SourceDVD, ModifierNone, 480, 0, 2, "DVD", 2, "DVD"},
	{KeyDVDR, SourceDVD, ModifierRemux, 480, 480, -1, "", 23, "DVD-R"},
	{KeyHDTV720p, SourceTelevision, ModifierNone, 720, 720, 4, "HDTV-720p", 4, "HDTV-720p"},
	{KeyHDTV1080p, SourceTelevision, ModifierNone, 1080, 1080, 9, "HDTV-1080p", 9, "HDTV-1080p"},
	{KeyHDTV2160p, SourceTelevision, ModifierNone, 2160, 2160, 16, "HDTV-2160p", 16, "HDTV-2160p"},
	{KeyWEBDL480p, SourceWeb, ModifierNone, 480, 480, 8, "WEBDL-480p", 8, "WEBDL-480p"},
	{KeyWEBDL720p, SourceWeb, ModifierNone, 720, 720, 5, "WEBDL-720p", 5, "WEBDL-720p"},
	{KeyWEBDL1080p, SourceWeb, ModifierNone, 1080, 1080, 3, "WEBDL-1080p", 3, "WEBDL-1080p"},
	{KeyWEBDL2160p, SourceWeb, ModifierNone, 2160, 2160, 18, "WEBDL-2160p", 18, "WEBDL-2160p"},
	{KeyWEBRip480p, SourceWebRip, ModifierNone, 480, 480, 12, "WEBRip-480p", 12, "WEBRip-480p"},
	{KeyWEBRip720p, SourceWebRip, ModifierNone, 720, 720, 14, "WEBRip-720p", 14, "WEBRip-720p"},
	{KeyWEBRip1080p, SourceWebRip, ModifierNone, 1080, 1080, 15, "WEBRip-1080p", 15, "WEBRip-1080p"},
	{KeyWEBRip2160p, SourceWebRip, ModifierNone, 2160, 2160, 17, "WEBRip-2160p", 17, "WEBRip-2160p"},
	{KeyBluray480p, SourceBluray, ModifierNone, 480, 480, 13, "Bluray-480p", 20, "Bluray-480p"},
	{KeyBluray576p, SourceBluray, ModifierNone, 576, 576, 22, "Bluray-576p", 21, "Bluray-576p"},
	{KeyBluray720p, SourceBluray, ModifierNone, 720, 720, 6, "Bluray-720p", 6, "Bluray-720p"},
	{KeyBluray1080p, SourceBluray, ModifierNone, 1080, 1080, 7, "Bluray-1080p", 7, "Bluray-1080p"},
	{KeyBluray2160p, SourceBluray, ModifierNone, 2160, 2160, 19, "Bluray-2160p", 19, "Bluray-2160p"},
	{KeyRemux1080p, SourceBluray, ModifierRemux, 1080, 1080, 20, "Bluray-1080p Remux", 30, "Remux-1080p"},
	{KeyRemux2160p, SourceBluray, ModifierRemux, 2160, 2160, 21, "Bluray-2160p Remux", 31, "Remux-2160p"},
	{KeyBRDisk, SourceBluray, ModifierBRDisk, 1080, 1080, -1, "", 22, "BR-DISK"},
	{KeyRawHD, SourceTelevision, ModifierRawHD, 1080, 1080, 10, "Raw-HD", 10, "Raw-HD"},
}

var (
	byKey      = map[string]int{}
	bySonarrID = map[int]int{}
	byRadarrID = map[int]int{}
)

func init() {
	for i, q := range all {
		byKey[q.Key] = i
		if q.SonarrID >= 0 {
			bySonarrID[q.SonarrID] = i
		}
		if q.RadarrID >= 0 {
			byRadarrID[q.RadarrID] = i
		}
	}
}

// All returns every quality, in Radarr's Quality.All order.
func All() []Quality {
	out := make([]Quality, len(all))
	copy(out, all)
	return out
}

// ByKey returns the quality with the given Curator key.
func ByKey(key string) (Quality, bool) {
	i, ok := byKey[key]
	if !ok {
		return Quality{}, false
	}
	return all[i], true
}

// BySonarrID returns the quality Sonarr stores under id.
func BySonarrID(id int) (Quality, bool) {
	i, ok := bySonarrID[id]
	if !ok {
		return Quality{}, false
	}
	return all[i], true
}

// ByRadarrID returns the quality Radarr stores under id.
func ByRadarrID(id int) (Quality, bool) {
	i, ok := byRadarrID[id]
	if !ok {
		return Quality{}, false
	}
	return all[i], true
}

// mustKey returns a known quality; keys are package constants, so a miss is
// a programming error caught by tests. It returns Unknown rather than
// panicking.
func mustKey(key string) Quality {
	q, _ := ByKey(key)
	if q.Key == "" {
		return all[0]
	}
	return q
}

// Unknown is the quality of a name with no quality information.
func Unknown() Quality { return all[0] }
