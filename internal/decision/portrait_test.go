package decision

import (
	"testing"

	"github.com/KRDucky/curator/internal/parser/quality"
)

// A video filmed upright is as sharp as the same one on its side.
func TestProbedPortraitVideo(t *testing.T) {
	web, _ := quality.ByKey("webdl-1080p")
	if web.Resolution != 1080 {
		t.Fatal(web)
	}
	for _, c := range [][3]int{{1080, 1920, 1080}, {1920, 1080, 1080}, {720, 1280, 720}, {2160, 3840, 2160}, {1440, 1080, 1080}, {3840, 1600, 2160}} {
		if got := probed(web, Probe{Width: c[0], Height: c[1]}); got.Resolution != c[2] {
			t.Errorf("%dx%d: %s", c[0], c[1], got.Name())
		}
	}
}
