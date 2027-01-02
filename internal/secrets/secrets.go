// Package secrets stores other services' keys and passwords encrypted in the
// database (DESIGN.md "Security baseline").
//
// Values are sealed with AES-256-GCM under a key kept in
// CURATOR_CONFIG_DIR/secret.key, so a database dump or backup alone doesn't
// expose them. The secret's name is bound in as associated data, so a value
// copied to another row won't decrypt. Environment variables listed in
// config.SecretEnvVars win over stored values. Values never appear in errors
// or logs; the UI only learns whether a secret is set and where from.
package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/config"
	"github.com/KRDucky/curator/internal/db"
)

// KeyFile is the key's file name inside CURATOR_CONFIG_DIR.
const KeyFile = "secret.key"

// keySize is the AES-256 key length in bytes.
const keySize = 32

// MaxValueLength caps a stored value in bytes. Keys, tokens and passwords
// are far shorter.
const MaxValueLength = 4096

// Name identifies a secret. Only the names declared here can be stored.
type Name string

// The secrets Curator knows. These may also be set by an env variable.
const (
	TMDBAPIKey Name = "tmdb.api_key" // TMDB v3 API key or v4 read access token
	TVDBAPIKey Name = "tvdb.api_key" // TheTVDB v4 project key
	TVDBPIN    Name = "tvdb.pin"     // TheTVDB subscriber PIN, for user-supported keys
)

// The password and UDP API key of the user's AniDB account (package anidb).
const (
	AniDBPassword Name = "anidb.password"
	AniDBKey      Name = "anidb.udp_key"
)

var envVars = map[Name]string{
	TMDBAPIKey: "CURATOR_TMDB_API_KEY",
	TVDBAPIKey: "CURATOR_TVDB_API_KEY",
	TVDBPIN:    "CURATOR_TVDB_PIN",
}

// EnvVar is the environment variable that overrides the named secret.
func (n Name) EnvVar() string { return envVars[n] }

// ownedName is a secret that belongs to one row, such as an indexer.
var ownedName = regexp.MustCompile(`^(indexer|indexersource|migration|downloadclient)\.[0-9a-f]{32}\.api_key$`)

// IndexerKey names the API key of an indexer added by hand.
func IndexerKey(id uuid.UUID) Name { return ownedKey("indexer", id) }

// IndexerSourceKey names the API key of an indexer manager.
func IndexerSourceKey(id uuid.UUID) Name { return ownedKey("indexersource", id) }

// MigrationKey is removed when the import finishes.
func MigrationKey(id uuid.UUID) Name { return ownedKey("migration", id) }

// DownloadClientKey names the password or API key of a download client.
func DownloadClientKey(id uuid.UUID) Name { return ownedKey("downloadclient", id) }

func ownedKey(kind string, id uuid.UUID) Name {
	return Name(kind + "." + hex.EncodeToString(id[:]) + ".api_key")
}

func (n Name) valid() bool {
	_, ok := envVars[n]
	return ok || n == AniDBPassword || n == AniDBKey || ownedName.MatchString(string(n))
}

// Source says where a secret's value comes from.
type Source string

const (
	NotSet Source = "not set"
	Stored Source = "stored"      // encrypted in the database
	Env    Source = "environment" // an env variable, which wins over a stored value
)

// ErrNotSet means the secret has no value anywhere.
var ErrNotSet = errors.New("not set")

// Store reads and writes secrets.
type Store struct {
	idb       bun.IDB
	aead      cipher.AEAD
	overrides config.SecretOverrides
}

