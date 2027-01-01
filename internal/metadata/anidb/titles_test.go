package anidb

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

const titleList = `<?xml version="1.0" encoding="UTF-8"?>
<animetitles>
<anime aid="1"><title xml:lang="x-jat" type="main">Seikai no Monshou</title><title xml:lang="en" type="official">Crest of the Stars</title><title xml:lang="ja" type="official">星界の紋章</title><title xml:lang="x-jat" type="short">CotS</title><title xml:lang="fr" type="syn">Le Blason</title></anime>
<anime aid="2"><title xml:lang="x-jat" type="main">Fruits Basket</title></anime>
<anime aid="3"><title xml:lang="x-jat" type="main">Fruits Basket (2019)</title><title xml:lang="en" type="official">Fruits Basket</title></anime>
</animetitles>`

func named(t *testing.T, s *Service, name string) string {
	t.Helper()
	found, ok, err := s.Named(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return "no list"
	}
	var out []string
	for _, n := range found {
		out = append(out, n.ID.Value+" "+n.Name)
	}
	return strings.Join(out, ", ")
}

func TestTitleListMatchesEveryLanguage(t *testing.T) {
	s, f := setup(t)
	if got := named(t, s, "Crest of the Stars"); got != "no list" {
		t.Errorf("before the download: %q", got)
	}
	want(t, s, Airing, titleListID)
	step(t, s)
	f.expect(titleListID)
	for name, want := range map[string]string{
		"Seikai no Monshou": "1 Seikai no Monshou", "Crest of the Stars": "1 Seikai no Monshou",
		"星界の紋章": "1 Seikai no Monshou", "Le Blason": "1 Seikai no Monshou",
		"Fruits Basket": "2 Fruits Basket, 3 Fruits Basket (2019)",
		"CotS":          "", "Nothing": "", "": "",
	} {
		if got := named(t, f.restart(), name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
	if err := s.SetSettings(context.Background(), Settings{Enabled: new(false), DailyCap: nil}); err != nil {
		t.Fatal(err)
	}
	if got := named(t, s, "Le Blason"); got != "no list" {
		t.Errorf("switched off: %q", got)
	}
}

func TestBrokenTitleListKeepsTheOldCopy(t *testing.T) {
	good := gz(titleList)
	for name, body := range map[string][]byte{
		"cut short":    good[:len(good)-20],
		"not XML":      gz("<html>Sorry</html>"),
		"no titles":    gz("<animetitles></animetitles>"),
		"half missing": gz(`<animetitles><anime aid="9"><title type="main">Nine</title></anime></animetitles>`),
		"cut XML":      gz(titleList[:len(titleList)-40]),
		"empty":        {},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := setup(t)
			want(t, s, Airing, titleListID)
			step(t, s)
			f.clock.add(day)
			f.set(func(w http.ResponseWriter, _ int) { _, _ = w.Write(body) })
			want(t, s, Airing, titleListID)
			step(t, s)
			f.expect(titleListID, titleListID)
			if got := named(t, f.restart(), "Le Blason"); got != "1 Seikai no Monshou" {
				t.Errorf("old copy gone: %q", got)
			}
			st, err := s.Status(context.Background())
			if err != nil || st.PausedUntil == nil || st.Entries != 3 || !st.Titles.Equal(f.clock.now().Add(-day)) {
				t.Errorf("status %+v, %v", st, err)
			}
		})
	}
}

const fullAnime = `<?xml version="1.0" encoding="UTF-8"?>
<anime id="42" restricted="false"><type>TV Series</type><episodecount>2</episodecount><startdate>2026-10-01</startdate><enddate>2026-12-20</enddate>
<titles><title xml:lang="en" type="official">The Show</title><title xml:lang="x-jat" type="main">Bangumi</title></titles>
<description>By http://anidb.net/cr1 [Someone], twice.</description><picture>1234.jpg</picture>
<episodes>
<episode id="902"><epno type="1">2</epno><length>25</length><airdate>2026-10-08</airdate><title xml:lang="ja">二</title><title xml:lang="x-jat">Ni</title></episode>
<episode id="901"><epno type="1">1</epno><length>25</length><airdate>2026-10-01</airdate><title xml:lang="ja">一</title><title xml:lang="en">One</title></episode>
<episode id="903"><epno type="2">S1</epno><length>5</length><airdate>2026-11</airdate><title xml:lang="en">Extra</title></episode>
<episode id="904"><epno type="3">C1</epno><length>2</length><title xml:lang="en">Opening</title></episode>
</episodes></anime>`

