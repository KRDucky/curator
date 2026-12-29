package parser

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestParseDispatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kind  Kind
		title string
	}{
		{"Show.Name.S01E02.720p.HDTV.x264-GROUP", TV, "Show Name"},
		{"[SubsPlease] Frieren - 01 (1080p) [ABCD1234].mkv", Anime, "Frieren"},
		{"Movie.Title.2010.1080p.BluRay.x264-GROUP", Movies, "Movie Title"},
		{"[Group] Movie Title (2016) [BD 1080p]", AnimeMovies, "Movie Title"},
	} {
		r, err := Parse(tc.name, tc.kind)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		switch {
		case tc.kind.IsMovie() && (r.Movie == nil || r.Episode != nil):
			t.Errorf("%s: want movie only, got %+v", tc.name, r)
		case !tc.kind.IsMovie() && (r.Episode == nil || r.Movie != nil):
			t.Errorf("%s: want episode only, got %+v", tc.name, r)
		case tc.kind.IsMovie() && r.Movie.PrimaryMovieTitle() != tc.title:
			t.Errorf("%s: title %q, want %q", tc.name, r.Movie.PrimaryMovieTitle(), tc.title)
		case !tc.kind.IsMovie() && r.Episode.SeriesTitle != tc.title:
			t.Errorf("%s: title %q, want %q", tc.name, r.Episode.SeriesTitle, tc.title)
		}
	}
}

func TestParseRefusals(t *testing.T) {
	long := strings.Repeat("a", MaxNameLength) + ".S01E01"
	if _, err := Parse(long, TV); !errors.Is(err, ErrTooLong) {
		t.Errorf("long name: %v", err)
	}
	if _, err := ParsePath("/tv/"+long+"/x.mkv", TV); !errors.Is(err, ErrTooLong) {
		t.Errorf("long path part: %v", err)
	}
	if _, err := ParsePath(strings.Repeat("/ab", MaxPathLength), TV); !errors.Is(err, ErrTooLong) {
		t.Errorf("long path: %v", err)
	}
	if _, err := Parse("just some words", TV); !errors.Is(err, ErrNotRecognised) {
		t.Errorf("garbage: %v", err)
	}
	if _, err := Parse("Show.S01E01.720p", Kind(9)); !errors.Is(err, ErrUnknownKind) {
		t.Errorf("bad kind: %v", err)
	}
	// Exactly at the limit is still parsed.
	tail := "S01E01.720p.HDTV"
	ok := strings.Repeat("Word.", (MaxNameLength-len(tail))/5) + tail
	ok = strings.Repeat("x", MaxNameLength-len(ok)) + ok
	if _, err := Parse(ok, TV); err != nil {
		t.Errorf("name at the limit: %v", err)
	}
}

func TestParsePathDispatch(t *testing.T) {
	r, err := ParsePath("/data/tv/Show Name/Season 01/Show.Name.S01E05.720p.HDTV-GRP.mkv", TV)
	if err != nil || r.Episode == nil || r.Episode.SeriesTitle != "Show Name" {
		t.Fatalf("episode path: %+v %v", r, err)
	}
	r, err = ParsePath("/data/movies/Movie Title (2010)/Movie.Title.2010.1080p.BluRay-GRP.mkv", Movies)
	if err != nil || r.Movie == nil || r.Movie.Year != 2010 {
		t.Fatalf("movie path: %+v %v", r, err)
	}
}

