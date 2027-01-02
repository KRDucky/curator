package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/config"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata/anidb"
)

func TestVersionFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--version"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "curator ") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestInvalidConfigExitsWithReadableError(t *testing.T) {
	t.Setenv("DATABASE_URL", "mysql://nope")
	t.Setenv("CURATOR_PORT", "99999")
	var out, errOut bytes.Buffer
	if code := run(nil, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	for _, s := range []string{"invalid configuration", "DATABASE_URL", "CURATOR_PORT"} {
		if !strings.Contains(errOut.String(), s) {
			t.Errorf("stderr %q does not mention %q", errOut.String(), s)
		}
	}
}

func TestUnknownFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--nope"}, &out, &errOut); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
}

// runMainEnv makes the test binary act as curator itself, so
// TestSIGTERMExitsCleanly can signal a real process.
const runMainEnv = "CURATOR_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		anidb.Client = "" // tests never contact AniDB
		os.Exit(run(nil, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// TestSIGTERMExitsCleanly starts curator against a test database, waits for
// a healthy /api/v1/health, sends SIGTERM and expects exit 0 well inside
// Docker's default 10 s stop grace period.
func TestSIGTERMExitsCleanly(t *testing.T) {
	dbc := dbtest.Config(t)
	port := freePort(t)

	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(),
		runMainEnv+"=1",
		"DATABASE_URL="+dbc.URL,
		"CURATOR_BIND=127.0.0.1",
		"CURATOR_CONFIG_DIR="+t.TempDir(),
		"CURATOR_PORT="+strconv.Itoa(port),
		"CURATOR_LOG_FORMAT=json",
	)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			<-exited
		}
	})

	url := "http://127.0.0.1:" + strconv.Itoa(port) + "/api/v1/health"
	// Starting waits for the migration lock, which the tests of every package
	// on this database share. It is only tried once a second, so a busy run can
	// keep it waiting for a while.
	deadline := time.Now().Add(2 * time.Minute)
	for {
		resp, err := http.Get(url)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				if !strings.Contains(string(body), `"status":"ok"`) {
					t.Fatalf("health body %s", body)
				}
				break
			}
			t.Logf("health %d: %s", resp.StatusCode, body)
		}
		select {
		case err := <-exited:
			t.Fatalf("curator exited before it was healthy: %v\n%s", err, logs.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("not healthy in time; last error %v\n%s", err, logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}

	// This is the real app, and tests never contact AniDB: its job has to
	// run without asking anything.
	d, err := db.Open(context.Background(), dbc)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for ran := false; !ran; time.Sleep(50 * time.Millisecond) {
		var asked int
		if err := d.SQL.QueryRow("SELECT (SELECT count(*) FROM anidb_requests), EXISTS (SELECT 1 FROM jobs WHERE kind = $1 AND state = 'done')", anidb.JobQueue).Scan(&asked, &ran); err != nil {
			t.Fatal(err)
		}
		if asked > 0 {
			t.Fatal("the app under test asked AniDB")
		}
		if time.Now().After(deadline) {
			t.Fatal("the AniDB job didn't run")
		}
	}

	start := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("exit after SIGTERM: %v\n%s", err, logs.String())
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("still running 8s after SIGTERM\n%s", logs.String())
	}
	t.Logf("stopped %v after SIGTERM", time.Since(start).Round(time.Millisecond))
	for _, want := range []string{"shutting down", "http server stopped", "database closed"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, logs.String())
		}
	}
}

// TestPortInUseFailsWithAFix checks a taken port stops startup and says
// which setting to change.
func TestPortInUseFailsWithAFix(t *testing.T) {
	dbc := dbtest.Config(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg := config.Config{
		Database:  dbc,
		Bind:      netip.MustParseAddr("127.0.0.1"),
		Port:      ln.Addr().(*net.TCPAddr).Port,
		ConfigDir: t.TempDir(),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err = serve(ctx, cfg, slog.New(slog.DiscardHandler), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "CURATOR_PORT") {
		t.Fatalf("err = %v, want one naming CURATOR_PORT", err)
	}
}

func TestHealthURL(t *testing.T) {
	for bind, want := range map[string]string{
		"0.0.0.0":  "http://127.0.0.1:5500/api/v1/health",
		"::":       "http://[::1]:5500/api/v1/health",
		"10.1.2.3": "http://10.1.2.3:5500/api/v1/health",
	} {
		cfg := config.Config{Port: 5500, Bind: netip.MustParseAddr(bind)}
		if got := healthURL(cfg); got != want {
			t.Errorf("bind %s: healthURL = %q, want %q", bind, got, want)
		}
	}
}

func TestCheckHealth(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, `{"status":"failing","failing":["database"]}`)
	}))
	defer srv.Close()

	var errOut bytes.Buffer
	if code := checkHealth(srv.URL, &errOut); code != 0 {
		t.Fatalf("healthy: exit %d, stderr %q", code, errOut.String())
	}
	status = http.StatusServiceUnavailable
	if code := checkHealth(srv.URL, &errOut); code != 1 {
		t.Fatalf("failing: exit %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "database") {
		t.Errorf("stderr %q does not say which check failed", errOut.String())
	}
	srv.Close()
	if code := checkHealth(srv.URL, &errOut); code != 1 {
		t.Fatalf("server down: exit %d, want 1", code)
	}
}