func TestAnimeDetails(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	f.set(say(fullAnime))
	want(t, s, Opened, 42)
	step(t, s)
	a, err := f.restart().Anime(ctx, anidbID(42))
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "Bangumi" || a.Year != 2026 || a.Status != metadata.StatusEnded || a.Overview != "By Someone, twice." || a.Kind != metadata.Series ||
		len(a.Artwork) != 1 || a.Artwork[0].URL != "https://cdn.anidb.net/images/main/1234.jpg" {
		t.Errorf("title %+v", a)
	}
	var got []string
	for _, se := range a.Seasons {
		for _, e := range se.Episodes {
			got = append(got, fmt.Sprintf("S%dE%d #%d %s %s %dm", e.Season, e.Number, e.Absolute, e.Name, e.Aired.Format("2006-01-02"), e.Runtime))
		}
	}
	if w := "S0E1 #0 Extra 0001-01-01 5m|S1E1 #1 One 2026-10-01 25m|S1E2 #2 Ni 2026-10-08 25m"; strings.Join(got, "|") != w {
		t.Errorf("episodes %s", strings.Join(got, "|"))
	}
	if st, _ := s.Status(ctx); st.Waiting != 0 {
		t.Errorf("%d still waiting", st.Waiting)
	}
}

// AniDB really answers 1970-01-01 for a date it doesn't know (anime 18741).
func TestUnknownDatesAreNot1970(t *testing.T) {
	a, err := parseAnime([]byte(`<anime id="5"><type>TV Series</type><startdate>1970-01-01</startdate><enddate>1970-01-01</enddate>
		<titles><title type="main">x</title></titles>
		<episodes><episode id="1"><epno type="1">1</epno><airdate>1970-01-01</airdate></episode></episodes></anime>`), 5, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if a.Year != 0 || !a.FirstAired.IsZero() || a.Status != metadata.StatusUpcoming || !a.Seasons[0].Episodes[0].Aired.IsZero() {
		t.Errorf("year %d, first aired %v, %s, episode %v", a.Year, a.FirstAired, a.Status, a.Seasons[0].Episodes[0].Aired)
	}
}

func TestAWrongAnswerIsNotStored(t *testing.T) {
	s, f := setup(t)
	f.set(say(fullAnime)) // anime 42, whatever was asked
	want(t, s, Opened, 7)
	step(t, s)
	for _, aid := range []int{7, 42} {
		if _, err := s.Anime(context.Background(), anidbID(aid)); err == nil {
			t.Errorf("stored as %d", aid)
		}
	}
}

// links makes the library's anime: positive IDs are airing.
func links(aids ...int) func(context.Context) ([]Link, error) {
	return func(context.Context) ([]Link, error) {
		var out []Link
		for _, aid := range aids {
			out = append(out, Link{ID: anidbID(max(aid, -aid)), Airing: aid > 0})
		}
		return out, nil
	}
}

func drain(t *testing.T, s *Service, f *fakeAniDB) {
	t.Helper()
	if err := s.Plan(context.Background()); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		step(t, s)
		f.clock.add(restGap)
	}
}

func TestPlanAsksForWhatIsDue(t *testing.T) {
	s, f := setup(t)
	s.links = links(-1, 2, -3)
	f.set(func(w http.ResponseWriter, aid int) {
		switch aid {
		case titleListID:
			_, _ = w.Write(gz(titleList))
		case 3:
			_, _ = w.Write(gz(`<error>Anime not found</error>`))
		case 1: // ended
			_, _ = w.Write(gz(strings.Replace(anime(1), "</startdate>", "</startdate><enddate>2026-12-01</enddate>", 1)))
		default:
			_, _ = w.Write(gz(anime(aid)))
		}
	})
	drain(t, s, f)
	f.expect(0, 2, 1, 3) // the list, the airing one, the rest
	count := func(aid int) (n int) {
		for _, a := range f.got() {
			if a == aid {
				n++
			}
		}
		return n
	}
	if st, _ := s.Status(context.Background()); st.PausedUntil != nil || st.Waiting != 0 {
		t.Errorf("an unknown anime counts as a failure: %+v", st)
	}
	for range 29 {
		f.clock.add(day - 10*restGap + time.Minute) // drain takes the rest; answers come a little after the plan
		drain(t, s, f)
	}
	if a, b, c := count(1), count(2), count(3); a != 1 || b != 5 || c != 1 {
		t.Errorf("in 29 days: ended %d, airing %d, unknown %d; want 1, 5, 1", a, b, c)
	}
	f.clock.add(2 * day)
	drain(t, s, f)
	if a, c := count(1), count(3); a != 2 || c != 2 {
		t.Errorf("after 30 days: ended %d, unknown %d", a, c)
	}
}

