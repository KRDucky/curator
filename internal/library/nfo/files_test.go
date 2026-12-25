package nfo

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func movieDoc() Document {
	return Document{Records: []Record{{Kind: Movie, Title: "A fictional film", Year: 2024,
		IDs: []ProviderID{{Provider: "tmdb", Value: "123", Default: true}}}}}
}

func openTestRoot(t *testing.T) (*os.Root, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root, dir
}

func TestSidecarLifecycle(t *testing.T) {
	root, dir := openTestRoot(t)
	if err := root.Mkdir("film", 0755); err != nil {
		t.Fatal(err)
	}
	name := "film/movie.nfo"
	d := movieDoc()
	_, missing, err := ReadSidecar(root, name)
	if err != nil || missing.Exists {
		t.Fatalf("missing: %+v %v", missing, err)
	}
	first, err := WriteSidecar(root, name, d, WriteOptions{Expected: &missing})
	if err != nil || !first.Exists {
		t.Fatalf("create: %+v %v", first, err)
	}
	got, read, err := ReadSidecar(root, name)
	if err != nil || !read.equal(first) || got.Records[0].Title != d.Records[0].Title {
		t.Fatalf("read: %+v %+v %v", got, read, err)
	}
	second, err := WriteSidecar(root, name, d, WriteOptions{})
	if err != nil || !first.equal(second) {
		t.Fatalf("no-op: %+v %v", second, err)
	}
	d.Records[0].Plot = "New plot"
	if _, err := WriteSidecar(root, name, d, WriteOptions{}); !errors.Is(err, ErrProtected) {
		t.Fatalf("protected: %v", err)
	}
	third, err := WriteSidecar(root, name, d, WriteOptions{Policy: ReplaceGenerated, Expected: &first})
	if err != nil || third.SHA256 == first.SHA256 {
		t.Fatalf("regenerate: %+v %v", third, err)
	}
	if _, err := WriteSidecar(root, name, d, WriteOptions{Policy: ReplaceGenerated, Expected: &first}); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "film"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "movie.nfo" {
		t.Fatalf("temporary files left: %v %v", entries, err)
	}
}

func TestThirdPartySidecar(t *testing.T) {
	root, dir := openTestRoot(t)
	path := filepath.Join(dir, "movie.nfo")
	original := []byte("<movie><title>Personal title</title><uniqueid type=\"tmdb\">123</uniqueid><custom>keep</custom></movie>")
	if err := os.WriteFile(path, original, 0640); err != nil {
		t.Fatal(err)
	}
	d := movieDoc()
	_, before, err := ReadSidecar(root, "movie.nfo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteSidecar(root, "movie.nfo", d, WriteOptions{Policy: ReplaceGenerated, Expected: &before}); !errors.Is(err, ErrProtected) {
		t.Fatalf("third party replace: %v", err)
	}
	if _, err := WriteSidecar(root, "movie.nfo", d, WriteOptions{Policy: FillMissing}); !errors.Is(err, ErrProtected) {
		t.Fatalf("unapproved fill: %v", err)
	}
	after, err := WriteSidecar(root, "movie.nfo", d, WriteOptions{Policy: FillMissing, Expected: &before})
	if err != nil {
		t.Fatal(err)
	}
	version, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(version, []byte("<custom>keep</custom>")) ||
		!bytes.Contains(version, []byte("<year>2024</year>")) || after.Mode.Perm() != before.Mode.Perm() {
		t.Fatalf("merge: %s %+v %v", version, after, err)
	}
	edited := bytes.Replace(version, []byte("Personal title"), []byte("External edit"), 1)
	if err := os.WriteFile(path, edited, 0640); err != nil {
		t.Fatal(err)
	}
	d.Records[0].Plot = "new"
	if _, err := WriteSidecar(root, "movie.nfo", d, WriteOptions{Policy: FillMissing, Expected: &after}); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale: %v", err)
	}
	persisted, _ := os.ReadFile(path)
	if !bytes.Equal(edited, persisted) {
		t.Fatalf("external edit lost: %s", persisted)
	}
}