// hostileNames are crafted names at the length limit that once kept the
// patterns busy for seconds (nested lazy groups, long separator runs).
func hostileNames() map[string]string {
	fill := func(prefix, unit string) string {
		r := []rune(prefix + strings.Repeat(unit, MaxNameLength))
		return string(r[:MaxNameLength])
	}
	names := map[string]string{
		`"[a] " + "]"*296`:     fill("[a] ", "]"),
		`"[a] " + "] "*148`:    fill("[a] ", "] "),
		`"[a] " + "]]] / "*n`:  fill("[a] ", "]]] / "),
		`"a " + "-"*298`:       fill("a ", "-"),
		`" "*299 + "a"`:        strings.Repeat(" ", MaxNameLength-1) + "a",
		`"[a] " + "1-"*n`:      fill("[a] ", "1-"),
		`"a " + "- e"*n`:       fill("a ", "- e"),
		`"[a] " + "-"*n + "1"`: fill("[a] ", "-")[:MaxNameLength-1] + "1",
	}
	for _, unit := range []string{"[a] ", "eng.", "a.", "a-", "(a) ", "[1080p]", "S01E01", "1-", "【a】", "aaaa"} {
		r := []rune(strings.Repeat(unit, MaxNameLength))
		names["repeat "+unit] = string(r[:MaxNameLength-1]) + "!"
	}
	return names
}

// Crafted names at the length limit must not stall a search: every kind,
// as a name and as a path (folder and file both at the limit), finishes
// within a bound well above normal (microseconds) and above the parse
// budget, but far below what unbounded backtracking takes (seconds per
// name). The bound leaves room for the race detector on a busy CI runner.
func TestParseHostileInputIsBounded(t *testing.T) {
	const bound = 2 * time.Second
	var worst time.Duration
	var worstName string
	for label, name := range hostileNames() {
		if utf8.RuneCountInString(name) > MaxNameLength {
			t.Fatalf("%s: %d characters, over the limit", label, utf8.RuneCountInString(name))
		}
		path := "/data/" + strings.ReplaceAll(name, "/", "|") + "/" + strings.ReplaceAll(name, "/", "|")
		for _, k := range []Kind{TV, Movies} {
			for _, call := range []struct {
				what string
				run  func()
			}{
				{"Parse", func() { _, _ = Parse(name, k) }},
				{"ParsePath", func() { _, _ = ParsePath(path, k) }},
			} {
				start := time.Now()
				call.run()
				if d := time.Since(start); d > worst {
					worst, worstName = d, call.what+" "+k.String()+" "+label
				}
			}
		}
	}
	t.Logf("worst %v (%s)", worst, worstName)
	if worst > bound {
		t.Errorf("worst parse took %v (%s), want under %v", worst, worstName, bound)
	}
}

// Every exported full parse refuses names over MaxNameLength, not just
// Parse and ParsePath: these all parse at the limit and fail just past it.
func TestFullParsesRefuseLongNames(t *testing.T) {
	pad := func(tail string, n int) string { return strings.Repeat("Ab.", n)[:n-len(tail)] + tail }
	ep := ".Show.Name.S01E05.720p.HDTV.x264-GRP"
	mv := ".Movie.Title.2010.720p.BluRay.x264-GRP"
	anime := " [Grp] Title Curse (BD 1080p)"
	for _, n := range []int{MaxNameLength, MaxNameLength + 1} {
		want := n <= MaxNameLength
		checks := map[string]bool{
			"ParseEpisode":     func() bool { _, ok := ParseEpisode(pad(ep, n)); return ok }(),
			"ParseEpisodeWith": func() bool { _, ok := ParseEpisodeWith(pad(ep, n), Options{}); return ok }(),
			"ParseEpisodePath": func() bool { _, ok := ParseEpisodePath("/tv/x/" + pad(ep, n)); return ok }(),
			"ParseEpisodePath folder": func() bool {
				_, ok := ParseEpisodePath("/tv/" + pad(ep, n) + "/05.mkv")
				return ok
			}(),
			"ParseMovie":       func() bool { _, ok := ParseMovie(pad(mv, n)); return ok }(),
			"ParseMovieWith":   func() bool { _, ok := ParseMovieWith(pad(mv, n), Options{Folder: true}); return ok }(),
			"ParseMoviePath":   func() bool { _, ok := ParseMoviePath("/movies/x/" + pad(mv, n)); return ok }(),
			"ParseSeasonTitle": func() bool { _, ok := ParseSeasonTitle(pad(anime, n)); return ok }(),
			"ParseSeasonFolder": func() bool {
				_, ok := ParseSeasonFolder(pad(ep[:len(ep)-len(".S01E05.720p.HDTV.x264-GRP")]+".S03.720p.HDTV.x264-GRP", n))
				return ok
			}(),
			"ParseSeriesName":   ParseSeriesName(pad(ep, n)) != "",
			"IsSceneTitle":      IsSceneTitle(pad(ep, n)),
			"IsMovieSceneTitle": IsMovieSceneTitle(pad(mv, n)),
		}
		for fn, ok := range checks {
			if ok != want {
				t.Errorf("%s on a %d-character name = %v, want %v", fn, n, ok, want)
			}
		}
	}
}

