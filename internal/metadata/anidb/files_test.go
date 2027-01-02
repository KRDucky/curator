package anidb

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/secrets"
)

func TestED2K(t *testing.T) {
	sum := func(b []byte) (string, error) {
		h, n, err := ed2k(t.Context(), bytes.NewReader(b))
		if err == nil && n != int64(len(b)) {
			t.Errorf("read %d of %d bytes", n, len(b))
		}
		return h, err
	}
	// The MD4 examples of RFC 1320, and openssl for the one of two chunks.
	for in, want := range map[string]string{"abc": "a448017aaf21d8525fc10ae87aa6729d", "message digest": "d9130a8164549fe818874806e1c7014b"} {
		if got, err := sum([]byte(in)); got != want || err != nil {
			t.Errorf("ed2k(%q) = %s %v; want %s", in, got, err, want)
		}
	}
	if got, err := sum(make([]byte, ed2kChunk+1)); got != "06329e9dba1373512c06386fe29e3c65" || err != nil {
		t.Errorf("two chunks = %s %v", got, err)
	}
	for _, n := range []int{0, ed2kChunk} {
		if _, err := sum(make([]byte, n)); !errors.Is(err, ErrSize) {
			t.Errorf("%d bytes: %v; want ErrSize", n, err)
		}
	}
}

// fakeUDP plays AniDB's UDP API.
type fakeUDP struct {
	t    *testing.T
	conn net.PacketConn

	mu      sync.Mutex
	seen    []string // commands, without tags
	ports   map[string]bool
	aes     *[md5.Size]byte
	answers map[string]string // by command: replaces the usual answer; "" stays silent
	files   map[string]int    // by hash
}

func (f *fakeUDP) set(command, answer string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[command] = answer
}
func (f *fakeUDP) unset(command string) { f.mu.Lock(); defer f.mu.Unlock(); delete(f.answers, command) }
func (f *fakeUDP) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.seen
	f.seen = nil
	return out
}

func (f *fakeUDP) serve() {
	buf := make([]byte, 4096)
	for {
		n, from, err := f.conn.ReadFrom(buf)
		if err != nil {
			return
		}
		f.mu.Lock()
		p := buf[:n]
		if f.aes != nil {
			if plain, ok := decrypt(*f.aes, p); ok {
				p = plain
			}
		}
		name, rest, _ := strings.Cut(string(p), " ")
		q := url.Values{}
		for kv := range strings.SplitSeq(strings.ReplaceAll(rest, "&amp;", "%26"), "&") {
			k, v, _ := strings.Cut(kv, "=")
			q.Set(k, strings.ReplaceAll(v, "%26", "&"))
		}
		tag := q.Get("tag")
		q.Del("tag")
		f.seen = append(f.seen, name+" "+q.Encode())
		f.ports[from.String()] = true
		key := f.aes
		answer, custom := f.answers[name]
		switch {
		case custom:
		case name == "ENCRYPT":
			k := md5.Sum([]byte("udpkey" + "salty"))
			f.aes = &k
			answer = "209 salty ENCRYPTION ENABLED"
		case name == "AUTH" && q.Get("pass") == "p&ss":
			answer = "200 s3ss LOGIN ACCEPTED"
		case name == "AUTH":
			answer = "500 LOGIN FAILED"
		case name == "FILE" && f.files[q.Get("ed2k")] > 0:
			answer = fmt.Sprintf("220 FILE\n99|%d\n", f.files[q.Get("ed2k")])
		case name == "FILE":
			answer = "320 NO SUCH FILE"
		case name == "LOGOUT":
			answer = "203 LOGGED OUT"
			f.aes = nil // this answer still goes out encrypted
		}
		f.mu.Unlock()
		if answer == "" {
			continue
		}
		// An answer to something older comes first now and then.
		_, _ = f.conn.WriteTo([]byte("old 320 NO SUCH FILE"), from)
		out := []byte(tag + " " + answer)
		if strings.HasPrefix(answer, "555") {
			out = []byte(answer)
		} else if key != nil {
			out = encrypt(*key, out)
		}
		_, _ = f.conn.WriteTo(out, from)
	}
}

func fileFixture(t *testing.T) (*Service, *fakeUDP, *clock, *db.DB, string) {
	t.Helper()
	d := dbtest.Migrated(t)
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeUDP{t: t, conn: conn, answers: map[string]string{}, ports: map[string]bool{}, files: map[string]int{}}
	go f.serve()
	t.Cleanup(func() { _ = conn.Close() })
	free, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.LocalAddr().(*net.UDPAddr).Port
	_ = free.Close()
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	s := New(Config{DB: d, Store: metadata.NewStore(d), Secrets: keys, UDPAddr: conn.LocalAddr().String(), Now: c.now})
	s.udpGap, s.udpWait = time.Millisecond, 200*time.Millisecond
	set(t, s, FileSettings{Username: ptr("Someone"), Password: ptr("p&ss"), Client: ptr("myudp"), ClientVersion: ptr(2), Port: &port, Mode: ptr(FilesUnsure)})
	return s, f, c, d, t.TempDir()
}

