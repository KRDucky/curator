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

func TestRetryTemporaryMatchFailure(t *testing.T) {
	for _, failures := range []int{0, 1, 3, 9} {
		calls := 0
		result, err := run(func() (string, error) {
			calls++
			if calls <= failures {
				return "", ErrTimeout
			}
			return "complete", nil
		})
		if calls != min(failures+1, 4) || (err != nil) != (failures >= 4) || (result == "complete") != (failures < 4) {
			t.Fatalf("%d failures: %d calls, %q, %v", failures, calls, result, err)
		}
	}
}

func TestReplacementAfterLateTimeout(t *testing.T) {
	// The first match succeeds, the second hits the backtracking limit.
	re := C(`X|(a+)+$`)
	input := "X" + strings.Repeat("a", 50) + "!"
	for _, replacement := range []string{"", "$1"} {
		if got := re.Replace(input, replacement); got != input {
			t.Errorf("after timeout got %q", got)
		}
	}
	calls := 0
	if got := re.ReplaceFunc(input, func(*Match) string { calls++; return "" }); got != input || calls != 0 {
		t.Errorf("got %q and %d callbacks", got, calls)
	}
}

func TestReplacementBoundaries(t *testing.T) {
	if got := C(`(?<name>日)`).Replace("日\x00日", "[${name}]\x01"); got != "[日]\x01\x00[日]\x01" {
		t.Fatal(got)
	}
	if got := C(`(a)?b`).Replace("bbb", "$1"); got != "" {
		t.Fatal(got)
	}
	if got := C(`(?=日)`).Replace("日à日", "!"); got != "!日à!日" {
		t.Fatal(got)
	}
}
