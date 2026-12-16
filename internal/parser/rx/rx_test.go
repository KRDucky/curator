package rx

import (
	"strings"
	"testing"
	"time"
)

func TestCapturesAndGroups(t *testing.T) {
	re := I(`^(?<title>.+?)[. ]S(?<season>\d{2})(?:E(?<episode>\d{2}))+`)
	m := re.Match("Show.Name.s01E02E03.720p")
	if m == nil {
		t.Fatal("no match")
	}
	if got := m.Group("title"); got != "Show.Name" {
		t.Errorf("title = %q", got)
	}
	if got := m.Captures("episode"); strings.Join(got, ",") != "02,03" {
		t.Errorf("episode captures = %v", got)
	}
	if got := m.Group("episode"); got != "03" {
		t.Errorf("episode value = %q, want last capture", got)
	}
	if m.Has("missing") || m.Group("missing") != "" {
		t.Error("unknown group should be empty")
	}
}

func TestCaseSensitivity(t *testing.T) {
	if !I(`proper`).IsMatch("Show.PROPER") {
		t.Error("I should ignore case")
	}
	if C(`proper`).IsMatch("Show.PROPER") {
		t.Error("C should respect case")
	}
}

func TestReplaceAndSplit(t *testing.T) {
	if got := I(`(\w+)\.(\w+)`).Replace("a.b c.d", "$2-$1"); got != "b-a d-c" {
		t.Errorf("replace = %q", got)
	}
	if got := I(`[-_. ]+`).Split("Ä.b__c"); strings.Join(got, "|") != "Ä|b|c" {
		t.Errorf("split = %q", got)
	}
}

func TestTimeoutIsNoMatch(t *testing.T) {
	re := I(`^(a+)+$`)
	start := time.Now()
	if re.IsMatch(strings.Repeat("a", 40) + "!") {
		t.Error("pathological input matched")
	}
	if d := time.Since(start); d > 5*(Timeout*RaceSlowdown+2*clockPeriod) {
		t.Errorf("match took %v, want about %v", d, Timeout)
	}
}

func TestSpans(t *testing.T) {
	m := I(`S(?<season>\d{2})(?:E(?<episode>\d{2}))+`).Match("Ä.S01E02E03.x")
	if m == nil {
		t.Fatal("no match")
	}
	if m.Index() != 2 || m.Length() != 9 {
		t.Errorf("match at %d len %d, want 2 len 9", m.Index(), m.Length())
	}
	sp, ok := m.GroupSpan("episode")
	if !ok || sp != (Span{Index: 9, Length: 2}) || sp.End() != 11 {
		t.Errorf("episode span = %+v %v", sp, ok)
	}
	if got := m.CaptureSpans("episode"); len(got) != 2 || got[0] != (Span{Index: 6, Length: 2}) {
		t.Errorf("captures = %+v", got)
	}
	if _, ok := m.GroupSpan("nope"); ok {
		t.Error("unknown group should not have a span")
	}
}
