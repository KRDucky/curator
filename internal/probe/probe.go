// Package probe reads what a media file really holds, with ffprobe.
package probe

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// HDR is a kind of high dynamic range; "" is none. The names are those of
// Sonarr's naming token for it.
type HDR string

// The kinds. Dolby Vision names the layer other players see.
const (
	PQ              HDR = "PQ" // HDR10's curve without its metadata
	HDR10           HDR = "HDR10"
	HDR10Plus       HDR = "HDR10Plus"
	HLG             HDR = "HLG"
	DolbyVision     HDR = "DV" // nothing for other players
	DVwithHDR10     HDR = "DV HDR10"
	DVwithHDR10Plus HDR = "DV HDR10Plus"
	DVwithHLG       HDR = "DV HLG"
	DVwithSDR       HDR = "DV SDR"
)

// Info is what a file holds.
type Info struct {
	Container string        `json:"container"` // ffprobe's name: "matroska,webm"
	Duration  time.Duration `json:"duration"`  // 0 is unknown
	Video     *Video        `json:"video"`     // nil: the file has no video
	Audio     []Audio       `json:"audio"`
	Subtitles []Subtitle    `json:"subtitles"`
}

// Video is the main video stream.
type Video struct {
	Codec      string `json:"codec"` // ffprobe's name: "av1", "hevc"
	Profile    string `json:"profile"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	BitDepth   int    `json:"bitDepth"` // 0 is unknown
	HDR        HDR    `json:"hdr"`
	DVProfile  int    `json:"dvProfile"` // Dolby Vision's; 0 is none
	Interlaced bool   `json:"interlaced"`
	FrameRate  string `json:"frameRate"` // a fraction: "24000/1001"
}

// Audio is an audio track.
type Audio struct {
	Codec    string `json:"codec"`    // ffprobe's name: "eac3"
	Profile  string `json:"profile"`  // "DTS-HD MA"; says whether it has Atmos
	Channels string `json:"channels"` // "5.1"; "" is unknown
	Language string `json:"language"` // as the file has it: "jpn"; "" is unknown
	Title    string `json:"title"`
	Default  bool   `json:"default"`
	Comment  bool   `json:"comment"` // a commentary
}

// Subtitle is a subtitle track.
type Subtitle struct {
	Codec    string `json:"codec"`
	Language string `json:"language"`
	Title    string `json:"title"`
	Default  bool   `json:"default"`
	Forced   bool   `json:"forced"`
	Impaired bool   `json:"impaired"` // for the deaf and hard of hearing
}

const (
	defaultTimeout = time.Minute
	maxOutput      = 8 << 20
	maxText        = 200 // of a text taken from a file
	// formats are ffprobe's names of what holds video. Nothing else is read,
	// whatever a file's name says: a playlist (DASH, concat, HLS) leads to
	// other files, anywhere on the system.
	formats = "matroska,webm,mov,mp4,avi,asf,mpegts,mpeg,mpegvideo,h264,hevc,m4v,vc1,ogg,flv,rm,wtv,mxf,nut,dv"
)

// Error says why a file couldn't be read; any other error isn't about the
// file. Broken means it's the file's fault, so that trying again is no use
// while the file stays as it is.
type Error struct {
	Reason string
	Broken bool
}

func (e *Error) Error() string { return e.Reason }

// Prober runs ffprobe.
type Prober struct {
	Command string        // "" is ffprobe from the PATH
	Timeout time.Duration // for a file; 0 is a minute
}

// File reads a file. The caller has made sure that the path is a regular file
// Curator may read.
func (p Prober) File(ctx context.Context, path string) (Info, error) {
	if !filepath.IsAbs(path) {
		return Info{}, fmt.Errorf("probe: %q isn't an absolute path", path)
	}
	inner, cancel := context.WithTimeout(ctx, cmp.Or(p.Timeout, defaultTimeout))
	defer cancel()
	raw, err := p.run(inner, path, "-show_format", "-show_streams")
	if err == nil {
		var info Info
		var ask int
		if info, ask, err = read(raw); err == nil && ask >= 0 {
			// Whether it's HDR10 or HDR10+ is in the pictures.
			raw, err = p.run(inner, path, "-select_streams", strconv.Itoa(ask), "-read_intervals", "%+#1", "-show_frames", "-show_entries", "frame=side_data_list")
			if err == nil {
				err = info.Video.frames(raw)
			}
		}
		if err == nil {
			return info, nil
		}
	}
	if ctx.Err() != nil { // Curator is stopping
		return Info{}, ctx.Err()
	}
	if inner.Err() != nil {
		return Info{}, &Error{Reason: "ffprobe didn't finish in time; the disk may be slow, or the file damaged"}
	}
	return Info{}, err
}

// limited keeps the first bytes written to it, and fails after them if strict.
type limited struct {
	buf    bytes.Buffer // not embedded: its ReadFrom would go past the limit
	max    int
	strict bool
	over   bool // more came than fits
}

var errTooLong = errors.New("too much output")

func (l *limited) Write(b []byte) (int, error) {
	if room := l.max - l.buf.Len(); len(b) > room {
		l.over = true
		if l.strict {
			return 0, errTooLong
		}
		l.buf.Write(b[:room])
		return len(b), nil
	}
	return l.buf.Write(b)
}

// run asks ffprobe about a file. It may open only files, not the network, and
// read only formats that don't lead to other files.
func (p Prober) run(ctx context.Context, path string, args ...string) ([]byte, error) {
	args = append([]string{"-v", "error", "-protocol_whitelist", "file", "-format_whitelist", formats, "-print_format", "json"}, args...)
	cmd := exec.CommandContext(ctx, cmp.Or(p.Command, "ffprobe"), append(args, "--", "file:"+path)...)
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = []string{"LC_ALL=C.UTF-8"}
	out, said := limited{max: maxOutput, strict: true}, limited{max: 16 << 10}
	cmd.Stdout, cmd.Stderr = &out, &said
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case out.over: // ffprobe ends in different ways then
		return nil, &Error{Reason: "ffprobe said more about the file than Curator reads", Broken: true}
	case err == nil:
		return out.buf.Bytes(), nil
	case errors.As(err, &exit) && exit.Exited():
		return nil, refusal(said.buf.String(), path)
	case errors.As(err, &exit):
		return nil, &Error{Reason: "ffprobe was stopped by the system (" + exit.String() + "); it may have run out of memory"}
	}
	return nil, fmt.Errorf("ffprobe couldn't be started: %w; Curator's image has it, so check for a changed image or PATH", err)
}

// refusal turns what ffprobe said into a reason. The last word on the file
// itself counts; the rest are details of a format it tried.
func refusal(said, path string) *Error {
	why := ""
	for line := range strings.Lines(said) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "file:"+path+": "); ok {
			why = rest
		}
	}
	switch {
	case strings.Contains(said, "not on whitelist"):
		return &Error{Reason: "it isn't a kind of file that holds video, whatever its name says; it may be a playlist or only sound", Broken: true}
	case strings.Contains(why, "Invalid data"), strings.Contains(why, "End of file"):
		return &Error{Reason: "ffprobe can't read it as a media file; it may be damaged, incomplete or something else", Broken: true}
	case strings.Contains(why, "Permission denied"):
		return &Error{Reason: "Curator isn't allowed to read the file; check its permissions and PUID/PGID"}
	case strings.Contains(why, "No such file"):
		return &Error{Reason: "the file isn't there any more"}
	case why == "":
		return &Error{Reason: "ffprobe failed without saying why"}
	}
	return &Error{Reason: "ffprobe can't read it: " + text(why)}
}

// text makes a text from a file fit to store and show.
func text(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "")))
	if r := []rune(s); len(r) > maxText {
		s = string(r[:maxText])
	}
	return s
}

type sideData struct {
	Type       string `json:"side_data_type"`
	DVProfile  int    `json:"dv_profile"`
	Compatible int    `json:"dv_bl_signal_compatibility_id"`
}

type stream struct {
	Index         int
	Type          string `json:"codec_type"`
	Codec         string `json:"codec_name"`
	Profile       string
	Width, Height int
	PixFmt        string `json:"pix_fmt"`
	RawBits       string `json:"bits_per_raw_sample"`
	Transfer      string `json:"color_transfer"`
	FieldOrder    string `json:"field_order"`
	FrameRate     string `json:"avg_frame_rate"`
	Channels      int
	Layout        string `json:"channel_layout"`
	Duration      string
	Disposition   map[string]int
	Tags          map[string]string
	SideData      []sideData `json:"side_data_list"`
}

// tag finds a tag in any capitals; name itself, in lower case, comes first.
func (s stream) tag(name string) string {
	found := ""
	for k := range s.Tags {
		if strings.EqualFold(k, name) && (found == "" || k == name || found != name && k < found) {
			found = k
		}
	}
	if found == "" {
		return ""
	}
	return text(s.Tags[found])
}

func (s stream) language() string {
	l := strings.ToLower(s.tag("language"))
	if l == "und" || l == "unk" {
		return ""
	}
	return l
}

// read makes an Info of ffprobe's answer. ask is the stream whose first
// picture has to be looked at for the kind of HDR, or -1.
func read(raw []byte) (info Info, ask int, err error) {
	var a struct {
		Format struct {
			Name     string `json:"format_name"`
			Duration string
		}
		Streams []stream
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return Info{}, -1, &Error{Reason: "ffprobe's answer can't be read; a different ffprobe than the image's may be in use"}
	}
	info = Info{Container: text(a.Format.Name), Duration: seconds(a.Format.Duration)}
	ask = -1
	chosen := false // the main video is the first default one, else the first
	for _, s := range a.Streams {
		if info.Duration == 0 {
			info.Duration = seconds(s.Duration)
		}
		switch s.Type {
		case "video":
			// Cover art and thumbnails are video streams too.
			if s.Disposition["attached_pic"]+s.Disposition["timed_thumbnails"]+s.Disposition["still_image"] > 0 {
				continue
			}
			isDefault := s.Disposition["default"] > 0
			if info.Video != nil && (chosen || !isDefault) {
				continue
			}
			chosen = isDefault
			v := &Video{Codec: text(s.Codec), Profile: text(s.Profile), Width: s.Width, Height: s.Height, BitDepth: s.bits(),
				Interlaced: slices.Contains([]string{"tt", "bb", "tb", "bt"}, s.FieldOrder), FrameRate: text(s.FrameRate)}
			info.Video, ask = v, -1
			if v.dynamics(s); v.HDR == PQ || v.HDR == HDR10 || v.HDR == DVwithHDR10 {
				ask = s.Index
			}
		case "audio":
			info.Audio = append(info.Audio, Audio{Codec: text(s.Codec), Profile: text(s.Profile), Channels: s.channels(), Language: s.language(), Title: s.tag("title"),
				Default: s.Disposition["default"] > 0, Comment: s.Disposition["comment"] > 0})
		case "subtitle":
			info.Subtitles = append(info.Subtitles, Subtitle{Codec: text(s.Codec), Language: s.language(), Title: s.tag("title"),
				Default: s.Disposition["default"] > 0, Forced: s.Disposition["forced"] > 0, Impaired: s.Disposition["hearing_impaired"] > 0})
		}
	}
	return info, ask, nil
}

func seconds(s string) time.Duration {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || !(f > 0 && f < 1e7) {
		return 0
	}
	return time.Duration(f * float64(time.Second)).Round(time.Millisecond)
}

// deepPixels finds the bits in a pixel format's name: of one value, or 48 and
// 64 of three and four.
var deepPixels = regexp.MustCompile(`(48|64|9|10|12|14|16)(le|be)$`)

// bits is the bit depth of a video's pictures.
func (s stream) bits() int {
	if n, err := strconv.Atoi(s.RawBits); err == nil && n > 0 {
		return n
	}
	if m := deepPixels.FindStringSubmatch(s.PixFmt); m != nil {
		n, _ := strconv.Atoi(m[1])
		return min(n, 16)
	}
	if s.PixFmt == "" {
		return 0
	}
	return 8
}

// layouts are ffmpeg's names of channel layouts that aren't numbers.
var layouts = map[string]string{"mono": "1.0", "stereo": "2.0", "downmix": "2.0", "quad": "4.0", "hexagonal": "6.0", "octagonal": "8.0"}

var numbered = regexp.MustCompile(`^\d{1,2}\.\d(\.\d)?`)

func (s stream) channels() string {
	name, _, _ := strings.Cut(s.Layout, "(") // "5.1(side)"
	if l := layouts[name]; l != "" {
		return l
	}
	if l := numbered.FindString(name); l != "" {
		return l
	}
	switch s.Channels {
	case 0:
		return ""
	case 6:
		return "5.1"
	case 7:
		return "6.1"
	case 8:
		return "7.1"
	}
	return strconv.Itoa(s.Channels) + ".0"
}

// dynamics works out the kind of HDR from the stream. PQ and DVwithHDR10 may
// be more than that, which only the pictures say.
func (v *Video) dynamics(s stream) {
	switch s.Transfer {
	case "smpte2084":
		v.HDR = PQ
	case "arib-std-b67":
		v.HDR = HLG
	}
	for _, d := range s.SideData {
		if d.DVProfile == 0 {
			continue
		}
		v.DVProfile = d.DVProfile
		switch d.Compatible {
		case 1, 6: // 6 is a Blu-ray's profile 7
			v.HDR = DVwithHDR10
		case 2:
			v.HDR = DVwithSDR
		case 4:
			v.HDR = DVwithHLG
		default:
			v.HDR = DolbyVision
		}
	}
	v.metadata(s.SideData)
}

// metadata makes PQ what its metadata says it is.
func (v *Video) metadata(all []sideData) {
	for _, d := range all {
		switch {
		case strings.Contains(d.Type, "SMPTE2094-40"): // HDR10+
			switch v.HDR {
			case PQ, HDR10:
				v.HDR = HDR10Plus
			case DVwithHDR10:
				v.HDR = DVwithHDR10Plus
			}
		case v.HDR == PQ && (d.Type == "Mastering display metadata" || d.Type == "Content light level metadata"):
			v.HDR = HDR10
		}
	}
}

// frames completes the kind of HDR with what ffprobe says of a picture.
func (v *Video) frames(raw []byte) error {
	var a struct {
		Frames []struct {
			SideData []sideData `json:"side_data_list"`
		}
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return &Error{Reason: "ffprobe's answer about the pictures can't be read"}
	}
	for _, f := range a.Frames {
		v.metadata(f.SideData)
	}
	return nil
}
