package naming

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/language"

	"github.com/KRDucky/curator/internal/probe"
)

// named returns the first name that the release's own name has, else the last.
func named(release string, names ...string) string {
	for _, n := range names {
		if strings.Contains(strings.ToLower(release), strings.ToLower(n)) {
			return n
		}
	}
	return names[len(names)-1]
}

func videoCodec(v *probe.Video, release string) string {
	if v == nil {
		return ""
	}
	switch c := v.Codec; {
	case c == "h264":
		return named(release, "AVC", "x264", "h264")
	case c == "hevc":
		return named(release, "HEVC", "x265", "h265")
	case c == "vvc":
		return named(release, "VVC", "x266", "h266")
	case c == "mpeg2video":
		return "MPEG2"
	case c == "mpeg1video":
		return "MPEG"
	case c == "mpeg4", strings.Contains(c, "msmpeg4"):
		return named(release, "XviD", "DivX", "")
	case c == "vc1", c == "av1", c == "vp7", c == "vp8", c == "vp9":
		return strings.ToUpper(c)
	case strings.Contains(c, "vp6"):
		return "VP6"
	case c == "wmv1", c == "wmv2", c == "wmv3":
		return "WMV"
	case slices.Contains([]string{"qtrle", "rpza", "rv10", "rv20", "rv30", "rv40", "cinepak", "rawvideo", "msvideo1"}, c):
		return ""
	default:
		return c
	}
}

func audioCodec(a probe.Audio) string {
	atmos := strings.Contains(a.Profile, "Dolby Atmos")
	switch c := a.Codec; {
	case c == "truehd" && atmos:
		return "TrueHD Atmos"
	case c == "truehd":
		return "TrueHD"
	case c == "eac3" && atmos:
		return "EAC3 Atmos"
	case c == "dts" && strings.Contains(a.Profile, "DTS:X"):
		return "DTS-X"
	case c == "dts" && slices.Contains([]string{"DTS-HD MA", "DTS-ES", "DTS-HD HRA", "DTS Express", "DTS 96/24"}, a.Profile):
		return a.Profile
	case c == "aac" && (a.Profile == "HE-AAC" || a.Profile == "xHE-AAC"):
		return a.Profile
	case c == "opus":
		return "Opus"
	case c == "vorbis":
		return "Vorbis"
	case slices.Contains([]string{"flac", "dts", "eac3", "ac3", "aac", "mp3", "mp2"}, c):
		return strings.ToUpper(c)
	case strings.HasPrefix(c, "pcm_"), strings.HasPrefix(c, "adpcm_"):
		return "PCM"
	case c == "wmav1", c == "wmav2", c == "wmapro":
		return "WMA"
	default:
		return c
	}
}

// media is the value of a token about what's in the file.
func media(key, filter string, f File) string {
	if f.Media == nil {
		return ""
	}
	// A commentary doesn't say what the film sounds like. Sonarr and Radarr
	// count it.
	tracks := slices.DeleteFunc(slices.Clone(f.Media.Audio), func(a probe.Audio) bool { return a.Comment })
	if len(tracks) == 0 {
		tracks = f.Media.Audio
	}
	var audio, subs []string
	for _, a := range tracks {
		audio = append(audio, a.Language)
	}
	for _, s := range f.Media.Subtitles {
		subs = append(subs, s.Language)
	}
	first := probe.Audio{}
	if len(tracks) > 0 {
		first = tracks[max(0, slices.IndexFunc(tracks, func(a probe.Audio) bool { return a.Default }))]
	}
	v := f.Media.Video
	video := videoCodec(v, cmp.Or(f.Release, f.Current))
	switch strings.TrimPrefix(key, "mediainfo") {
	case "video", "videocodec":
		return video
	case "videobitdepth":
		if v == nil {
			return ""
		}
		return strconv.Itoa(cmp.Or(v.BitDepth, 8))
	case "videodynamicrange":
		if v != nil && v.HDR != "" {
			return "HDR"
		}
	case "videodynamicrangetype", "hdrtype":
		if v != nil {
			return string(v.HDR)
		}
	case "audio", "audiocodec":
		return audioCodec(first)
	case "audiochannels":
		return first.Channels
	case "audiolanguages":
		return languages(audio, filter, true)
	case "audiolanguagesall":
		return languages(audio, filter, false)
	case "subtitlelanguages", "subtitlelanguagesall":
		return languages(subs, filter, false)
	case "simple":
		return video + " " + audioCodec(first)
	case "full":
		return video + " " + audioCodec(first) + languages(audio, filter, true) + " " + languages(subs, filter, false)
	}
	return ""
}

// bibliographic are the ISO 639-2 codes that a file may have in place of the
// ones the language has elsewhere.
var bibliographic = map[string]string{
	"alb": "sqi", "arm": "hye", "baq": "eus", "bur": "mya", "chi": "zho", "cze": "ces", "dut": "nld", "fre": "fra", "geo": "kat", "ger": "deu", "gre": "ell", "gsw": "deu",
	"ice": "isl", "mac": "mkd", "mao": "mri", "may": "msa", "per": "fas", "rum": "ron", "slo": "slk", "tib": "bod", "wel": "cym",
}

// languages lists languages as [JA+EN]. filter is JA+EN to have only these,
// with a + at the end for "and others", or -EN to leave some out.
func languages(codes []string, filter string, notOnlyEnglish bool) string {
	var all []string
	for _, c := range codes {
		c, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(c)), "-")
		if c == "" || c == "und" {
			continue
		}
		c = cmp.Or(bibliographic[c], c)
		if b, err := language.ParseBase(c); err == nil {
			c = b.String()
		}
		if c = strings.ToUpper(c); !slices.Contains(all, c) {
			all = append(all, c)
		}
	}
	shown := all
	filter = strings.ToUpper(filter)
	if out, ok := strings.CutPrefix(filter, "-"); ok {
		left := strings.Split(out, "-")
		shown = slices.DeleteFunc(slices.Clone(all), func(c string) bool { return slices.Contains(left, c) })
	} else if filter != "" {
		shown = nil
		for c := range strings.SplitSeq(filter, "+") {
			if slices.Contains(all, c) {
				shown = append(shown, c)
			}
		}
		if strings.HasSuffix(filter, "+") && len(shown) != len(all) {
			shown = append(shown, "--")
		}
	}
	if len(shown) == 0 || notOnlyEnglish && len(shown) == 1 && shown[0] == "EN" {
		return ""
	}
	return "[" + strings.Join(shown, "+") + "]"
}
