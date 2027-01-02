package anidb

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fakeAniDB answers like AniDB and records what it was asked, and when.
type fakeAniDB struct {
	t     *testing.T
	d     *db.DB
	clock *clock
	srv   *httptest.Server

	mu     sync.Mutex
	asked  []int // 0 is the title list
	at     []time.Time
	answer func(w http.ResponseWriter, aid int) // nil: a small anime
	during func()                               // runs while a request is open
	client string                               // "name version" it has to come from; empty: testclient 3
}

func gz(s string) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return b.Bytes()
}

func anime(aid int) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><anime id="%d" restricted="false"><type>TV Series</type><episodecount>1</episodecount><startdate>2026-10-01</startdate><titles><title xml:lang="x-jat" type="main">Anime %d</title></titles><episodes><episode id="%d1"><epno type="1">1</epno><length>25</length><airdate>2026-10-01</airdate><title xml:lang="en">One</title></episode></episodes></anime>`, aid, aid, aid)
}

const banned = `<error>Banned</error>`

func say(s string) func(http.ResponseWriter, int) {
	return func(w http.ResponseWriter, _ int) { _, _ = w.Write(gz(s)) }
}

func (f *fakeAniDB) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	aid := 0
	if r.URL.Path == "/httpapi" {
		q := r.URL.Query()
		aid, _ = strconv.Atoi(q.Get("aid"))
		from := f.client
		if from == "" {
			from = "testclient 3"
		}
		if q.Get("request") != "anime" || q.Get("client")+" "+q.Get("clientver") != from || q.Get("protover") != "1" || aid == 0 {
			f.t.Errorf("request %s lacks what AniDB needs", r.URL)
		}
	}
	// The time has to be in the database before the request is sent.
	var saved int
	if err := f.d.SQL.QueryRow("SELECT count(*) FROM anidb_requests WHERE aid = $1 AND sent_at = $2", aid, f.clock.now()).Scan(&saved); err != nil || saved != 1 {
		f.t.Errorf("aid %d was sent with %d saved request times (%v)", aid, saved, err)
	}
	f.mu.Lock()
	f.asked, f.at = append(f.asked, aid), append(f.at, f.clock.now())
	answer, during := f.answer, f.during
	f.mu.Unlock()
	if during != nil {
		during()
	}
	switch {
	case answer != nil:
		answer(w, aid)
	case aid == 0:
		_, _ = w.Write(gz(titleList))
	default:
		_, _ = w.Write(gz(anime(aid)))
	}
}

func (f *fakeAniDB) set(answer func(http.ResponseWriter, int)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = answer
}

func (f *fakeAniDB) got() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.asked...)
}

func setup(t *testing.T) (*Service, *fakeAniDB) {
	t.Helper()
	d := dbtest.Migrated(t)
	f := &fakeAniDB{t: t, d: d, clock: &clock{t: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f.restart(), f
}

// restart is a new Curator process on the same database.
func (f *fakeAniDB) restart() *Service {
	return New(Config{DB: f.d, Store: metadata.NewStore(f.d), Client: "testclient", Version: 3,
		APIURL: f.srv.URL + "/httpapi", TitlesURL: f.srv.URL + "/titles.xml.gz", Now: f.clock.now})
}

func want(t *testing.T, s *Service, p Priority, aids ...int) {
	t.Helper()
	for _, aid := range aids {
		if err := s.enqueue(context.Background(), aid, p); err != nil {
			t.Fatal(err)
		}
	}
}

// step runs one step and returns how long the next has to wait.
func step(t *testing.T, s *Service) time.Duration {
	t.Helper()
	wait, err := s.Step(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return wait
}

func (f *fakeAniDB) expect(want ...int) {
	f.t.Helper()
	if got := f.got(); fmt.Sprint(got) != fmt.Sprint(want) {
		f.t.Fatalf("AniDB was asked for %v, want %v", got, want)
	}
}

func TestBackgroundRequestsAreFiveMinutesApart(t *testing.T) {
	s, f := setup(t)
	if s.restGap != 5*time.Minute || s.openedGap != 30*time.Second || openedPerHour != 10 {
		t.Error("the limits Ian approved on 2027-01-01 changed")
	}
	want(t, s, Rest, 1, 2)
	want(t, s, Airing, 3)
	step(t, s)
	f.expect(3)
	f.clock.add(restGap - time.Millisecond)
	step(t, f.restart())
	f.expect(3)
	f.clock.add(time.Millisecond)
	step(t, s)
	f.expect(3, 1)
	// The wait counts from the end of a slow answer.
	f.clock.add(restGap)
	f.during = func() { f.clock.add(10 * time.Second) }
	step(t, s)
	want(t, s, Rest, 4)
	f.clock.add(restGap - time.Second)
	step(t, s)
	f.expect(3, 1, 2)
}

func TestOpenedTitlesAreThirtySecondsApart(t *testing.T) {
	s, f := setup(t)
	want(t, s, Rest, 9)
	step(t, s)
	want(t, s, Opened, 1, 2)
	f.clock.add(openedGap - time.Millisecond)
	if wait := step(t, s); wait != time.Millisecond {
		t.Errorf("wait = %v, want the last millisecond", wait)
	}
	f.expect(9)
	f.clock.add(time.Millisecond)
	step(t, s)
	f.expect(9, 1)
	f.clock.add(openedGap)
	step(t, s)
	f.expect(9, 1, 2)
}

func TestTenOpenedTitlesAnHour(t *testing.T) {
	s, f := setup(t)
	want(t, s, Rest, 100, 101)
	step(t, s) // doesn't count towards the ten
	for i := 1; i <= 12; i++ {
		want(t, s, Opened, i)
	}
	opened := func() (n int) {
		for _, aid := range f.got() {
			if aid < 100 {
				n++
			}
		}
		return n
	}
	for range 20 { // ten minutes
		f.clock.add(openedGap)
		step(t, f.restart())
	}
	if n := opened(); n != 10 {
		t.Errorf("%d opened titles in ten minutes, want 10", n)
	}
	// The others go on meanwhile, at their own pace.
	if got := f.got(); got[len(got)-1] != 101 {
		t.Errorf("asked %v, want 101 last", got)
	}
	f.clock.add(time.Hour)
	step(t, s)
	if n := opened(); n != 11 {
		t.Errorf("%d opened titles after an hour, want 11", n)
	}
}

// Users can bring their own client. It changes the name on a request, and
// none of the limits.
func TestOwnClient(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	for _, c := range []Settings{
		{Client: new("Mine"), ClientVersion: new(1)}, {Client: new("m"), ClientVersion: new(1)}, {Client: new("my client"), ClientVersion: new(1)},
		{Client: new("mine")}, {Client: new("mine"), ClientVersion: new(0)}, {ClientVersion: new(4)},
	} {
		if err := s.SetSettings(ctx, c); !errors.Is(err, ErrClient) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	s.client, s.version = "", 0 // a build without a registration
	if err := s.SetSettings(ctx, Settings{Client: new("mine"), ClientVersion: new(4)}); err != nil {
		t.Fatal(err)
	}
	f.client = "mine 4"
	f.set(say(banned))
	want(t, s, Rest, 1, 2)
	step(t, s)
	f.expect(1)
	if st, err := s.Status(ctx); err != nil || !st.Ready || st.Client != "mine" || st.ClientVersion != 4 || st.PausedUntil == nil {
		t.Errorf("%+v, %v", st, err)
	}
	// Another client doesn't end a ban.
	if err := s.SetSettings(ctx, Settings{Client: new("other"), ClientVersion: new(1)}); err != nil {
		t.Fatal(err)
	}
	f.clock.add(23 * time.Hour)
	step(t, s)
	f.expect(1)
	// Without an own one it's Curator's again.
	if err := s.SetSettings(ctx, Settings{Client: new(""), ClientVersion: new(4)}); err != nil {
		t.Fatal(err)
	}
	if st, err := s.Status(ctx); err != nil || st.Ready || st.Client != "" || st.ClientVersion != 0 {
		t.Errorf("%+v, %v", st, err)
	}
	s.client, s.version, f.client = "testclient", 3, ""
	f.set(nil)
	f.clock.add(time.Hour)
	step(t, s)
	f.expect(1, 1)
}

func TestOnlyOneRequestRunsAtATime(t *testing.T) {
	s, f := setup(t)
	want(t, s, Rest, 1, 2)
	other := f.restart()
	f.during = func() {
		f.during = nil
		f.clock.add(20 * time.Second) // past the gap, but the first is still open
		if wait := step(t, other); wait <= 0 {
			t.Errorf("a second process was told to go ahead (%v)", wait)
		}
	}
	step(t, s)
	f.expect(1)

	// Many at once: still one.
	f.clock.add(restGap)
	want(t, s, Rest, 3, 4, 5)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { _, _ = f.restart().Step(context.Background()) })
	}
	wg.Wait()
	if n := len(f.got()); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

func TestACrashedRequestDoesNotBlockForever(t *testing.T) {
	s, f := setup(t)
	want(t, s, Opened, 1, 2)
	if _, _, err := s.reserve(context.Background()); err != nil {
		t.Fatal(err)
	}
	s = f.restart()
	f.clock.add(time.Minute)
	step(t, s)
	f.expect()
	f.clock.add(2 * time.Minute)
	step(t, s)
	f.expect(2) // 1 was perhaps sent, so it waits for its 24 hours
}

func TestDailyCapOverAnyTwentyFourHours(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	for i := 1; i <= 210; i++ {
		want(t, s, Rest, i)
	}
	for range 205 {
		step(t, s)
		f.clock.add(restGap)
	}
	if n := len(f.got()); n != 200 {
		t.Fatalf("%d requests, want 200", n)
	}
	s = f.restart()
	// 205 waits passed; the first request leaves the window after 24 hours.
	if wait := step(t, s); wait != 24*time.Hour-205*restGap {
		t.Errorf("wait = %v", wait)
	}
	f.clock.add(24*time.Hour - 205*restGap)
	step(t, s)
	f.clock.add(openedGap)
	step(t, s)
	if n := len(f.got()); n != 201 {
		t.Errorf("%d requests, want one more", n)
	}
	st, err := s.Status(ctx)
	if err != nil || st.Used != 200 || st.Waiting != 9 {
		t.Errorf("status = %+v, %v", st, err)
	}
}

func TestUsersCanLowerTheCapOnly(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	for _, n := range []int{201, 100000, 0, -1} {
		if err := s.SetSettings(ctx, Settings{Enabled: new(true), DailyCap: new(n)}); !errors.Is(err, ErrCap) {
			t.Errorf("a cap of %d: %v", n, err)
		}
	}
	if err := s.SetSettings(ctx, Settings{Enabled: new(true), DailyCap: new(2)}); err != nil {
		t.Fatal(err)
	}
	want(t, s, Rest, 1, 2, 3)
	for range 5 {
		step(t, s)
		f.clock.add(restGap)
	}
	f.expect(1, 2)
	// Raising it again within the day counts what was sent.
	if err := s.SetSettings(ctx, Settings{Enabled: new(true), DailyCap: new(3)}); err != nil {
		t.Fatal(err)
	}
	want(t, s, Rest, 4)
	for range 3 {
		step(t, s)
		f.clock.add(restGap)
	}
	f.expect(1, 2, 3)
}

func TestSameAnimeAtMostOnceADay(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter, int){
		"answered":  nil,
		"failed":    func(w http.ResponseWriter, _ int) { w.WriteHeader(500) },
		"truncated": func(w http.ResponseWriter, aid int) { _, _ = w.Write(gz(anime(aid))[:40]) },
		"cut off":   func(http.ResponseWriter, int) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			s, f := setup(t)
			f.srv.Config.ErrorLog = nil
			f.set(answer)
			want(t, s, Opened, 7)
			step(t, s)
			f.set(nil)
			for range 23 {
				f.clock.add(time.Hour)
				want(t, s, Opened, 7) // a manual refresh
				s = f.restart()
				step(t, s)
			}
			f.expect(7)
			f.clock.add(time.Hour)
			step(t, s)
			f.expect(7, 7)
		})
	}
}

func TestBanStopsEverythingAndDoubles(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	f.set(say(banned))
	for i := range 20 {
		want(t, s, Rest, i+1)
	}
	asked := 0
	for _, hours := range []int{24, 48, 96, 168, 168} {
		step(t, s)
		asked++
		if n := len(f.got()); n != asked {
			t.Fatalf("%d requests, want %d", n, asked)
		}
		st, err := s.Status(ctx)
		if err != nil || st.PausedUntil == nil || !st.PausedUntil.Equal(f.clock.now().Add(time.Duration(hours)*time.Hour)) || !strings.Contains(st.PauseReason, "Banned") {
			t.Fatalf("after ban %d: %+v, %v", asked, st, err)
		}
		// Nothing gets past it: opening titles, a restart, switching off and on.
		for range 4 {
			f.clock.add(time.Duration(hours)*time.Hour/4 - time.Second)
			want(t, s, Opened, 100+asked)
			if err := s.SetSettings(ctx, Settings{Enabled: new(false), DailyCap: new(200)}); err != nil {
				t.Fatal(err)
			}
			if err := s.SetSettings(ctx, Settings{Enabled: new(true), DailyCap: new(200)}); err != nil {
				t.Fatal(err)
			}
			s = f.restart()
			if step(t, s); len(f.got()) != asked {
				t.Fatalf("a request went out %v before the pause ended", st.PausedUntil.Sub(f.clock.now()))
			}
		}
		f.clock.add(restGap)
	}
	// An answer ends it, and the next ban starts at 24 hours again.
	f.set(nil)
	step(t, s)
	if st, _ := s.Status(ctx); st.PausedUntil != nil {
		t.Errorf("still paused after an answer: %+v", st)
	}
	f.set(say(banned))
	f.clock.add(restGap)
	step(t, s)
	if st, _ := s.Status(ctx); st.PausedUntil == nil || !st.PausedUntil.Equal(f.clock.now().Add(24*time.Hour)) {
		t.Errorf("a new ban: %+v", st)
	}
}

func TestBanInAnyForm(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter, int){
		"plain body":  func(w http.ResponseWriter, _ int) { _, _ = w.Write([]byte(banned)) },
		"declaration": say("<?xml version=\"1.0\"?>\n<error code=\"500\">banned</error>"),
		"status":      func(w http.ResponseWriter, _ int) { w.WriteHeader(403); _, _ = w.Write([]byte(banned)) },
		"text":        func(w http.ResponseWriter, _ int) { _, _ = w.Write([]byte("You are BANNED")) },
	} {
		t.Run(name, func(t *testing.T) {
			for _, aid := range []int{0, 5} {
				s, f := setup(t)
				f.set(answer)
				want(t, s, Rest, aid)
				step(t, s)
				st, err := s.Status(context.Background())
				if err != nil || st.PausedUntil == nil || st.PausedUntil.Sub(f.clock.now()) != 24*time.Hour {
					t.Errorf("anime %d: %+v, %v", aid, st, err)
				}
			}
		})
	}
	// The word in an anime's own text isn't a ban.
	s, f := setup(t)
	f.set(func(w http.ResponseWriter, aid int) {
		_, _ = w.Write([]byte(strings.Replace(anime(aid), "<episodes>", "<description>Magic is banned.</description><episodes>", 1)))
	})
	want(t, s, Rest, 5)
	step(t, s)
	if st, _ := s.Status(context.Background()); st.PausedUntil != nil {
		t.Errorf("a description paused it: %+v", st)
	}
}

func TestOtherFailuresWaitLongerEachTime(t *testing.T) {
	s, f := setup(t)
	f.set(func(w http.ResponseWriter, _ int) { w.WriteHeader(503) })
	for i := range 12 {
		want(t, s, Rest, i+1)
	}
	for i, want := range []time.Duration{30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		step(t, s)
		s = f.restart()
		if wait := step(t, s); wait != want || len(f.got()) != i+1 {
			t.Fatalf("failure %d: wait %v after %d requests, want %v", i+1, wait, len(f.got()), want)
		}
		f.clock.add(want)
	}
	f.set(nil)
	step(t, s)
	f.clock.add(restGap)
	f.set(func(w http.ResponseWriter, _ int) { w.WriteHeader(503) })
	step(t, s)
	if wait := step(t, s); wait != 30*time.Minute {
		t.Errorf("after an answer: wait %v, want 30m", wait)
	}
}

// A restart in the middle of the one try after a ban doesn't allow a second.
func TestRestartDuringTheTryAfterABan(t *testing.T) {
	s, f := setup(t)
	f.set(say(banned))
	want(t, s, Rest, 1, 2, 3)
	step(t, s)
	f.clock.add(24 * time.Hour)
	if r, _, err := s.reserve(context.Background()); err != nil || r == nil {
		t.Fatal(r, err)
	}
	s = f.restart()
	f.clock.add(23 * time.Hour)
	step(t, s)
	f.expect(1)
}

// stopsAfter is a connection that ends Curator as soon as AniDB's answer is in.
type stopsAfter struct {
	body io.Reader
	stop context.CancelFunc
}

func (c *stopsAfter) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(c), Request: r}, nil
}

func (c *stopsAfter) Read(b []byte) (int, error) {
	n, err := c.body.Read(b)
	if err != nil {
		c.stop()
	}
	return n, err
}

func TestABanCountsWhenCuratorStopsOnIt(t *testing.T) {
	for name, tc := range map[string]struct {
		answer string
		pause  time.Duration
	}{
		"ban":    {banned, 24 * time.Hour},
		"text":   {"You are BANNED", 24 * time.Hour},
		"broken": {"<anime id=\"1\"", 0}, // stopping isn't a failure of AniDB's
	} {
		t.Run(name, func(t *testing.T) {
			s, f := setup(t)
			want(t, s, Rest, 1, 2)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			s.http.Transport = &stopsAfter{strings.NewReader(tc.answer), stop}
			if _, err := s.Step(ctx); err != nil {
				t.Fatal(err)
			}
			st, err := f.restart().Status(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if tc.pause == 0 {
				if st.PausedUntil != nil {
					t.Errorf("paused until %v", st.PausedUntil)
				}
			} else if st.PausedUntil == nil || !st.PausedUntil.Equal(f.clock.now().Add(tc.pause)) {
				t.Errorf("paused until %v, want %v from now", st.PausedUntil, tc.pause)
			}
		})
	}
}

func TestOrderOpenedThenAiringThenRest(t *testing.T) {
	s, f := setup(t)
	want(t, s, Rest, 1, 2)
	want(t, s, Airing, 3)
	want(t, s, Opened, 4)
	want(t, s, Opened, 2) // the user opens one that was waiting
	want(t, s, Rest, 3)   // and a lower wish doesn't push one back
	for range 4 {
		step(t, s)
		f.clock.add(restGap)
	}
	if got := fmt.Sprint(f.got()); got != "[2 4 3 1]" && got != "[4 2 3 1]" {
		t.Errorf("order %v", got)
	}
}

func TestNothingIsSentWhenOffOrWithoutAClient(t *testing.T) {
	s, f := setup(t)
	want(t, s, Opened, 1)
	if err := s.SetSettings(context.Background(), Settings{Enabled: new(false), DailyCap: new(200)}); err != nil {
		t.Fatal(err)
	}
	step(t, s)
	if err := s.SetSettings(context.Background(), Settings{Enabled: new(true), DailyCap: new(200)}); err != nil {
		t.Fatal(err)
	}
	s.client = ""
	step(t, s)
	f.expect()
	if st, _ := s.Status(context.Background()); st.Ready {
		t.Error("ready without a client name")
	}
}

// One step is one request on the wire: no redirects, no silent resend.
func TestOneStepIsOneRequest(t *testing.T) {
	s, f := setup(t)
	f.set(func(w http.ResponseWriter, _ int) {
		w.Header().Set("Location", f.srv.URL+"/httpapi?request=anime&client=testclient&clientver=3&protover=1&aid=99")
		w.WriteHeader(302)
	})
	want(t, s, Rest, 1, 2, 3)
	step(t, s)
	f.expect(1)
	f.set(nil)
	f.clock.add(time.Hour)
	step(t, s)
	f.clock.add(time.Hour)
	f.set(func(http.ResponseWriter, int) { panic(http.ErrAbortHandler) })
	step(t, s)
	f.expect(1, 2, 3)
}

// A server error on the one try says nothing about the ban, so it can't swap
// the day's pause for half an hour.
func TestAFailureDoesNotShortenABan(t *testing.T) {
	s, f := setup(t)
	f.set(say(banned))
	want(t, s, Rest, 1, 2, 3)
	step(t, s)
	f.clock.add(24 * time.Hour)
	f.set(func(w http.ResponseWriter, _ int) { http.Error(w, "broken", 500) })
	step(t, s)
	st, err := s.Status(context.Background())
	if err != nil || st.PausedUntil == nil || !st.PausedUntil.Equal(f.clock.now().Add(24*time.Hour)) {
		t.Errorf("%+v, %v", st, err)
	}
	f.expect(1, 1)
}