// New returns a store sealing values with key (from LoadKey).
func New(idb bun.IDB, key []byte, overrides config.SecretOverrides) (*Store, error) {
	if len(key) != keySize {
		return nil, fmt.Errorf("secret key is %d bytes, want %d", len(key), keySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secret key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secret key: %w", err)
	}
	return &Store{idb: idb, aead: aead, overrides: overrides}, nil
}

// With returns the store working in idb, for a secret that is saved or deleted
// together with what it belongs to.
func (s *Store) With(idb bun.IDB) *Store {
	c := *s
	c.idb = idb
	return &c
}

type row struct {
	bun.BaseModel `bun:"table:secrets"`
	Name          string    `bun:"name,pk"`
	Ciphertext    []byte    `bun:"ciphertext,notnull"`
	UpdatedAt     time.Time `bun:"updated_at,notnull"`
}

// Get returns the secret's value and where it came from. A secret with no
// value returns ErrNotSet.
func (s *Store) Get(ctx context.Context, n Name) (string, Source, error) {
	if !n.valid() {
		return "", NotSet, fmt.Errorf("unknown secret %q", n)
	}
	if v, ok := s.overrides[n.EnvVar()]; ok {
		return v, Env, nil
	}
	var r row
	err := s.idb.NewSelect().Model(&r).Where("name = ?", string(n)).Scan(ctx)
	if db.IsNoRows(err) && n.EnvVar() == "" {
		return "", NotSet, fmt.Errorf("the key or password is %w; enter it in Settings", ErrNotSet)
	}
	if db.IsNoRows(err) {
		return "", NotSet, fmt.Errorf("%s: %w; set it in Settings or with %s", n, ErrNotSet, n.EnvVar())
	}
	if err != nil {
		return "", NotSet, fmt.Errorf("read secret %s: %w", n, err)
	}
	v, err := s.open(n, r.Ciphertext)
	if err != nil {
		return "", NotSet, err
	}
	return v, Stored, nil
}

// Status says where the secret comes from without decrypting it, for the UI.
func (s *Store) Status(ctx context.Context, n Name) (Source, error) {
	if !n.valid() {
		return NotSet, fmt.Errorf("unknown secret %q", n)
	}
	if _, ok := s.overrides[n.EnvVar()]; ok {
		return Env, nil
	}
	ok, err := s.idb.NewSelect().Model((*row)(nil)).Where("name = ?", string(n)).Exists(ctx)
	if err != nil {
		return NotSet, fmt.Errorf("read secret %s: %w", n, err)
	}
	if ok {
		return Stored, nil
	}
	return NotSet, nil
}

// Set stores the value, encrypted. Surrounding spaces are dropped (pasted
// keys often carry them). An env variable for the same secret still wins.
func (s *Store) Set(ctx context.Context, n Name, value string) error {
	if !n.valid() {
		return fmt.Errorf("unknown secret %q", n)
	}
	value = strings.TrimSpace(value)
	switch {
	case value == "":
		return fmt.Errorf("%s: the value is empty; use Delete to clear it", n)
	case len(value) > MaxValueLength:
		return fmt.Errorf("%s: the value is longer than %d bytes", n, MaxValueLength)
	case strings.IndexFunc(value, unicode.IsControl) >= 0:
		return fmt.Errorf("%s: the value contains control characters", n)
	}
	r := row{Name: string(n), Ciphertext: s.seal(n, value), UpdatedAt: time.Now()}
	_, err := s.idb.NewInsert().Model(&r).
		On("CONFLICT (name) DO UPDATE").
		Set("ciphertext = EXCLUDED.ciphertext").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("store secret %s: %w", n, err)
	}
	return nil
}

// Delete removes the stored value. An env variable is unaffected.
func (s *Store) Delete(ctx context.Context, n Name) error {
	if !n.valid() {
		return fmt.Errorf("unknown secret %q", n)
	}
	if _, err := s.idb.NewDelete().Model((*row)(nil)).Where("name = ?", string(n)).Exec(ctx); err != nil {
		return fmt.Errorf("delete secret %s: %w", n, err)
	}
	return nil
}

func additionalData(n Name) []byte { return []byte("curator secret v1\x00" + string(n)) }

// seal returns nonce || ciphertext || tag.
func (s *Store) seal(n Name, value string) []byte {
	nonce := make([]byte, s.aead.NonceSize(), s.aead.NonceSize()+len(value)+s.aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err)) // never happens on supported systems
	}
	return s.aead.Seal(nonce, nonce, []byte(value), additionalData(n))
}

// ErrSealed means a value from Seal can't be read back.
var ErrSealed = errors.New("it can't be decrypted: it was saved with another " + KeyFile + ", or is damaged")