func TestSidecarConfinement(t *testing.T) {
	root, dir := openTestRoot(t)
	_, outside := openTestRoot(t)
	if err := os.WriteFile(filepath.Join(outside, "movie.nfo"), []byte("<movie/>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "outside")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "movie.nfo"), filepath.Join(dir, "link.nfo")); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir("dir.nfo", 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../movie.nfo", filepath.Join(outside, "movie.nfo"), "outside/movie.nfo", "link.nfo", "dir.nfo", "x/../movie.nfo", "./movie.nfo", "video.mkv"} {
		t.Run(path, func(t *testing.T) {
			if _, _, err := ReadSidecar(root, path); err == nil {
				t.Fatal("read allowed")
			}
			if _, err := WriteSidecar(root, path, movieDoc(), WriteOptions{}); err == nil {
				t.Fatal("write allowed")
			}
		})
	}
	if _, err := WriteSidecar(root, "outside/new.nfo", movieDoc(), WriteOptions{}); err == nil {
		t.Fatal("escape create allowed")
	}
	if _, err := os.Stat(filepath.Join(outside, "new.nfo")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("escape created: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(outside, "movie.nfo"))
	if err != nil || string(b) != "<movie/>" {
		t.Fatalf("outside modified %s %v", b, err)
	}
}

func TestEditedGeneratedIsProtected(t *testing.T) {
	root, dir := openTestRoot(t)
	d := movieDoc()
	b := mustEncode(t, d, Full)
	b = bytes.Replace(b, []byte("</movie>"), []byte("<custom>added by user</custom></movie>"), 1)
	if err := os.WriteFile(filepath.Join(dir, "movie.nfo"), b, 0644); err != nil {
		t.Fatal(err)
	}
	_, snapshot, err := ReadSidecar(root, "movie.nfo")
	if err != nil {
		t.Fatal(err)
	}
	d.Records[0].Title = "New title"
	if _, err = WriteSidecar(root, "movie.nfo", d, WriteOptions{Policy: ReplaceGenerated, Expected: &snapshot}); !errors.Is(err, ErrProtected) {
		t.Fatalf("modified generated: %v", err)
	}
}

func TestDiscoverAllCandidates(t *testing.T) {
	root, dir := openTestRoot(t)
	if err := os.WriteFile(filepath.Join(dir, "film.nfo"), fixture(t, "movie"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "movie.nfo"), []byte("scene release details"), 0644); err != nil {
		t.Fatal(err)
	}
	candidates, err := Discover(root, Movie, ".", "film.mkv")
	if err != nil || len(candidates) != 2 ||
		candidates[0].Path != "film.nfo" || candidates[0].Err != nil ||
		candidates[1].Path != "movie.nfo" || !errors.Is(candidates[1].Err, ErrNotMetadata) ||
		!candidates[1].Snapshot.Exists {
		t.Fatalf("candidates = %+v, %v", candidates, err)
	}
	if c, err := Discover(root, Show, ".", ""); err != nil || len(c) != 0 {
		t.Fatalf("missing sidecar: %+v %v", c, err)
	}
	if _, err := Discover(root, Movie, "x/../.", "film.mkv"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unclean directory: %v", err)
	}
}

func TestReadOnlySidecar(t *testing.T) {
	root, dir := openTestRoot(t)
	d := movieDoc()
	p := filepath.Join(dir, "movie.nfo")
	if err := os.WriteFile(p, mustEncode(t, d, Full), 0444); err != nil {
		t.Fatal(err)
	}
	_, snapshot, err := ReadSidecar(root, "movie.nfo")
	if err != nil {
		t.Fatal(err)
	}
	d.Records[0].Title = "different"
	if _, err = WriteSidecar(root, "movie.nfo", d, WriteOptions{Policy: ReplaceGenerated, Expected: &snapshot}); !errors.Is(err, ErrProtected) {
		t.Fatalf("read-only overwrite: %v", err)
	}
}

func TestDiscoverScope(t *testing.T) {
	root, dir := openTestRoot(t)
	if err := os.WriteFile(filepath.Join(dir, "film.nfo"), fixture(t, "show"), 0644); err != nil {
		t.Fatal(err)
	}
	c, err := Discover(root, Movie, ".", "film.mkv")
	if err != nil || len(c) != 1 || !errors.Is(c[0].Err, ErrConflict) || c[0].Document.Records[0].Kind != Show {
		t.Fatalf("scope conflict not surfaced: %+v %v", c, err)
	}
}

func TestCachedSidecarVersion(t *testing.T) {
	root, dir := openTestRoot(t)
	d := movieDoc()
	first, err := WriteSidecar(root, "movie.nfo", d, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := ReadSidecar(root, "movie.nfo")
	if err != nil {
		t.Fatal(err)
	}
	got, snap, err := ReadSidecarCached(root, "movie.nfo", &first, old)
	if err != nil || !snap.Equal(first) || got.Records[0].Title != d.Records[0].Title {
		t.Fatalf("cached: %+v %+v %v", got, snap, err)
	}
	d.Records[0].Title = "changed externally"
	if err := os.WriteFile(filepath.Join(dir, "movie.nfo"), mustEncode(t, d, Full), 0644); err != nil {
		t.Fatal(err)
	}
	got, snap, err = ReadSidecarCached(root, "movie.nfo", &first, old)
	if err != nil || snap.Equal(first) || got.Records[0].Title != "changed externally" {
		t.Fatalf("stale cache used: %+v %+v %v", got, snap, err)
	}
}

func TestMergeDifferentUnidentifiedTitle(t *testing.T) {
	_, err := MergeMissing([]byte("<movie><title>Another film</title></movie>"), movieDoc(), Full)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong-title fill accepted: %v", err)
	}
}

// A document stored by an older reader is read again.
func TestCachedDocumentFromOlderReader(t *testing.T) {
	root, _ := openTestRoot(t)
	snap, err := WriteSidecar(root, "movie.nfo", movieDoc(), WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	old := Document{Records: []Record{{Kind: Movie, Notes: []string{"invalid runtime number"}}}}
	got, _, err := ReadSidecarCached(root, "movie.nfo", &snap, old)
	if err != nil || len(got.Records[0].Notes) != 0 {
		t.Fatalf("old reading reused: %+v %v", got, err)
	}
}
