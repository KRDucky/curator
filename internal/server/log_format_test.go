package server

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/logging"
	"github.com/KRDucky/curator/internal/preferences"
)

func TestLogFormatSetting(t *testing.T) {
	d := dbtest.Migrated(t)
	app := NewApplication(d, nil, nil)
	var out bytes.Buffer
	var log *slog.Logger
	log, app.LogFormat = logging.New(&out, "text", false)
	post := func(body string) (int, string) {
		t.Helper()
		return direct(t, app.preferences, http.MethodPost, body)
	}
	if code, body := direct(t, app.preferences, http.MethodGet, ""); code != 200 || !strings.Contains(body, `"log":"text"`) || !strings.Contains(body, `"logFrom":"settings"`) {
		t.Fatal(code, body)
	}
	for _, bad := range []string{`{"log":"xml"}`, `{"log":"json","guide":"trash"}`, `{"log":"json","display":{"Zone":"UTC"}}`} {
		if code, _ := post(bad); code != 400 {
			t.Error(bad, code)
		}
	}
	if code, body := post(`{"log":"json"}`); code != 200 || !strings.Contains(body, `"log":"json"`) {
		t.Fatal(code, body)
	}
	log.Info("hello")
	if !strings.Contains(out.String(), `"msg":"hello"`) {
		t.Error("not in force at once:", out.String())
	}
	if f, err := preferences.LogFormat(t.Context(), d); err != nil || f != "json" {
		t.Error("not saved", f, err)
	}
	// The compose file wins, and the page is told so.
	_, app.LogFormat = logging.New(&out, "text", true)
	if code, body := direct(t, app.preferences, http.MethodGet, ""); code != 200 || !strings.Contains(body, `"log":"text"`) || !strings.Contains(body, `"logFrom":"environment"`) {
		t.Error(code, body)
	}
	if code, body := post(`{"log":"json"}`); code != 422 || !strings.Contains(body, "CURATOR_LOG_FORMAT") {
		t.Error("saved a format that has no effect", code, body)
	}
}

func direct(t *testing.T, h func(http.ResponseWriter, *http.Request) error, method, body string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "http://nas/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if err := h(w, r); err != nil {
		t.Fatal(err)
	}
	return w.Code, w.Body.String()
}