func TestParseRefusesNUL(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind Kind
	}{
		{"Show.Name.S01E05.720p.HDTV-GRP", TV},
		{"Movie.Title.2010.720p.BluRay-GRP", Movies},
	} {
		if _, err := Parse(tc.name, tc.kind); err != nil {
			t.Fatalf("control %q: %v", tc.name, err)
		}
		withNUL := strings.Replace(tc.name, ".720p", ".720p\x00", 1)
		if _, err := Parse(withNUL, tc.kind); !errors.Is(err, ErrNotRecognised) {
			t.Errorf("%s name with NUL: %v", tc.kind, err)
		}
		if _, err := ParsePath("/data/x/"+withNUL+".mkv", tc.kind); !errors.Is(err, ErrNotRecognised) {
			t.Errorf("%s path with NUL: %v", tc.kind, err)
		}
	}
}

// An air date more than two weeks ahead isn't one, going by the time given and
// not the clock, so that a decision can be repeated later.
func TestParseAtUsesTheGivenTime(t *testing.T) {
	const name = "Show.Name.2026.12.24.720p.HDTV.x264-GROUP"
	day := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		now  time.Time
		want bool
	}{{day.AddDate(0, 0, -1), true}, {day.AddDate(0, -2, 0), false}} {
		r, err := ParseAt(name, TV, tc.now)
		if got := err == nil && r.Episode.AirDate != ""; got != tc.want {
			t.Errorf("at %s: read as an air date = %v, want %v (%v)", tc.now.Format(time.DateOnly), got, tc.want, err)
		}
	}
}

func TestParseSchedulingPause(t *testing.T) {
	d := newDeadline()
	start := d.last
	if d.spent(start.Add(700 * time.Millisecond)) {
		t.Fatal("one scheduling pause consumed the whole pattern search")
	}
	if !d.spent(start.Add(time.Second)) {
		t.Fatal("no absolute limit")
	}
	d = newDeadline()
	start = d.last
	for i := 1; i <= 8; i++ {
		if d.spent(start.Add(time.Duration(i)*parseBudget/8)) != (i == 8) {
			t.Fatalf("unexpected budget at check %d", i)
		}
	}
}

func TestQuotedEpisodePrefix(t *testing.T) {
	checked := 0
	for _, re := range reportTitleRegexes {
		if !strings.HasPrefix(re.String(), `(?:\G|(?<=\n))`) {
			continue
		}
		token := "S1E2"
		switch {
		case strings.Contains(re.String(), "Season"):
			token = "Season 1 Episode 2"
		case strings.Contains(re.String(), `\d{3}`):
			token = "S101E2"
		}
		checked++
		s := "prefix\ntext \"First " + token + " other \"Second " + token
		// A greedy prefix picks the final usable quote on the line.
		m := re.Matches(s)
		if len(m) != 1 || m[0].Group("title") != "Second" || m[0].Index() != len("prefix\n") {
			t.Errorf("unexpected quoted match for %q", s)
		}
	}
	if checked != 3 {
		t.Fatalf("checked %d quoted patterns", checked)
	}
}
