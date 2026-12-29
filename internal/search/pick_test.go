package search

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/profile"
)

// offered is a release that passes: "bluray 1,2,3" with a score.
func offered(name, quality string, score int, eps ...byte) candidate {
	c := candidate{guid: name, priority: 25}
	c.Verdict, c.Release.Name, c.Release.Indexer, c.Release.Quality, c.Score = decision.Grabbed, name, "Ix", quality, score
	c.Profile.Settings.Qualities = []profile.QualityItem{{Qualities: []string{"bluray-1080p"}}, {Qualities: []string{"webdl-1080p", "webrip-1080p"}}, {Qualities: []string{"hdtv-1080p"}}}
	if len(eps) > 0 {
		c.Coverage = &decision.Coverage{}
		for _, e := range eps {
			c.Coverage.Episodes = append(c.Coverage.Episodes, decision.EpisodeRef{ID: uuid.UUID{e}})
		}
	}
	return c
}

func eps(ids ...byte) need {
	var n need
	for _, i := range ids {
		n.eps = append(n.eps, uuid.UUID{i})
	}
	return n
}

func with(c candidate, change func(*candidate)) candidate { change(&c); return c }

func TestChoose(t *testing.T) {
	web := func(name string, e ...byte) candidate { return offered(name, "webdl-1080p", 0, e...) }
	disc := func(name string, e ...byte) candidate { return offered(name, "bluray-1080p", 0, e...) }
	seeds := func(n int) func(*candidate) { return func(c *candidate) { c.seeders = &n } }
	at := func(d int) func(*candidate) {
		return func(c *candidate) { p := time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC); c.Release.Published = &p }
	}
	for name, x := range map[string]struct {
		cs   []candidate
		need need
		want string
	}{
		"movie, by quality":           {[]candidate{offered("web", "webdl-1080p", 500), offered("disc", "bluray-1080p", 0)}, need{movie: true}, "disc"},
		"movie, by score":             {[]candidate{offered("a", "webdl-1080p", 5), offered("b", "webrip-1080p", 9)}, need{movie: true}, "b"},
		"by indexer":                  {[]candidate{web("a", 1), with(web("b", 1), func(c *candidate) { c.priority = 1 })}, eps(1), "b"},
		"by seeders":                  {[]candidate{with(web("a", 1), seeds(3)), with(web("b", 1), seeds(9))}, eps(1), "b"},
		"by age":                      {[]candidate{with(web("a", 1), at(3)), with(web("b", 1), at(9))}, eps(1), "b"},
		"each episode its best":       {[]candidate{web("w1", 1), disc("d1", 1), web("w2", 2)}, eps(1, 2), "d1,w2"},
		"pack finds more":             {[]candidate{disc("d1", 1), web("pack", 1, 2, 3)}, eps(1, 2, 3), "pack"},
		"singles find as much":        {[]candidate{disc("d1", 1), disc("d2", 2), web("pack", 1, 2)}, eps(1, 2), "d1,d2"},
		"pack for what is left":       {[]candidate{disc("d1", 1), web("pack", 2, 3)}, eps(1, 2, 3), "d1,pack"},
		"nothing that was looked for": {[]candidate{web("a", 7)}, eps(1), ""},
		"brings one twice":            {[]candidate{disc("a", 1, 2), web("b", 2, 3)}, eps(1, 2, 3), "a"},
		"rejected":                    {[]candidate{with(web("a", 1), func(c *candidate) { c.Verdict = decision.Rejected })}, eps(1), ""},
	} {
		var got []string
		for _, c := range choose(x.cs, x.need) {
			got = append(got, c.Release.Name)
		}
		slices.Sort(got)
		if g := strings.Join(got, ","); g != x.want {
			t.Errorf("%s: %s, want %s", name, g, x.want)
		}
	}
}

func TestPassedOver(t *testing.T) {
	two, nine := 2, 9
	base := offered("this", "webdl-1080p", 10, 1)
	for want, taken := range map[string]candidate{
		"Bluray-1080p comes before WEBDL-1080p": offered("x", "bluray-1080p", 0, 1),
		"it scores 50, this one 10":             offered("x", "webdl-1080p", 50, 1),
		"has more of the episodes":              offered("x", "webdl-1080p", 0, 1, 2),
		"Ix has priority over Ix":               with(offered("x", "webdl-1080p", 10, 1), func(c *candidate) { c.priority = 1 }),
		"has 9 seeders, this one 2":             with(offered("x", "webdl-1080p", 10, 1), func(c *candidate) { c.seeders = &nine }),
		"x was picked instead: it comes first":  offered("x", "webdl-1080p", 10, 1),
	} {
		c := base
		c.seeders = &two
		if got := passedOver(c, []candidate{offered("other", "webdl-1080p", 0, 9), taken}); !strings.Contains(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
	if got := passedOver(base, []candidate{offered("other", "webdl-1080p", 0, 9)}); got != "" {
		t.Error(got)
	}
	if got := passedOver(offered("m", "webdl-1080p", 0), []candidate{offered("n", "bluray-1080p", 0)}); got == "" {
		t.Error("a movie's other release needs a reason")
	}
}
