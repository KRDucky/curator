// Package rx wraps dlclark/regexp2 so ported Sonarr/Radarr patterns behave
// as they do under .NET's System.Text.RegularExpressions.
//
// Release names come from indexers and are untrusted, so every pattern runs
// with a match timeout. For Regex, Curator's own patterns, a timed-out match
// counts as no match, which is the same outcome as a name the pattern doesn't
// recognise. Pattern is for patterns from guides and users, and reports it.
package rx

import (
	"time"

	"github.com/dlclark/regexp2"
)

// Timeout bounds a single match attempt (times RaceSlowdown). Upstream
// patterns finish in microseconds on real names, the slowest in about a
// millisecond; this only stops catastrophic backtracking. regexp2 checks it
// against a clock that ticks every clockPeriod and adds one period of slack,
// so a runaway match stops after roughly Timeout + 2*clockPeriod.
const Timeout = 25 * time.Millisecond

// clockPeriod is how often regexp2's timeout clock ticks (its default is
// 100 ms, which would dwarf Timeout).
const clockPeriod = 5 * time.Millisecond

// MaxNameLength is the longest release, file or folder name, in characters,
// that the parsers read. Real names stay well under it; some upstream
// patterns slow down sharply on long crafted input. It lives here so the
// parser and its quality and language helpers share one limit.
const MaxNameLength = 300

func init() {
	// Set once, before any pattern runs: the clock goroutine only starts
	// with the first timed match.
	regexp2.SetTimeoutCheckPeriod(clockPeriod)
}

// Options mirror the .NET RegexOptions used upstream. Compiled and
// CultureInvariant have no effect on matching in regexp2 and are omitted.
const (
	None                    = regexp2.None
	IgnoreCase              = regexp2.IgnoreCase
	IgnorePatternWhitespace = regexp2.IgnorePatternWhitespace
)

// Regex is a compiled pattern with .NET semantics.
type Regex struct {
	re *regexp2.Regexp
}

// New compiles pattern with the given options and panics on a bad pattern.
// Patterns are package-level constants, so a bad one is a programming error
// caught by the first test run.
func New(pattern string, opts regexp2.RegexOptions) *Regex {
	re := regexp2.MustCompile(pattern, opts)
	re.MatchTimeout = Timeout * RaceSlowdown
	return &Regex{re: re}
}

// I compiles pattern case-insensitively, the upstream default
// (RegexOptions.IgnoreCase | RegexOptions.Compiled).
func I(pattern string) *Regex { return New(pattern, IgnoreCase) }

// C compiles pattern case-sensitively (RegexOptions.Compiled alone).
func C(pattern string) *Regex { return New(pattern, None) }

// String returns the source pattern.
func (r *Regex) String() string { return r.re.String() }

// IsMatch reports whether s contains a match.
func (r *Regex) IsMatch(s string) bool {
	ok, err := r.re.MatchString(s)
	return err == nil && ok
}

// Match returns the first match in s, or nil.
func (r *Regex) Match(s string) *Match {
	m, err := r.re.FindStringMatch(s)
	if err != nil || m == nil {
		return nil
	}
	return &Match{m: m}
}

// Matches returns every non-overlapping match in s, like .NET Regex.Matches.
func (r *Regex) Matches(s string) []*Match {
	var out []*Match
	m, err := r.re.FindStringMatch(s)
	for err == nil && m != nil {
		out = append(out, &Match{m: m})
		m, err = r.re.FindNextMatch(m)
	}
	return out
}

// Replace replaces every match using .NET substitution syntax ($1, ${name}).
// On timeout it returns s unchanged.
func (r *Regex) Replace(s, repl string) string {
	out, err := r.re.Replace(s, repl, -1, -1)
	if err != nil {
		return s
	}
	return out
}

// ReplaceFunc replaces every match with the result of fn.
// On timeout it returns s unchanged.
func (r *Regex) ReplaceFunc(s string, fn func(*Match) string) string {
	out, err := r.re.ReplaceFunc(s, func(m regexp2.Match) string {
		return fn(&Match{m: &m})
	}, -1, -1)
	if err != nil {
		return s
	}
	return out
}

// Split splits s around matches, like .NET Regex.Split without captures.
func (r *Regex) Split(s string) []string {
	rs := []rune(s)
	var out []string
	last := 0
	for _, m := range r.Matches(s) {
		out = append(out, string(rs[last:m.m.Index]))
		last = m.m.Index + m.m.Length
	}
	return append(out, string(rs[last:]))
}

// Match is one match. Group lookups by name return "" when the group
// didn't take part, matching .NET's Group.Value.
type Match struct {
	m *regexp2.Match
}

// String is the whole matched text (Match.Value).
func (m *Match) String() string { return m.m.String() }

// Index is the rune offset of the match in the input (Match.Index in .NET
// counts UTF-16 units; they agree for names without astral characters).
func (m *Match) Index() int { return m.m.Index }

// Group returns the last capture of the named group (Groups["x"].Value).
func (m *Match) Group(name string) string {
	g := m.m.GroupByName(name)
	if g == nil || len(g.Captures) == 0 {
		return ""
	}
	return g.String()
}

// GroupN returns the last capture of a numbered group.
func (m *Match) GroupN(n int) string {
	g := m.m.GroupByNumber(n)
	if g == nil || len(g.Captures) == 0 {
		return ""
	}
	return g.String()
}

// Has reports whether the named group captured anything (Groups["x"].Success).
func (m *Match) Has(name string) bool {
	g := m.m.GroupByName(name)
	return g != nil && len(g.Captures) > 0
}

// Captures returns every capture of the named group in order
// (Groups["x"].Captures), which upstream uses for repeated episode numbers.
func (m *Match) Captures(name string) []string {
	g := m.m.GroupByName(name)
	if g == nil {
		return nil
	}
	out := make([]string, len(g.Captures))
	for i, c := range g.Captures {
		out[i] = c.String()
	}
	return out
}

// Span locates a capture in the input, in runes, like .NET Capture.Index
// and Capture.Length.
type Span struct{ Index, Length int }

// End is the rune offset just past the span (.NET Capture.EndIndex).
func (s Span) End() int { return s.Index + s.Length }

// Length is the rune length of the whole match.
func (m *Match) Length() int { return m.m.Length }

// GroupSpan locates the last capture of the named group.
func (m *Match) GroupSpan(name string) (Span, bool) {
	g := m.m.GroupByName(name)
	if g == nil || len(g.Captures) == 0 {
		return Span{}, false
	}
	c := g.Captures[len(g.Captures)-1]
	return Span{Index: c.Index, Length: c.Length}, true
}

// CaptureSpans locates every capture of the named group, in order.
func (m *Match) CaptureSpans(name string) []Span {
	g := m.m.GroupByName(name)
	if g == nil {
		return nil
	}
	out := make([]Span, len(g.Captures))
	for i, c := range g.Captures {
		out[i] = Span{Index: c.Index, Length: c.Length}
	}
	return out
}
