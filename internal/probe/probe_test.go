package probe

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func sample(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The samples are answers of the image's ffprobe about synthetic files.
func TestReadsRealAnswers(t *testing.T) {
	info, ask, err := read(sample(t, "av1.mkv.json"))
	want := Info{Container: "matroska,webm", Duration: 2023 * time.Millisecond,
		Video:     &Video{Codec: "av1", Profile: "Main", Width: 640, Height: 360, BitDepth: 10, FrameRate: "24000/1001"},
		Audio:     []Audio{{Codec: "opus", Channels: "5.1", Language: "jpn"}, {Codec: "aac", Profile: "LC", Channels: "2.0", Language: "eng", Title: "Commentary", Comment: true}},
		Subtitles: []Subtitle{{Codec: "subrip", Language: "ger", Forced: true}}}
	if err != nil || ask != -1 || !reflect.DeepEqual(info, want) {
		t.Errorf("%+v %+v %d %v", info, info.Video, ask, err)
	}
	info, ask, _ = read(sample(t, "hdr10.mkv.json"))
	if ask != 0 || info.Video.Codec != "hevc" || info.Video.BitDepth != 10 || info.Audio[0].Codec != "eac3" || info.Audio[0].Channels != "5.1" {
		t.Errorf("%+v %+v %d", info, info.Video, ask)
	}
	if err := info.Video.frames(sample(t, "hdr10.frame.json")); err != nil || info.Video.HDR != HDR10 {
		t.Error(info.Video.HDR, err)
	}
	if info, ask, _ = read(sample(t, "hlg.mp4.json")); info.Video.HDR != HLG || ask != -1 {
		t.Error(info.Video.HDR, ask)
	}
	if info, _, _ = read(sample(t, "h264.mkv.json")); info.Video.HDR != "" || info.Video.BitDepth != 8 || info.Audio[0].Codec != "truehd" {
		t.Errorf("%+v %+v", info, info.Video)
	}
	if info, _, _ = read(sample(t, "cover.mp4.json")); info.Video == nil || info.Video.Codec != "h264" {
		t.Errorf("cover art taken for the video: %+v", info.Video)
	}
	if info, _, err = read(sample(t, "only.mka.json")); info.Video != nil || len(info.Audio) != 1 || err != nil {
		t.Errorf("%+v %v", info, err)
	}
}

func TestMainVideoIsTheDefaultOne(t *testing.T) {
	info, _, _ := read([]byte(`{"streams":[{"codec_type":"video","codec_name":"mjpeg","disposition":{"attached_pic":1,"default":1}},{"codec_type":"video","codec_name":"vp9"},
		{"codec_type":"video","codec_name":"hevc","disposition":{"default":1}},{"codec_type":"video","codec_name":"av1","disposition":{"default":1}}]}`))
	if info.Video == nil || info.Video.Codec != "hevc" {
		t.Errorf("%+v", info.Video)
	}
}

func TestKindsOfHDR(t *testing.T) {
	const master, light, plus = `{"side_data_type":"Mastering display metadata"}`, `{"side_data_type":"Content light level metadata"}`, `{"side_data_type":"HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"}`
	dv := func(profile, compatible string) string {
		return `{"side_data_type":"DOVI configuration record","dv_profile":` + profile + `,"dv_bl_signal_compatibility_id":` + compatible + `}`
	}
	for _, c := range []struct {
		transfer, stream, frame string
		want                    HDR
		profile                 int
	}{
		{"bt709", "", "", "", 0}, {"bt2020-10", "", "", "", 0}, {"bt709", master, "", "", 0},
		{"smpte2084", "", "", PQ, 0}, {"smpte2084", master, "", HDR10, 0}, {"smpte2084", "", light, HDR10, 0},
		{"smpte2084", "", plus, HDR10Plus, 0}, {"smpte2084", master, master + "," + plus, HDR10Plus, 0}, {"arib-std-b67", "", plus, HLG, 0},
		{"", dv("5", "0"), "", DolbyVision, 5}, {"smpte2084", dv("7", "6"), "", DVwithHDR10, 7}, {"smpte2084", dv("8", "1"), master, DVwithHDR10, 8},
		{"smpte2084", dv("8", "1"), plus, DVwithHDR10Plus, 8}, {"arib-std-b67", dv("8", "4"), "", DVwithHLG, 8}, {"bt709", dv("8", "2"), "", DVwithSDR, 8},
	} {
		info, ask, err := read([]byte(`{"streams":[{"index":3,"codec_type":"video","color_transfer":"` + c.transfer + `","side_data_list":[` + c.stream + `]}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if ask == 3 {
			err = info.Video.frames([]byte(`{"frames":[{"side_data_list":[` + c.frame + `]}]}`))
		}
		if err != nil || info.Video.HDR != c.want || info.Video.DVProfile != c.profile {
			t.Errorf("%+v: %q %d %v", c, info.Video.HDR, info.Video.DVProfile, err)
		}
	}
}

func TestChannelsAndBits(t *testing.T) {
	for _, c := range []struct {
		n            int
		layout, want string
	}{{6, "5.1(side)", "5.1"}, {8, "7.1", "7.1"}, {1, "mono", "1.0"}, {2, "stereo", "2.0"}, {12, "7.1.4", "7.1.4"}, {6, "", "5.1"}, {8, "", "7.1"}, {3, "", "3.0"}, {4, "quad", "4.0"}, {0, "", ""}, {6, "6 channels (FL+FR)", "5.1"}} {
		if got := (stream{Channels: c.n, Layout: c.layout}).channels(); got != c.want {
			t.Errorf("%d %q: %q, want %q", c.n, c.layout, got, c.want)
		}
	}
	for f, want := range map[string]int{"yuv420p": 8, "yuv420p10le": 10, "p010le": 10, "yuv422p12be": 12, "nv12": 8, "": 0} {
		if got := (stream{PixFmt: f}).bits(); got != want {
			t.Errorf("%q: %d", f, got)
		}
	}
}

func TestTextFromAFileIsCleaned(t *testing.T) {
	info, _, err := read([]byte(`{"streams":[{"codec_type":"audio","tags":{"TITLE":"a\u0000\u001b[31m\n` + strings.Repeat("é", 900) + `","Language":"UND"}}]}`))
	if a := info.Audio[0]; err != nil || strings.ContainsAny(a.Title, "\x00\x1b\n") || len([]rune(a.Title)) > maxText || a.Language != "" {
		t.Errorf("%+v %v", a, err)
	}
}

func fake(t *testing.T, script string) Prober {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ffprobe")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Prober{Command: p}
}

func TestFailuresSayWhy(t *testing.T) {
	for _, c := range []struct {
		script, reason string
		broken         bool
	}{
		{`for f; do :; done; echo "$f: Invalid data found when processing input" >&2; exit 1`, "damaged", true},
		{`for f; do :; done; echo "$f: Permission denied" >&2; exit 1`, "PUID", false},
		{`for f; do :; done; echo "$f: No such file or directory" >&2; exit 1`, "isn't there", false},
		{`for f; do :; done; echo "$f: Input/output error" >&2; exit 1`, "Input/output error", false},
		{`echo "[dash @ 0x1] Format not on whitelist 'avi'" >&2; for f; do :; done; echo "$f: Invalid argument" >&2; exit 1`, "kind of file", true},
		{`exit 1`, "without saying why", false},
		{`kill -9 $$`, "stopped by the system", false},
		{`echo nonsense`, "can't be read", false},
		{`exec head -c 9000000 /dev/zero`, "more about the file", true},
	} {
		_, err := fake(t, c.script).File(t.Context(), "/data/it's %d; $(x).mkv")
		var e *Error
		if !errors.As(err, &e) || !strings.Contains(e.Reason, c.reason) || e.Broken != c.broken {
			t.Errorf("%s: %v", c.script, err)
		}
	}
	if _, err := (Prober{Command: "/none/ffprobe"}).File(t.Context(), "/x"); err == nil || !strings.Contains(err.Error(), "couldn't be started") {
		t.Error(err)
	}
	if _, err := (Prober{}).File(t.Context(), "-i"); err == nil {
		t.Error("a relative path was taken")
	}
}

func TestSlowProbeIsStopped(t *testing.T) {
	p := fake(t, "exec sleep 60")
	p.Timeout = 50 * time.Millisecond
	start := time.Now()
	if _, err := p.File(t.Context(), "/x"); err == nil || !strings.Contains(err.Error(), "in time") || time.Since(start) > 5*time.Second {
		t.Error(err, time.Since(start))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.File(ctx, "/x"); !errors.Is(err, context.Canceled) {
		t.Error("stopping Curator isn't a failure of the file:", err)
	}
}

func TestArguments(t *testing.T) {
	log := filepath.Join(t.TempDir(), "args")
	_, _ = fake(t, `printf '%s\n' "$@" > `+log+`; echo '{}'`).File(t.Context(), "/data/-i $(x).mkv")
	raw, _ := os.ReadFile(log)
	if !strings.HasSuffix(string(raw), "\n--\nfile:/data/-i $(x).mkv\n") || !strings.Contains(string(raw), "-protocol_whitelist\nfile\n") || !strings.Contains(string(raw), "-format_whitelist\nmatroska,") {
		t.Errorf("%s", raw)
	}
}

// TestLiveProbe reads files made by CURATOR_TEST_PROBE's make.sh with the
// ffprobe of the image.
func TestLiveProbe(t *testing.T) {
	dir := os.Getenv("CURATOR_TEST_PROBE")
	if dir == "" {
		t.Skip("CURATOR_TEST_PROBE isn't set")
	}
	for name, want := range map[string]HDR{"av1.mkv": "", "hdr10.mkv": HDR10, "hlg.mp4": HLG, "-odd %d name.mkv": ""} {
		info, err := Prober{}.File(t.Context(), filepath.Join(dir, name))
		if err != nil || info.Video == nil || info.Video.HDR != want {
			t.Errorf("%s: %+v %v", name, info.Video, err)
		}
		raw, _ := json.Marshal(info)
		t.Logf("%s %s", name, raw)
	}
	for _, name := range []string{"bad.mkv", "list.mkv"} {
		var e *Error
		if _, err := (Prober{}).File(t.Context(), filepath.Join(dir, name)); !errors.As(err, &e) || !e.Broken {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A playlist with a video's name mustn't lead ffprobe to another file. DASH
// and concat are recognised by what is in the file.
func TestLivePlaylistsOpenNothing(t *testing.T) {
	media := os.Getenv("CURATOR_TEST_PROBE")
	if media == "" {
		t.Skip("CURATOR_TEST_PROBE isn't set")
	}
	outside, dir := filepath.Join(media, "h264.mkv"), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link.mkv")); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"dash.mkv":   `<?xml version="1.0"?><MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" mediaPresentationDuration="PT1S" minBufferTime="PT1S" profiles="urn:mpeg:dash:profile:isoff-on-demand:2011"><Period duration="PT1S"><AdaptationSet mimeType="video/mp4"><Representation id="1" bandwidth="1000" codecs="hvc1"><BaseURL>file:` + filepath.Join(media, "hlg.mp4") + `</BaseURL><SegmentBase/></Representation></AdaptationSet></Period></MPD>`,
		"concat.mp4": "ffconcat version 1.0\nfile 'link.mkv'\n",
		"hls.ts":     "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nfile:" + outside + "\n#EXT-X-ENDLIST\n",
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		info, err := Prober{}.File(t.Context(), p)
		var e *Error
		if !errors.As(err, &e) || !e.Broken || info.Video != nil {
			t.Errorf("%s: %+v %v", name, info, err)
		}
	}
}

// Every kind of file Curator takes for a video can be read.
func TestLiveKindsOfFile(t *testing.T) {
	dir := os.Getenv("CURATOR_TEST_PROBE")
	if dir == "" {
		t.Skip("CURATOR_TEST_PROBE isn't set")
	}
	kinds, err := filepath.Glob(filepath.Join(dir, "kinds", "*"))
	if err != nil || len(kinds) == 0 {
		t.Skip("no kinds folder")
	}
	for _, p := range kinds {
		if info, err := (Prober{}).File(t.Context(), p); err != nil || info.Video == nil {
			t.Errorf("%s: %+v %v", p, info, err)
		}
	}
}

// Go walks a map in a random order.
func TestTagsThatDifferOnlyInCase(t *testing.T) {
	for range 50 {
		s := stream{Tags: map[string]string{"LANGUAGE": "ger", "language": "eng", "Language": "fre"}}
		if got := s.language(); got != "eng" {
			t.Fatal(got)
		}
		delete(s.Tags, "language")
		if got := s.language(); got != "ger" {
			t.Fatal(got)
		}
	}
}

func TestBitsOfDeepColour(t *testing.T) {
	for format, want := range map[string]int{"rgb48le": 16, "bgra64be": 16, "gbrp16le": 16, "yuv420p10le": 10, "p010le": 10, "yuv420p": 8, "": 0} {
		if got := (stream{PixFmt: format}).bits(); got != want {
			t.Errorf("%q: %d bits, want %d", format, got, want)
		}
	}
}

// Dolby Vision doesn't hide what the stream says about HDR10+.
func TestStreamWithDolbyVisionAndHDR10Plus(t *testing.T) {
	plus, vision := sideData{Type: "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"}, sideData{DVProfile: 8, Compatible: 1}
	for _, all := range [][]sideData{{plus, vision}, {vision, plus}} {
		var v Video
		if v.dynamics(stream{Transfer: "smpte2084", SideData: all}); v.HDR != DVwithHDR10Plus {
			t.Errorf("%+v is %q", all, v.HDR)
		}
	}
}
