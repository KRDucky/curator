package customformat

import (
	"testing"

	"github.com/KRDucky/curator/internal/parser"
)

func TestReleaseApp(t *testing.T) {
	for kind, want := range map[parser.Kind]App{parser.TV: Sonarr, parser.Anime: Sonarr, parser.Movies: Radarr, parser.AnimeMovies: Radarr} {
		if got := (Release{Parsed: parser.Release{Kind: kind}}).App(); got != want {
			t.Errorf("%s: %s, want %s", kind, got, want)
		}
	}
}

func TestMatchResultValidate(t *testing.T) {
	ok := MatchResult{Name: "F", Outcome: Met, Reason: "r", Conditions: []ConditionResult{{Name: "C", Type: TypeSize, Outcome: NotMet, Reason: "r"}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	noReason := ok
	noReason.Conditions = []ConditionResult{{Name: "C", Type: TypeSize, Outcome: Undecided}}
	noOutcome := ok
	noOutcome.Outcome = ""
	for _, m := range []MatchResult{noReason, noOutcome} {
		if m.Validate() == nil {
			t.Errorf("accepted %+v", m)
		}
	}
}