func TestPlanDropsWhatTheLibraryLost(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	s.links = links(1, 2)
	if err := s.Plan(ctx); err != nil {
		t.Fatal(err)
	}
	want(t, s, Opened, 9)
	s.links = links(2)
	drain(t, s, f)
	f.expect(9, 0, 2)
}

func TestWantOnlyAsksWhenDue(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	ask := func(refresh bool) {
		t.Helper()
		if err := s.Want(ctx, []metadata.ID{anidbID(5)}, Opened, refresh); err != nil {
			t.Fatal(err)
		}
		step(t, s)
		f.clock.add(time.Minute)
	}
	ask(false)
	f.clock.add(2 * day)
	ask(false)
	f.expect(5)
	ask(true) // a manual refresh, more than a day later
	f.expect(5, 5)
	ask(true)
	f.expect(5, 5)
	if err := s.Want(ctx, []metadata.ID{{Provider: metadata.TVDB, Value: "5"}}, Opened, true); err == nil {
		t.Error("a TVDB ID was accepted")
	}
}

func TestAnsweredRunsAfterTheAnswerIsStored(t *testing.T) {
	s, f := setup(t)
	var got []string
	s.answered = func(ctx context.Context, id metadata.ID) error {
		if _, err := s.Anime(ctx, id); err != nil {
			t.Error(err)
		}
		got = append(got, id.Value)
		return nil
	}
	want(t, s, Opened, 5)
	want(t, s, Rest, titleListID)
	drain(t, s, f)
	if fmt.Sprint(got) != "[5]" {
		t.Errorf("answered %v", got)
	}
}

func TestStatusFollowsTheDates(t *testing.T) {
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		start, end string
		want       metadata.Status
	}{
		{"", "2010-06-20", metadata.StatusEnded},
		{"", "2010", metadata.StatusEnded},
		{"2010-01-05", "2010-06", metadata.StatusEnded},
		{"2010-01-05", "2010", metadata.StatusEnded},
		{"2010-01-05", "", metadata.StatusAiring},
		// Its last day, month or year isn't over yet.
		{"2010-01-05", "2027-01-01", metadata.StatusAiring},
		{"2010-01-05", "2027-01", metadata.StatusAiring},
		{"2010-01-05", "2027", metadata.StatusAiring},
		{"2026-12", "2026-12", metadata.StatusEnded},
		{"", "", metadata.StatusUpcoming},
		{"2027-04", "", metadata.StatusUpcoming},
		{"1970-01-01", "1970-01-01", metadata.StatusUpcoming},
	} {
		a, err := parseAnime([]byte(`<anime id="5"><type>TV Series</type><startdate>`+c.start+`</startdate><enddate>`+c.end+`</enddate>
			<titles><title xml:lang="x-jat" type="main">Bangumi</title></titles></anime>`), 5, at)
		if err != nil || a.Status != c.want {
			t.Errorf("%q to %q: %s, want %s (%v)", c.start, c.end, a.Status, c.want, err)
		}
	}
}

func TestAnAnimeWithoutAMainTitleStillHasAName(t *testing.T) {
	n, err := readTitles([]byte(`<animetitles><anime aid="1"><title type="main">One</title></anime>
		<anime aid="2"><title type="short">T</title><title type="official">Two</title><title type="syn">Zwei</title></anime></animetitles>`), strings.ToLower)
	if err != nil || n.main[1] != "One" || n.main[2] != "Two" {
		t.Errorf("%v, %v", n, err)
	}
}