func ptr[T any](v T) *T { return &v }

func set(t *testing.T, s *Service, in FileSettings) {
	t.Helper()
	if err := s.SetFileSettings(t.Context(), in); err != nil {
		t.Fatal(err)
	}
}

func file(t *testing.T, dir, content string) string {
	t.Helper()
	p := filepath.Join(dir, content+".mkv")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const abc = "a448017aaf21d8525fc10ae87aa6729d"

func TestAnimeOfFile(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprintf("encrypted %v", encrypted), func(t *testing.T) {
			s, f, _, _, dir := fileFixture(t)
			ctx := t.Context()
			f.mu.Lock()
			f.files[abc] = 17617
			f.mu.Unlock()
			if encrypted {
				set(t, s, FileSettings{Key: ptr("udpkey")})
			}
			known, other := file(t, dir, "abc"), file(t, dir, "other")
			if aid, err := s.AnimeOfFile(ctx, known); aid != 17617 || err != nil {
				t.Fatalf("known file = %d %v", aid, err)
			}
			if aid, err := s.AnimeOfFile(ctx, other); aid != 0 || err != nil {
				t.Fatalf("unknown file = %d %v", aid, err)
			}
			s.EndFiles(ctx)
			got := strings.Join(f.took(), "\n")
			auth := "AUTH client=myudp&clientver=2&enc=UTF8&pass=p%26ss&protover=3&user=someone"
			if encrypted {
				auth = "ENCRYPT type=1&user=someone\n" + auth
			}
			// Nothing but the hash and size leaves about a file.
			want := auth + "\nFILE amask=00000000&ed2k=" + abc + "&fmask=4000000000&s=s3ss&size=3\nFILE "
			if !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "\nLOGOUT s=s3ss") || strings.Count(got, "\n") != strings.Count(want, "\n")+1 {
				t.Errorf("asked\n%s\nwant\n%s", got, want)
			}
			// Answers are kept, for a copy of the file too.
			if aid, err := s.AnimeOfFile(ctx, known); aid != 17617 || err != nil {
				t.Errorf("again = %d %v", aid, err)
			}
			if err := os.Mkdir(filepath.Join(dir, "copy"), 0o755); err != nil {
				t.Fatal(err)
			}
			if aid, err := s.AnimeOfFile(ctx, file(t, filepath.Join(dir, "copy"), "abc")); aid != 17617 || err != nil {
				t.Errorf("copy = %d %v", aid, err)
			}
			if seen := f.took(); len(seen) != 0 {
				t.Errorf("asked again: %v", seen)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.ports) != 1 {
				t.Errorf("used ports %v; AniDB wants one", f.ports)
			}
		})
	}
}

