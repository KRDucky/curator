package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata/anidb"
	"github.com/KRDucky/curator/internal/secrets"
)

func TestAniDBSettings(t *testing.T) {
	d := dbtest.Migrated(t)
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplication(d, nil, nil)
	a.AniDB = anidb.New(anidb.Config{DB: d, Secrets: keys})
	var body string
	call := func(send string, code int) (st struct {
		anidb.Status
		Files anidb.FileStatus
	}) {
		t.Helper()
		method := "GET"
		if send != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/api/v1/anidb", strings.NewReader(send))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if err := a.anidb(w, r); err != nil {
			t.Fatal(err)
		}
		if w.Code != code {
			t.Fatalf("%s: %d %s", send, w.Code, w.Body)
		}
		if body = w.Body.String(); code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
				t.Fatal(err)
			}
		}
		return st
	}
	if st := call("", 200); !st.Enabled || st.DailyCap != 200 || st.MaxCap != 200 || st.Ready || !strings.Contains(st.Problem, "registration") {
		t.Errorf("at first: %+v", st)
	}
	if _, err := d.Bun.NewRaw("UPDATE anidb_state SET paused_until = now() + interval '5 hours', bans = 1, pause_reason = 'Banned'").Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	// One setting leaves the other alone, and neither lifts a pause.
	call(`{"enabled":false}`, 200)
	call(`{"dailyCap":50}`, 200)
	for _, bad := range []string{`{"dailyCap":201}`, `{"dailyCap":0}`, `{"enabled":true,"dailyCap":-1}`} {
		call(bad, 422)
	}
	if st := call("", 200); st.Enabled || st.DailyCap != 50 || st.PausedUntil == nil || st.PauseReason != "Banned" {
		t.Errorf("after saving: %+v", st)
	}
	if st := call(`{"client":" MyClient ","clientVersion":2}`, 200); st.Client != "myclient" || st.ClientVersion != 2 || !st.Ready || st.PausedUntil == nil || st.DailyCap != 50 {
		t.Errorf("own client: %+v", st)
	}
	for _, bad := range []string{`{"client":"my client","clientVersion":2}`, `{"client":"mine"}`, `{"clientVersion":3}`, `{"dailyCap":60,"client":"mine","clientVersion":0}`} {
		call(bad, 422)
	}
	if st := call("", 200); st.Client != "myclient" || st.ClientVersion != 2 || st.DailyCap != 50 {
		t.Errorf("a refused change was saved: %+v", st)
	}
	if st := call(`{"client":""}`, 200); st.Client != "" || st.ClientVersion != 0 || st.Ready {
		t.Errorf("back to Curator's: %+v", st)
	}

	// The file check has settings of its own, with an account that never comes back.
	if st := call("", 200); st.Files.Mode != anidb.FilesOff || st.Files.HasPassword || st.Files.Problem == "" {
		t.Errorf("file check at first: %+v", st.Files)
	}
	for _, bad := range []string{`{"files":{"mode":"all"}}`, `{"files":{"mode":"always"}}`, `{"files":{"port":80}}`, `{"files":{"client":"no good","clientVersion":1}}`} {
		call(bad, 422)
	}
	call(`{"enabled":true,"files":{"mode":"off"}}`, 400)
	st := call(`{"files":{"mode":"unsure","username":"someone","password":"hunter22","key":"udp-key-1","client":" MyUDP ","clientVersion":1}}`, 200)
	if f := st.Files; f.Mode != anidb.FilesUnsure || !f.HasPassword || !f.HasKey || f.Client != "myudp" || f.Problem != "" || st.Enabled {
		t.Errorf("file check saved: %+v", st)
	}
	if strings.Contains(body, "hunter22") || strings.Contains(body, "udp-key-1") {
		t.Errorf("a secret came back: %s", body)
	}

	// Only jobs waiting for this login should move, and only on a change.
	ctx := t.Context()
	until := time.Now().Add(24 * time.Hour).Truncate(time.Microsecond)
	if _, err := d.Bun.ExecContext(ctx, `UPDATE anidb_udp SET pause_kind = 'login',
		pause_reason = 'refused login', paused_until = ?`, until); err != nil {
		t.Fatal(err)
	}
	id, err := jobs.Enqueue(ctx, d.Bun, library.JobCheckFiles, nil, jobs.RunAt(until))
	if err != nil {
		t.Fatal(err)
	}
	later := until.Add(time.Hour)
	other, err := jobs.Enqueue(ctx, d.Bun, library.JobCheckFiles, nil, jobs.RunAt(later))
	if err != nil {
		t.Fatal(err)
	}
	if st := call(`{"files":{"port":45679}}`, 200); st.Files.PausedUntil == nil {
		t.Fatal("a port change lifted the login pause")
	}
	var at time.Time
	if err := d.Bun.NewRaw("SELECT run_at FROM jobs WHERE id = ?", id).Scan(ctx, &at); err != nil || !at.Equal(until) {
		t.Fatalf("login job after port change: %v %v", at, err)
	}
	if st := call(`{"files":{"password":"corrected"}}`, 200); st.Files.PausedUntil != nil {
		t.Fatal("changing the password left the login pause")
	}
	var due bool
	if err := d.Bun.NewRaw("SELECT state = 'pending' AND run_at <= now() FROM jobs WHERE id = ?", id).Scan(ctx, &due); err != nil || !due {
		t.Errorf("original job due: %v %v", due, err)
	}
	if err := d.Bun.NewRaw("SELECT run_at FROM jobs WHERE id = ?", other).Scan(ctx, &at); err != nil || !at.Equal(later) {
		t.Errorf("unrelated job: %v %v", at, err)
	}
}
