package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewWithoutDatabase(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("CURATOR_MIGRATION_KEY", "private-api-key")
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "Example"), 0755); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v3/movie" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, `[{"id":1,"title":"Example","path":"/old/Example","tmdbId":33},{"id":2,"title":"Missing","path":"/old/Missing","tmdbId":44}]`)
	}))
	defer server.Close()
	file := filepath.Join(dir, "source.json")
	if err := os.WriteFile(file, fmt.Appendf(nil, `{"app":"radarr","library":"movies","url":%q,"roots":{"/old":%q}}`, server.URL, dir), 0600); err != nil {
		t.Fatal(err)
	}
	var out, log bytes.Buffer
	if code := run([]string{"-migrate-library", file}, &out, &log); code != 0 {
		t.Fatal(log.String())
	}
	if !strings.Contains(out.String(), `"Status":"ready"`) || !strings.Contains(out.String(), `"Status":"review"`) || strings.Contains(out.String()+log.String(), "private-api-key") {
		t.Fatal("unexpected preview or leaked credentials")
	}
	if run([]string{"-apply"}, &out, &log) == 0 {
		t.Fatal("apply without source")
	}
}