func TestFileCheckPauses(t *testing.T) {
	paused := func(t *testing.T, err error, why string) time.Time {
		t.Helper()
		var p *Paused
		if !errors.As(err, &p) || !strings.Contains(p.Reason, why) {
			t.Fatalf("error %v; want a pause for %q", err, why)
		}
		if strings.Contains(p.Reason, "p&ss") {
			t.Errorf("the reason has the password: %s", p.Reason)
		}
		return p.Until
	}
	t.Run("ban", func(t *testing.T) {
		s, f, c, _, dir := fileFixture(t)
		p := file(t, dir, "abc")
		f.set("FILE", "555 BANNED\nflooding")
		_, err := s.AnimeOfFile(t.Context(), p)
		if until := paused(t, err, "Banned"); until.Sub(c.now()) != day {
			t.Errorf("first ban lasts until %s", until)
		}
		f.took()
		c.add(23 * time.Hour)
		set(t, s, FileSettings{Password: ptr("p&ss")})
		_, err = s.AnimeOfFile(t.Context(), p)
		paused(t, err, "Banned")
		if seen := f.took(); len(seen) != 0 {
			t.Errorf("asked during a ban: %v", seen)
		}
		c.add(2 * time.Hour)
		_, err = s.AnimeOfFile(t.Context(), p)
		if until := paused(t, err, "Banned"); until.Sub(c.now()) != 2*day {
			t.Errorf("second ban lasts until %s", until)
		}
	})
	t.Run("login", func(t *testing.T) {
		s, f, _, _, dir := fileFixture(t)
		p := file(t, dir, "abc")
		set(t, s, FileSettings{Password: ptr("wrong")})
		_, err := s.AnimeOfFile(t.Context(), p)
		paused(t, err, "check the user name and password")
		f.took()
		set(t, s, FileSettings{Mode: ptr(FilesAll), Username: ptr("someone"), Password: ptr("wrong"), Client: ptr("myudp"), ClientVersion: ptr(2)})
		_, err = s.AnimeOfFile(t.Context(), p)
		paused(t, err, "check the user name and password")
		if seen := f.took(); len(seen) != 0 {
			t.Errorf("tried a refused login again: %v", seen)
		}
		set(t, s, FileSettings{Password: ptr("p&ss")})
		if _, err = s.AnimeOfFile(t.Context(), p); err != nil {
			t.Errorf("after correcting the password: %v", err)
		}
	})
	t.Run("login after bans", func(t *testing.T) {
		s, f, c, _, dir := fileFixture(t)
		p := file(t, dir, "abc")
		f.set("FILE", "555 BANNED\nflooding")
		for range 3 {
			_, err := s.AnimeOfFile(t.Context(), p)
			c.add(paused(t, err, "Banned").Sub(c.now()) + time.Second)
		}
		f.set("AUTH", "500 LOGIN FAILED")
		_, err := s.AnimeOfFile(t.Context(), p)
		if until := paused(t, err, "check the user name and password"); until.Sub(c.now()) != day {
			t.Errorf("a refused login waits %s; want a day", until.Sub(c.now()))
		}
		// Simulate a crash after reserving the retry but before its answer.
		set(t, s, FileSettings{Password: ptr("changed")})
		if err := s.mayAsk(t.Context()); err != nil {
			t.Fatal(err)
		}
		set(t, s, FileSettings{Password: ptr("another")})
		_, err = s.AnimeOfFile(t.Context(), p)
		if until := paused(t, err, "Banned"); until.Sub(c.now()) != 4*day {
			t.Errorf("lost the reserved ban after login: %s", until)
		}
	})
	for _, tc := range []struct {
		kind, answer, reason string
		wait                 time.Duration
	}{
		{"ban", "555 BANNED", "Banned", day},
		{"failure", "600 INTERNAL SERVER ERROR", "600", failWait},
	} {
		t.Run("correct login after "+tc.kind, func(t *testing.T) {
			s, f, c, _, dir := fileFixture(t)
			ctx := t.Context()
			defer s.EndFiles(ctx)
			p := file(t, dir, "abc")
			f.set("FILE", tc.answer)
			_, err := s.AnimeOfFile(ctx, p)
			until := paused(t, err, tc.reason)
			set(t, s, FileSettings{Password: ptr("wrong")})
			_, err = s.AnimeOfFile(ctx, p)
			if !paused(t, err, tc.reason).Equal(until) {
				t.Fatal("changing the password moved the pause")
			}
			c.add(until.Sub(c.now()) + time.Second)
			_, err = s.AnimeOfFile(ctx, p)
			paused(t, err, "check the user name and password")
			set(t, s, FileSettings{Password: ptr("p&ss")})

			// The one try is refused again. The earlier counter still counts.
			_, err = s.AnimeOfFile(ctx, p)
			until = paused(t, err, tc.reason)
			if until.Sub(c.now()) != 2*tc.wait {
				t.Fatalf("after correcting the password, waited %v", until.Sub(c.now()))
			}
			f.unset("FILE")
			c.add(2*tc.wait + time.Second)
			if _, err := s.AnimeOfFile(ctx, p); err != nil {
				t.Fatal(err)
			}
			st, err := s.udpState(ctx, s.db, "")
			if err != nil || st.Bans != 0 || st.Failures != 0 || st.PausedUntil != nil || st.PauseKind != "" || st.PauseReason != "" {
				t.Errorf("after an answer: %+v %v", st, err)
			}
		})
	}
	t.Run("silence", func(t *testing.T) {
		s, f, c, _, dir := fileFixture(t)
		p := file(t, dir, "abc")
		f.set("AUTH", "")
		_, err := s.AnimeOfFile(t.Context(), p)
		if until := paused(t, err, "didn't answer"); until.Sub(c.now()) != failWait {
			t.Errorf("waits until %s", until)
		}
		if seen := f.took(); len(seen) != 1 {
			t.Errorf("sent %v; want one try", seen)
		}
		c.add(failWait + time.Second)
		f.unset("AUTH")
		if _, err = s.AnimeOfFile(t.Context(), p); err != nil {
			t.Errorf("after the pause: %v", err)
		}
		st, err := s.FileStatus(t.Context())
		if err != nil || st.PausedUntil != nil || st.Used != 1 {
			t.Errorf("status = %+v %v", st, err)
		}
	})
	t.Run("session ended", func(t *testing.T) {
		s, f, _, _, dir := fileFixture(t)
		f.set("FILE", "506 INVALID SESSION")
		_, err := s.AnimeOfFile(t.Context(), file(t, dir, "abc"))
		paused(t, err, "ended the session")
		if seen := f.took(); len(seen) != 4 { // one new login, then it stops
			t.Errorf("sent %v", seen)
		}
	})
	t.Run("ban of the HTTP API", func(t *testing.T) {
		s, f, c, d, dir := fileFixture(t)
		if _, err := d.Bun.ExecContext(t.Context(), "UPDATE anidb_state SET bans = 1, paused_until = ?, pause_reason = 'AniDB answered Banned'", c.now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		_, err := s.AnimeOfFile(t.Context(), file(t, dir, "abc"))
		paused(t, err, "Banned")
		if seen := f.took(); len(seen) != 0 {
			t.Errorf("asked during a ban: %v", seen)
		}
	})
	t.Run("daily limit", func(t *testing.T) {
		s, f, c, d, dir := fileFixture(t)
		if _, err := d.Bun.ExecContext(t.Context(), `INSERT INTO anidb_files (path, size, modified_at, ed2k, aid, asked_at)
			SELECT 'f' || n, n, now(), md5(n::text), 0, ?::timestamptz + n * interval '1 second' FROM generate_series(1, ?) n`, c.now().Add(-time.Hour), MaxFilesPerDay); err != nil {
			t.Fatal(err)
		}
		_, err := s.AnimeOfFile(t.Context(), file(t, dir, "abc"))
		if until := paused(t, err, "in the last 24 hours"); until.Sub(c.now()) != 23*time.Hour+time.Second {
			t.Errorf("full until %s", until)
		}
		if seen := f.took(); len(seen) != 0 {
			t.Errorf("asked over the limit: %v", seen)
		}
	})
}

func TestUDPPace(t *testing.T) {
	s, _, _, _, _ := fileFixture(t)
	s.now = time.Now
	s.udpGap = 150 * time.Millisecond
	start := time.Now()
	for range 3 {
		if err := s.pace(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took < 290*time.Millisecond {
		t.Errorf("three packets went out within %s", took)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.pace(ctx); err == nil {
		t.Error("a stopped check still sends")
	}
}

func TestFileSettings(t *testing.T) {
	s, _, _, d, _ := fileFixture(t)
	ctx := t.Context()
	st, err := s.FileStatus(ctx)
	if err != nil || st.Mode != FilesUnsure || st.Username != "Someone" || !st.HasPassword || st.HasKey || st.Problem != "" {
		t.Fatalf("status = %+v %v", st, err)
	}
	if strings.Contains(fmt.Sprintf("%+v", st), "p&ss") {
		t.Error("the status has the password")
	}
	var stored []byte
	if err := d.Bun.NewRaw("SELECT ciphertext FROM secrets WHERE name = 'anidb.password'").Scan(ctx, &stored); err != nil || bytes.Contains(stored, []byte("p&ss")) {
		t.Errorf("the password isn't encrypted: %v", err)
	}
	for want, in := range map[error]FileSettings{
		ErrFileMode: {Mode: ptr(FileMode("always"))},
		ErrPort:     {Port: ptr(80)},
		ErrClient:   {Client: ptr("My Client"), ClientVersion: ptr(1)},
		ErrUsername: {Password: ptr("a\nb")},
		ErrAccount:  {Mode: ptr(FilesAll), Username: ptr("")},
	} {
		if err := s.SetFileSettings(ctx, in); !errors.Is(err, want) {
			t.Errorf("SetFileSettings(%+v) = %v; want %v", in, err, want)
		}
	}
	// Without its account the check is off.
	set(t, s, FileSettings{Password: ptr("")})
	if mode, why, err := s.FileMode(ctx); mode != FilesOff || why != "" || err != nil {
		t.Errorf("mode without a password = %s %q %v", mode, why, err)
	}
	set(t, s, FileSettings{Password: ptr("x"), Mode: ptr(FilesAll)})
	if err := s.SetSettings(ctx, Settings{Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if mode, _, err := s.FileMode(ctx); mode != FilesOff || err != nil {
		t.Errorf("mode with AniDB off = %s %v", mode, err)
	}
}

// The path was checked before; a link put there since isn't followed.
func TestAnimeOfFileFollowsNoLink(t *testing.T) {
	s, f, _, _, dir := fileFixture(t)
	link := filepath.Join(dir, "link.mkv")
	if err := os.Symlink(file(t, dir, "abc"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AnimeOfFile(t.Context(), link); err == nil {
		t.Error("read a file through a link")
	}
	if _, err := s.AnimeOfFile(t.Context(), dir); err == nil {
		t.Error("read a folder")
	}
	if seen := f.took(); len(seen) != 0 {
		t.Errorf("asked AniDB: %v", seen)
	}
}
