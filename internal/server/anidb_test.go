package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata/anidb"
)

func TestAniDBSettings(t *testing.T) {
	d := dbtest.Migrated(t)
	a := NewApplication(d, nil, nil)
	a.AniDB = anidb.New(anidb.Config{DB: d})
	call := func(body string, code int) (st anidb.Status) {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/api/v1/anidb", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if err := a.anidb(w, r); err != nil {
			t.Fatal(err)
		}
		if w.Code != code {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		if code == 200 {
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
}
