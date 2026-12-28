package recommend

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser"
)

func foreign(origin customformat.Origin) customformat.Format {
	return customformat.Format{ID: uuid.New(), Origin: origin, GuideID: "foreign-identity", App: customformat.Radarr,
		Definition: customformat.Definition{Name: "Other format", FormerIDs: []string{"old"}, Raw: json.RawMessage(`{"trash_id":"not-imported","trash_scores":{"default":9999}}`),
			Conditions: []customformat.Condition{{Name: "release title", Type: customformat.TypeReleaseTitle, Pattern: "DUAL", Required: true},
				{Name: "not the wrong group", Type: customformat.TypeReleaseGroup, Pattern: "BAD", Negate: true, Required: true}}}}
}

func TestConversionBothDirectionsKeepsGuideAndScoreSeparate(t *testing.T) {
	for _, origin := range customformat.Guides {
		t.Run(string(origin), func(t *testing.T) {
			source := foreign(origin)
			other := customformat.Dictionarry
			if other == origin {
				other = customformat.TRaSH
			}
			value := 42
			before := jsonText(source)
			out, err := ConvertFormat(ConversionInput{Source: source, TargetGuide: other, Score: &value})
			if err != nil || len(out.Conflicts) != 0 {
				t.Fatalf("%+v %v", out, err)
			}
			if out.Format.Origin != customformat.User || out.Format.GuideID != "" || out.Format.ID != uuid.Nil || out.Format.Edits != nil ||
				out.Source.GuideID != source.GuideID || out.TargetGuide != other || out.Score == nil || *out.Score != 42 ||
				strings.Contains(string(out.ArrJSON), "trash_id") || strings.Contains(string(out.ArrJSON), "trash_scores") ||
				len(out.Format.Definition.FormerIDs) != 0 {
				t.Fatalf("guide identity or score leaked: %+v", out)
			}
			from, _ := customformat.ConditionKey(source.Effective().Conditions)
			to, _ := customformat.ConditionKey(out.Format.Effective().Conditions)
			if from != to {
				t.Fatal("changed matching semantics")
			}
			value = 9
			out.Format.Definition.Conditions[0].Pattern = "changed"
			if *out.Score != 42 || jsonText(source) != before {
				t.Fatal("copy shares the user's or source's input")
			}
		})
	}
}

func TestConversionEquivalentTargetAndUserFormatsAreReported(t *testing.T) {
	f := foreign(customformat.Dictionarry)
	existing := foreign(customformat.TRaSH)
	existing.Definition.Name = "Already in TRaSH"
	user := existing
	user.ID, user.Origin, user.GuideID = uuid.New(), customformat.User, ""
	out, err := ConvertFormat(ConversionInput{Source: f, TargetGuide: customformat.TRaSH, Existing: []customformat.Format{existing, user}})
	if err != nil || len(out.Equivalent) != 2 || len(out.Conflicts) == 0 || out.Score != nil {
		t.Fatalf("duplicated equivalent or inferred score: %+v %v", out, err)
	}
}

func TestConversionUnreadableConditionIsRefused(t *testing.T) {
	f := foreign(customformat.Dictionarry)
	f.Definition.Conditions[0] = customformat.Condition{Name: "unknown", Type: customformat.TypeUnsupported, Problem: "unsupported"}
	if _, err := ConvertFormat(ConversionInput{Source: f, TargetGuide: customformat.TRaSH}); err == nil {
		t.Fatal("lossy conversion succeeded")
	}
}

func TestConversionCopiesEffectiveEditsAndEnabledCuratorFix(t *testing.T) {
	fixes := customformat.Fixes()
	fix := fixes[slices.IndexFunc(fixes, func(f customformat.Fix) bool { return f.ID == "full-disc" })]
	f := customformat.Format{ID: uuid.New(), App: customformat.Radarr, Origin: fix.Origin, GuideID: fix.GuideIDs[customformat.Radarr],
		Definition: customformat.Definition{Name: fix.Name, Conditions: []customformat.Condition{{Name: fix.Name, Type: customformat.TypeReleaseTitle, Pattern: fix.Original, Required: true}}}}
	f.Edits = &customformat.Edits{Name: number("My disc rule")}
	for _, off := range []customformat.FixesOff{nil, {fix.ID: true}} {
		out, err := ConvertFormat(ConversionInput{Source: f, TargetGuide: customformat.TRaSH, FixesOff: off})
		if err != nil || !strings.Contains(out.Format.Definition.Name, "My disc rule") {
			t.Fatalf("conversion: %+v %v", out, err)
		}
		for _, name := range []string{"Title.2024.1080p.BluRay.AVC-GRP", "Title.2024.1080p.BluRay.x264-GRP", "Title.2024.PAL.DVD-GRP"} {
			parsed, err := parser.Parse(name, parser.Movies)
			if err != nil {
				t.Fatal(err)
			}
			r := customformat.NewRelease(parsed)
			want := customformat.NewMatcher(f, off).Evaluate(r)
			got := customformat.Evaluate(out.Format, r)
			if want.Outcome != got.Outcome {
				t.Errorf("%s: converted %s, source %s", name, got.Outcome, want.Outcome)
			}
		}
	}
}

func TestConversionCanSupplementTRaSHWithoutMixingGuides(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryMovies)
	current := preview(t, p, in).Profile
	current.ID, current.Revision = uuid.New(), 1
	source := foreign(customformat.Dictionarry)
	out, err := ConvertFormat(ConversionInput{Source: source, TargetGuide: current.Guide, Existing: in.Formats, Score: number(50)})
	if err != nil || len(out.Conflicts) != 0 {
		t.Fatalf("copy: %+v %v", out.Conflicts, err)
	}
	// Mimic the UUID assigned by the later editor save. The profile only uses
	// TRaSH plus this user format, not the Dictionarry origin.
	user := out.Format
	user.ID = uuid.New()
	in.Formats = append(in.Formats, user)
	current.SetScore(user.ID, out.Score)
	in.Current = &current
	r := preview(t, p, in)
	if r.Guide != customformat.TRaSH || r.Profile.MixGuides || r.Profile.ScoreOf(user.ID).Value() != 50 {
		t.Fatalf("converted format missing: %+v", r.Profile)
	}
	for _, f := range r.Formats {
		if f.Origin == customformat.Dictionarry {
			t.Fatal("conversion introduced second guide")
		}
	}
}
