package recommend

import (
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/metadata"
)

var questions = []Question{
	{ID: "audio", Text: "Which audio?", Libraries: []metadata.Library{metadata.LibraryAnime}, Choices: []Choice{{ID: "dual", Text: "Dual audio"}, {ID: "sub", Text: "Subbed"}}},
	{ID: "avoid", Text: "Anything to avoid?", Multiple: true, Choices: []Choice{{ID: "av1", Text: "AV1"}, {ID: "x265", Text: "x265"}}},
}

func TestPreferencesValidate(t *testing.T) {
	good := Preferences{Library: metadata.LibraryAnime, Answers: map[string][]string{"audio": {"dual"}, "avoid": {"av1", "x265"}}}
	if err := good.Validate(questions); err != nil {
		t.Fatal(err)
	}
	if err := (Preferences{Library: metadata.LibraryTV}).Validate(questions); err != nil {
		t.Errorf("unanswered questions are fine: %v", err)
	}
	for want, p := range map[string]Preferences{
		"library":         {Library: "x"},
		"guide":           {Library: metadata.LibraryAnime, Guide: customformat.User},
		"no question":     {Library: metadata.LibraryAnime, Answers: map[string][]string{"x": {"y"}}},
		"no choice":       {Library: metadata.LibraryAnime, Answers: map[string][]string{"audio": {"y"}}},
		"one answer":      {Library: metadata.LibraryAnime, Answers: map[string][]string{"audio": {"dual", "sub"}}},
		"twice":           {Library: metadata.LibraryAnime, Answers: map[string][]string{"avoid": {"av1", "av1"}}},
		"isn't asked for": {Library: metadata.LibraryTV, Answers: map[string][]string{"audio": {"dual"}}},
	} {
		if err := p.Validate(questions); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: got %v, want an error mentioning %q", p, err, want)
		}
	}
}
