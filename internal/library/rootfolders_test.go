package library

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(dbtest.Migrated(t))
}

func wantRefused(t *testing.T, err error, contains string) {
	t.Helper()
	r, ok := IsRefused(err)
	if !ok || !strings.Contains(r.Reason, contains) {
		t.Errorf("error = %v; want a refusal containing %q", err, contains)
	}
}

func TestRootFolders(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	base := t.TempDir()
	mk := func(rel string) string {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tv, anime := mk("tv"), mk("anime")

	rfTV, err := s.AddRootFolder(ctx, metadata.LibraryTV, tv+"/", false)
	if err != nil {
		t.Fatal(err)
	}
	if rfTV.Path != tv || rfTV.CreatedAt.IsZero() {
		t.Errorf("added %+v; want path %s and a created time", rfTV, tv)
	}
	if _, err := s.AddRootFolder(ctx, metadata.LibraryAnime, anime, false); err != nil {
		t.Fatal(err)
	}

	_, err = s.AddRootFolder(ctx, metadata.LibraryMovies, tv, false)
	wantRefused(t, err, "already a root folder of TV")
	_, err = s.AddRootFolder(ctx, metadata.LibraryTV, mk("tv/k-drama"), false)
	wantRefused(t, err, "is inside "+tv)
	_, err = s.AddRootFolder(ctx, metadata.LibraryMovies, base, false)
	wantRefused(t, err, "contains")

	// A symlink that leads into a root folder is the same folder.
	link := filepath.Join(base, "sneaky")
	if err := os.Symlink(filepath.Join(anime, "."), link); err != nil {
		t.Fatal(err)
	}
	_, err = s.AddRootFolder(ctx, metadata.LibraryMovies, link, false)
	wantRefused(t, err, "is inside")

	movies := filepath.Join(base, "media", "movies")
	_, err = s.AddRootFolder(ctx, metadata.LibraryMovies, movies, false)
	wantRefused(t, err, "doesn't exist")
	if _, err := s.AddRootFolder(ctx, metadata.LibraryMovies, movies, true); err != nil {
		t.Fatalf("add with create: %v", err)
	}
	if fi, err := os.Stat(movies); err != nil || !fi.IsDir() {
		t.Errorf("create didn't make %s: %v", movies, err)
	}

	file := filepath.Join(base, "file.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = s.AddRootFolder(ctx, metadata.LibraryMovies, file, true)
	wantRefused(t, err, "is a file")
	_, err = s.AddRootFolder(ctx, "music", mk("music"), false)
	if err == nil || !strings.Contains(err.Error(), "unknown library") {
		t.Errorf("unknown library: error = %v", err)
	}

	all, err := s.RootFolders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, rf := range all {
		got = append(got, string(rf.Library)+" "+rf.Path)
	}
	want := []string{"tv " + tv, "anime " + anime, "movies " + movies}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("RootFolders = %v; want %v", got, want)
	}
	only, err := s.RootFolders(ctx, metadata.LibraryAnime)
	if err != nil || len(only) != 1 || only[0].Path != anime {
		t.Errorf("RootFolders(anime) = %v, %v", only, err)
	}

	c, err := s.Confiner(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Check(filepath.Join(tv, "Show", "S01E01.mkv")); err != nil {
		t.Errorf("Confiner refused a path under a root folder: %v", err)
	}
	if _, err := c.Check(file); err == nil {
		t.Error("Confiner allowed a path outside the root folders")
	}

	if err := s.RemoveRootFolder(ctx, rfTV.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tv); err != nil {
		t.Errorf("removing a root folder touched the disk: %v", err)
	}
	wantRefused(t, s.RemoveRootFolder(ctx, rfTV.ID), "no longer exists")
	if _, err := s.AddRootFolder(ctx, metadata.LibraryTV, tv, false); err != nil {
		t.Errorf("re-adding a removed root folder: %v", err)
	}
}
