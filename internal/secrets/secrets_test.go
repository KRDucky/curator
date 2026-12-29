package secrets

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/config"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
)

func TestLoadKeyCreatesThenReuses(t *testing.T) {
	dir := t.TempDir()
	k1, created, err := LoadKey(dir)
	if err != nil || !created || len(k1) != keySize {
		t.Fatalf("first LoadKey = %d bytes, created %v, %v", len(k1), created, err)
	}
	st, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("key file mode %v, want 0600", st.Mode().Perm())
	}
	k2, created, err := LoadKey(dir)
	if err != nil || created || !bytes.Equal(k1, k2) {
		t.Fatalf("second LoadKey: created %v, same %v, %v", created, bytes.Equal(k1, k2), err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".secret.key-*"))
	if len(left) > 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

func TestLoadKeyConcurrentStartsAgree(t *testing.T) {
	dir := t.TempDir()
	const n = 16
	keys := make([][]byte, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { keys[i], _, errs[i] = LoadKey(dir) })
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("LoadKey %d: %v", i, errs[i])
		}
		if !bytes.Equal(keys[i], keys[0]) {
			t.Fatalf("LoadKey %d returned a different key", i)
		}
	}
}

func TestLoadKeyRefusesBadFiles(t *testing.T) {
	for name, content := range map[string]string{
		"empty":     "",
		"not b64":   "not base64 at all!\n",
		"too short": "c2hvcnQ=\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, KeyFile)
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, _, err := LoadKey(dir)
			if err == nil || !strings.Contains(err.Error(), "not a Curator secret key") {
				t.Fatalf("LoadKey = %v, want a malformed-key error", err)
			}
			if b, _ := os.ReadFile(p); string(b) != content {
				t.Error("LoadKey changed a malformed key file; it must never replace it")
			}
		})
	}
}

func TestLoadKeyMissingDir(t *testing.T) {
	_, _, err := LoadKey(filepath.Join(t.TempDir(), "nope"))
	if err == nil || !strings.Contains(err.Error(), "CURATOR_CONFIG_DIR") {
		t.Fatalf("LoadKey = %v, want an error naming CURATOR_CONFIG_DIR", err)
	}
}

func newStore(t *testing.T, overrides config.SecretOverrides) (*Store, []byte) {
	t.Helper()
	d := dbtest.Migrated(t)
	key, _, err := LoadKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(d.Bun, key, overrides)
	if err != nil {
		t.Fatal(err)
	}
	return s, key
}

const sampleKey = "eyJhbGciOiJIUzI1NiJ9.sample-token-value"

func TestStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, nil)

	if src, err := s.Status(ctx, TMDBAPIKey); err != nil || src != NotSet {
		t.Fatalf("Status before Set = %v, %v", src, err)
	}
	_, _, err := s.Get(ctx, TMDBAPIKey)
	if !errors.Is(err, ErrNotSet) || !strings.Contains(err.Error(), "CURATOR_TMDB_API_KEY") {
		t.Fatalf("Get before Set = %v, want ErrNotSet naming the env variable", err)
	}

	if err := s.Set(ctx, TMDBAPIKey, "  "+sampleKey+"\n"); err != nil {
		t.Fatal(err)
	}
	v, src, err := s.Get(ctx, TMDBAPIKey)
	if err != nil || v != sampleKey || src != Stored {
		t.Fatalf("Get = %q, %v, %v", v, src, err)
	}

	if err := s.Set(ctx, TMDBAPIKey, "second"); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := s.Get(ctx, TMDBAPIKey); v != "second" {
		t.Fatalf("after overwrite Get = %q", v)
	}

	if err := s.Delete(ctx, TMDBAPIKey); err != nil {
		t.Fatal(err)
	}
	if src, _ := s.Status(ctx, TMDBAPIKey); src != NotSet {
		t.Fatalf("Status after Delete = %v", src)
	}
}

func TestStoreDoesNotKeepPlaintext(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, nil)
	if err := s.Set(ctx, TVDBAPIKey, sampleKey); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := s.idb.NewSelect().Table("secrets").Column("ciphertext").Where("name = ?", string(TVDBAPIKey)).Scan(ctx, &raw); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(sampleKey)) || bytes.Contains(raw, []byte("sample-token")) {
		t.Fatal("the database row holds the plaintext")
	}
	// Same value twice seals differently (random nonce).
	if err := s.Set(ctx, TVDBPIN, sampleKey); err != nil {
		t.Fatal(err)
	}
	var raw2 []byte
	_ = s.idb.NewSelect().Table("secrets").Column("ciphertext").Where("name = ?", string(TVDBPIN)).Scan(ctx, &raw2)
	if bytes.Equal(raw, raw2) {
		t.Fatal("two seals of the same value are identical")
	}
}

func TestEnvOverrideWins(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, config.SecretOverrides{"CURATOR_TVDB_PIN": "from-env"})
	if err := s.Set(ctx, TVDBPIN, "stored"); err != nil {
		t.Fatal(err)
	}
	v, src, err := s.Get(ctx, TVDBPIN)
	if err != nil || v != "from-env" || src != Env {
		t.Fatalf("Get = %q, %v, %v; want the env value", v, src, err)
	}
	if src, _ := s.Status(ctx, TVDBPIN); src != Env {
		t.Fatalf("Status = %v, want env", src)
	}
	if v, src, _ := s.Get(ctx, TVDBAPIKey); v != "" || src != NotSet {
		t.Fatalf("another secret picked up the override: %q %v", v, src)
	}
}

