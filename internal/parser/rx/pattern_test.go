package rx

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The expected results come from a real Sonarr (develop, 5.0.0.3119), which
// ran each pattern as a release title condition on 2026-12-26.
func TestPatternMatchesLikeDotNet(t *testing.T) {
	const (
		plain  = "Show.S01E01.1080p.x264-GRP"
		emoji  = "Show.S01E01.😀-GRP"
		emoji2 = "Show.S01E01.😀😀.a-GRP"
	)
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{`show\.s01`, plain, true},
		{`(?-i)show`, plain, false},
		{`(?<!x)264`, plain, false},
		{`(?<=x)264`, plain, true},
		{`(?<q>1080p)?.*(?(q)GRP|ZZZ)`, plain, true},
		{`[a-z-[aeiou]]{4}`, plain, false},
		{`σ`, "Show.S01E01.ΣΊΣΥΦΟΣ.ς-GRP", true},
		{`\bÏ`, "Show.S01E01.ïLE-GRP", true},
		// .NET counts a character outside the BMP as two.
		{`S01E01\..-GRP`, emoji, false},
		{`S01E01\...-GRP`, emoji, true},
		{`\p{So}`, emoji, false},
		{`\p{Cs}`, emoji, true},
		{`😀`, emoji, true},
		{`\😀`, emoji, true},
		{`[😀]`, emoji, true},
		{`(😀){2}`, emoji2, true},
		{`😀{2}`, emoji2, false},
	} {
		p, err := Compile(tc.pattern)
		if err != nil {
			t.Errorf("%s: %v", tc.pattern, err)
			continue
		}
		text, ok, err := p.Find(tc.name)
		if err != nil || ok != tc.want {
			t.Errorf("%s on %s: %v, %v; want %v", tc.pattern, tc.name, ok, err, tc.want)
		}
		if ok && !utf8.ValidString(text) {
			t.Errorf("%s on %s: invalid UTF-8 %q", tc.pattern, tc.name, text)
		}
		if p.String() != tc.pattern {
			t.Errorf("String() = %q, want %q", p.String(), tc.pattern)
		}
	}
}

func TestPatternFindText(t *testing.T) {
	p, err := Compile(`x26[45]|😀+`)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"A.X265-B": "X265", "A.😀-B": "😀"} {
		if got, ok, err := p.Find(name); got != want || !ok || err != nil {
			t.Errorf("%s: %q %v %v, want %q", name, got, ok, err, want)
		}
	}
}

func TestCompileRefuses(t *testing.T) {
	for pattern, want := range map[string]string{
		"":                  "empty",
		" \t":               "empty",
		`(`:                 "closing",
		`a**`:               "repetition",
		`[z-a]`:             "range",
		`\1`:                "group",
		`[😀-😎]`:             "range", // two units each, so the range runs backwards; .NET refuses it too
		"a\x00b":            "NUL",
		"a\xffb":            "UTF-8",
		`\p{IsGreek}`:       "IsGreek", // .NET has it, the engine doesn't
		`[^\P{IsCyrillic}]`: "IsCyrillic",
		// The engine takes these, .NET doesn't.
		`(?u)show`:                  "(?u",
		`(?i-d:show)`:               "(?i-d",
		`\x{53}how`:                 `\x{`,
		`[\x{53}]`:                  `\x{`,
		`\pL`:                       `\p`,
		`\p{Greek}`:                 "Greek",
		`\P{LC}`:                    "LC",
		strings.Repeat("a", 10_001): "long",
	} {
		short := pattern[:min(len(pattern), 30)]
		_, err := Compile(pattern)
		if err == nil {
			t.Errorf("accepted %q", short)
		} else if !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %q doesn't mention %q", short, err, want)
		}
	}
}

// Text that only looks like a refused construct is fine.
func TestCompileAccepts(t *testing.T) {
	for _, pattern := range []string{`\(?u`, `[(?u)]`, `\\x{5}`, `\\pL`, `[]a(?u)]`, `[^](?d)]`, `[a-z-[aeiou]](?i)x`, `(?imnsx-imnsx:x)`, `(?<u>x)\k<u>`, `(?'d'x)`, `(?=u)`, `(?:d)`, `\p{Lu}\P{Cs}`, `(?-)x`} {
		if _, err := Compile(pattern); err != nil {
			t.Errorf("%s: %v", pattern, err)
		}
	}
}

func TestPatternTimeoutIsAnError(t *testing.T) {
	p, err := Compile(`^(a+)+$`)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, ok, err := p.Find(strings.Repeat("a", 60) + "!"); ok || !errors.Is(err, ErrTimeout) {
		t.Errorf("got %v, %v; want ErrTimeout", ok, err)
	}
	if d := time.Since(start); d > 5*PatternTimeout*RaceSlowdown {
		t.Errorf("the match ran for %v, want about %v", d, PatternTimeout)
	}
}

// Patterns come from guides and pasted JSON: none may panic.
func FuzzCompile(f *testing.F) {
	for _, s := range []string{`^(?!.*\b(BD)?REMUX)`, `[a-z-[aeiou]]`, `\p{IsGreek}`, `(?<a>x)(?<b-a>y)\k<b>`, `(?(1)a|b)`, `\😀[😀]`, `(?x) a # b`, `\cA\x4`, `[\`, `(?`} {
		f.Add(s, "Show.S01E01.😀-GRP")
	}
	f.Fuzz(func(t *testing.T, pattern, name string) {
		if len(name) > MaxNameLength {
			return
		}
		// A call that never returns can only be caught from outside.
		stage := "compiling"
		watchdog := time.AfterFunc(3*time.Second, func() { panic(fmt.Sprintf("%s hangs: %q on %q", stage, pattern, name)) })
		defer watchdog.Stop()
		p, err := Compile(pattern)
		if err != nil {
			return
		}
		stage = "matching"
		if text, _, _ := p.Find(name); !utf8.ValidString(text) {
			t.Errorf("invalid UTF-8 %q", text)
		}
	})
}
