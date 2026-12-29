package search

import (
	"strings"
	"testing"
)

func TestTakenSaysWhatIsUp(t *testing.T) {
	for state, want := range map[DownloadState]string{Downloading: "R is on its way already", Unclear: "R may be on its way", Blocked: "needs you: why"} {
		if got := (&Taken{Download{ReleaseName: "R", State: state, Reason: "why"}}).Error(); !strings.Contains(got, want) {
			t.Errorf("%s: %q", state, got)
		}
	}
}