func TestWrongKeyAndMovedValueFail(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, nil)
	if err := s.Set(ctx, TMDBAPIKey, sampleKey); err != nil {
		t.Fatal(err)
	}

	// Copy the sealed TMDB value into the TVDB row: the name is bound in.
	if _, err := s.idb.NewRaw(`INSERT INTO secrets (name, ciphertext) SELECT ?, ciphertext FROM secrets WHERE name = ?`, string(TVDBAPIKey), string(TMDBAPIKey)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_, _, err := s.Get(ctx, TVDBAPIKey)
	if err == nil || !strings.Contains(err.Error(), "can't be decrypted") {
		t.Fatalf("moved value: Get = %v, want a decrypt error", err)
	}

	// Another install's key can't read it either, and says what to do.
	otherKey, _, _ := LoadKey(t.TempDir())
	other, err := New(s.idb, otherKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = other.Get(ctx, TMDBAPIKey)
	if err == nil || !strings.Contains(err.Error(), "enter it again") || strings.Contains(err.Error(), sampleKey) {
		t.Fatalf("wrong key: Get = %v", err)
	}
}

func TestSetRefusesBadValuesWithoutEchoingThem(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, nil)
	secret := "abc\x00" + sampleKey
	for name, v := range map[string]string{
		"empty":   "   ",
		"control": secret,
		"long":    strings.Repeat("k", MaxValueLength+1),
	} {
		err := s.Set(ctx, TMDBAPIKey, v)
		if err == nil {
			t.Errorf("%s: Set accepted it", name)
			continue
		}
		if strings.Contains(err.Error(), sampleKey) || strings.Contains(err.Error(), "kkkk") {
			t.Errorf("%s: error echoes the value: %v", name, err)
		}
	}
	if err := s.Set(ctx, Name("plex.token"), "x"); err == nil {
		t.Error("Set accepted an unknown name")
	}
}

func TestNewRejectsShortKey(t *testing.T) {
	if _, err := New(nil, make([]byte, 16), nil); err == nil {
		t.Fatal("New accepted a 16-byte key")
	}
}

func TestEveryNameHasAnEnvVar(t *testing.T) {
	seen := map[string]bool{}
	for n, env := range envVars {
		if env == "" || seen[env] {
			t.Errorf("%s: env var %q missing or reused", n, env)
		}
		seen[env] = true
	}
	for _, env := range config.SecretEnvVars {
		if !seen[env] {
			t.Errorf("config reads %s but no secret uses it", env)
		}
	}
	if len(seen) != len(config.SecretEnvVars) {
		t.Errorf("secrets use %d env vars, config reads %d", len(seen), len(config.SecretEnvVars))
	}
}

func TestLoadKeyDanglingSymlinkFailsFast(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "missing-target"), filepath.Join(dir, KeyFile)); err != nil {
		t.Skip("no symlinks here:", err)
	}
	done := make(chan error, 1)
	go func() { _, _, err := LoadKey(dir); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "points to a missing file") {
			t.Fatalf("LoadKey = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("LoadKey didn't return: it loops on a dangling link")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".secret.key-*")); len(left) > 0 {
		t.Fatalf("left %d temporary key files", len(left))
	}
	if _, err := os.Lstat(filepath.Join(dir, "missing-target")); err == nil {
		t.Fatal("LoadKey created the link target")
	}
}

func TestLoadKeyTightensMode(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := LoadKey(dir); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, KeyFile)
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadKey(dir); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", st.Mode().Perm())
	}
}

func TestLoadKeyFollowsValidSymlink(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	want, _, err := LoadKey(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, KeyFile), filepath.Join(dir, KeyFile)); err != nil {
		t.Skip("no symlinks here:", err)
	}
	got, created, err := LoadKey(dir)
	if err != nil || created || !bytes.Equal(got, want) {
		t.Fatalf("LoadKey via link: created %v, same %v, %v", created, bytes.Equal(got, want), err)
	}
}

func TestSealedForARow(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	s, err := New(nil, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	const link = "https://indexer.example/get?apikey=s3cret"
	a, b := db.NewID(), db.NewID()
	sealed := s.Seal(a, link)
	if bytes.Contains(sealed, []byte("s3cret")) || bytes.Equal(sealed, s.Seal(a, link)) {
		t.Error("not sealed, or twice the same")
	}
	if got, err := s.Unseal(a, sealed); err != nil || got != link {
		t.Errorf("%q, %v", got, err)
	}
	other, err := New(nil, bytes.Repeat([]byte{8}, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, open := range map[string]func() (string, error){
		"another row": func() (string, error) { return s.Unseal(b, sealed) },
		"another key": func() (string, error) { return other.Unseal(a, sealed) },
		"cut off":     func() (string, error) { return s.Unseal(a, sealed[:5]) },
	} {
		if got, err := open(); !errors.Is(err, ErrSealed) || got != "" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}