// Seal encrypts a value kept in a row of another table, such as a download
// link with a key in it. It only opens for the same row.
func (s *Store) Seal(row uuid.UUID, value string) []byte { return s.seal(rowName(row), value) }

// Unseal returns what Seal encrypted for the row, or ErrSealed.
func (s *Store) Unseal(row uuid.UUID, sealed []byte) (string, error) {
	v, err := s.open(rowName(row), sealed)
	if err != nil {
		return "", ErrSealed
	}
	return v, nil
}

func rowName(id uuid.UUID) Name { return Name("row." + hex.EncodeToString(id[:])) }

func (s *Store) open(n Name, sealed []byte) (string, error) {
	ns := s.aead.NonceSize()
	if len(sealed) < ns+s.aead.Overhead() {
		return "", fmt.Errorf("secret %s is damaged in the database; enter it again", n)
	}
	plain, err := s.aead.Open(nil, sealed[:ns], sealed[ns:], additionalData(n))
	if err != nil {
		return "", fmt.Errorf("secret %s can't be decrypted: %s in CURATOR_CONFIG_DIR isn't the key it was saved with (restored from another install?); enter it again, or restore the matching %s", n, KeyFile, KeyFile)
	}
	return string(plain), nil
}

// LoadKey reads dir/secret.key, creating it (mode 0600) on first start.
// created reports a new key, which the caller logs so the user knows to back
// it up with the config volume. A key file that exists but can't be read or
// is malformed is an error: replacing it would make every stored secret
// unreadable.
func LoadKey(dir string) (key []byte, created bool, err error) {
	p := filepath.Join(dir, KeyFile)
	key, err = readKey(p)
	if !errors.Is(err, fs.ErrNotExist) {
		return key, false, err
	}
	// Something at the path that ReadFile can't follow (a link to a missing
	// file, say a Docker secret that isn't mounted) must not be replaced.
	if _, lerr := os.Lstat(p); lerr == nil {
		// Another process may have just linked its new key into place:
		// read once more before calling it a broken link.
		if key, err = readKey(p); !errors.Is(err, fs.ErrNotExist) {
			return key, false, err
		}
		return nil, false, fmt.Errorf("%s exists but points to a missing file; fix the link or mount, or remove it to start with a new key (stored provider keys would then need entering again)", p)
	}
	return createKey(dir, p)
}

// readKey reads and checks a key file. A missing file returns an error
// wrapping fs.ErrNotExist. A key file readable by others is tightened to 0600.
func readKey(p string) ([]byte, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w; Curator needs to read its secret key: check the owner of the config volume matches PUID/PGID", p, err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(key) != keySize {
		return nil, fmt.Errorf("%s is not a Curator secret key (want %d bytes, base64); restore it from a backup, or delete it and enter provider keys and passwords again", p, keySize)
	}
	if st, err := os.Stat(p); err == nil && st.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(p, 0o600) // best effort: a read-only mount keeps its mode
	}
	return key, nil
}

func createKey(dir, p string) ([]byte, bool, error) {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil, false, fmt.Errorf("config directory %s doesn't exist; mount a volume there or set CURATOR_CONFIG_DIR", dir)
	}
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, false, fmt.Errorf("make secret key: %w", err)
	}
	// Write a temporary file, then hard-link it into place: the key appears
	// whole or not at all, and a key another process made first is kept.
	f, err := os.CreateTemp(dir, ".secret.key-*")
	if err != nil {
		return nil, false, fmt.Errorf("create %s: %w; check the config volume is writable by PUID/PGID", p, err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, werr := f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n")
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return nil, false, fmt.Errorf("write %s: %w", p, err)
	}
	if err := os.Link(tmp, p); errors.Is(err, fs.ErrExist) {
		// Another process made it first: use theirs. No retry loop: if it
		// still can't be read, say so.
		k, err := readKey(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, fmt.Errorf("%s exists but can't be read as a file; remove it or fix the link", p)
		}
		return k, false, err
	} else if err != nil {
		return nil, false, fmt.Errorf("create %s: %w", p, err)
	}
	return key, true, nil
}
