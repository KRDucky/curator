package anidb

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
)

// The real job runner and clock, with a local server in AniDB's place.
func TestJobWorksThroughTheQueue(t *testing.T) {
	d := dbtest.Migrated(t)
	at := make(chan time.Time, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		at <- time.Now()
		if r.URL.Path == "/titles" {
			_, _ = w.Write(gz(titleList))
			return
		}
		_, _ = w.Write(gz(anime(5)))
	}))
	defer srv.Close()
	s := New(Config{DB: d, Store: metadata.NewStore(d), Client: "testclient", Version: 3, APIURL: srv.URL + "/httpapi", TitlesURL: srv.URL + "/titles",
		Links: links(5)})
	s.openedGap, s.restGap = time.Second, 2*time.Second
	runner := jobs.NewRunner(d, slog.New(slog.DiscardHandler), jobs.Config{Poll: 20 * time.Millisecond})
	s.RegisterJobs(runner)
	for range 2 { // two starts still make one job
		if err := s.ScheduleJobs(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()
	var times []time.Time
	for range 2 {
		select {
		case x := <-at:
			times = append(times, x)
		case <-time.After(20 * time.Second):
			t.Fatal("the job sent nothing")
		}
	}
	if apart := times[1].Sub(times[0]); apart < s.restGap-50*time.Millisecond {
		t.Errorf("requests %v apart", apart)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := s.Anime(t.Context(), anidbID(5)); err == nil {
			break
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
	var next int
	if err := d.SQL.QueryRow("SELECT count(*) FROM jobs WHERE kind = $1 AND state = 'pending' AND run_at > now()", JobQueue).Scan(&next); err != nil || next != 1 {
		t.Errorf("%d next runs, %v", next, err)
	}
}

func TestNothingIsQueuedWhenSwitchedOff(t *testing.T) {
	s, f := setup(t)
	s.links = links(5)
	if err := s.SetSettings(t.Context(), Settings{Enabled: new(false), DailyCap: nil}); err != nil {
		t.Fatal(err)
	}
	drain(t, s, f)
	if err := s.Want(t.Context(), []metadata.ID{anidbID(6)}, Opened, true); err != nil {
		t.Fatal(err)
	}
	if st, err := s.Status(t.Context()); err != nil || st.Waiting != 0 || len(f.got()) != 0 {
		t.Errorf("%+v, %v, asked %v", st, err, f.got())
	}
}
