package rename_test

import (
	"context"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/naming"
	"github.com/KRDucky/curator/internal/rename"
)

// Until something is saved, each library has its first preset, which is
// TRaSH's; and saving one library's formats leaves the others alone.
func TestSettingsArePerLibrary(t *testing.T) {
	ctx, d := context.Background(), dbtest.Migrated(t)
	for _, lib := range metadata.Libraries {
		got, err := rename.ReadSettings(ctx, d, lib)
		if err != nil {
			t.Fatal(lib, err)
		}
		p := naming.Presets(lib)[0]
		if got.File != p.File || got.Folder != p.Folder || got.Season != p.Season || got.Specials != p.Specials {
			t.Errorf("%s starts with %+v, not the preset %q", lib, got, p.Name)
		}
		if errs := got.Check(lib); len(errs) > 0 {
			t.Errorf("%s: its own default is refused: %v", lib, errs)
		}
	}
	mine := rename.Settings{Folder: "{Movie Title} ({Release Year})", File: "{Movie Title} ({Release Year}) {Quality Full}"}
	if err := rename.SaveSettings(ctx, d, metadata.LibraryMovies, mine); err != nil {
		t.Fatal(err)
	}
	if got, err := rename.ReadSettings(ctx, d, metadata.LibraryMovies); err != nil || got != mine {
		t.Fatalf("saved %+v, read %+v (%v)", mine, got, err)
	}
	other, err := rename.ReadSettings(ctx, d, metadata.LibraryAnimeMovies)
	if err != nil || other.File == mine.File {
		t.Fatalf("another library changed too: %+v (%v)", other, err)
	}
}

// What can't make a usable name isn't saved, and each field says why.
func TestSettingsAreChecked(t *testing.T) {
	ctx, d := context.Background(), dbtest.Migrated(t)
	bad := rename.Settings{Folder: "{Series Title}", Season: "Season {season:00", Specials: "Specials", File: "{Series Title}"}
	errs := bad.Check(metadata.LibraryTV)
	if errs["season"] == "" || errs["file"] == "" || errs["folder"] != "" || errs["specials"] != "" {
		t.Fatalf("got %v", errs)
	}
	if err := rename.SaveSettings(ctx, d, metadata.LibraryTV, bad); err == nil {
		t.Fatal("saved formats that can't be used")
	}
	if got, err := rename.ReadSettings(ctx, d, metadata.LibraryTV); err != nil || got.File == bad.File {
		t.Fatalf("it was kept: %+v (%v)", got, err)
	}
	// Movies have no seasons.
	film := rename.Settings{Folder: "{Movie Title}", File: "{Movie Title} ({Release Year})", Season: "Season {season}"}
	if errs := film.Check(metadata.LibraryMovies); errs["season"] == "" {
		t.Fatalf("a season folder for films passed: %v", errs)
	}
	long := rename.Settings{Folder: strings.Repeat("x", 5000), Season: "{season}", Specials: "S", File: "S{season:00}E{episode:00}"}
	if errs := long.Check(metadata.LibraryTV); errs["folder"] == "" {
		t.Fatal("a format of 5,000 characters passed")
	}
}

// The preview on the page is made up of samples, so it says the same each time
// and needs no library.
func TestSample(t *testing.T) {
	for _, lib := range metadata.Libraries {
		s, err := rename.ReadSettings(context.Background(), dbtest.Migrated(t), lib)
		if err != nil {
			t.Fatal(err)
		}
		one, err := s.Sample(lib)
		if err != nil || len(one) == 0 {
			t.Fatalf("%s: %v %v", lib, one, err)
		}
		two, _ := s.Sample(lib)
		if strings.Join(one, "\n") != strings.Join(two, "\n") {
			t.Fatalf("%s: %v, then %v", lib, one, two)
		}
		series := lib.Kind() == metadata.Series
		tag := map[bool]string{true: "[tvdbid-", false: "[tmdbid-"}[series]
		if !strings.Contains(strings.Split(one[0], "/")[0], tag) {
			t.Errorf("%s: the folder of %q isn't tagged", lib, one[0])
		}
		if got := strings.Count(one[0], "/"); series && got != 2 || !series && got != 1 {
			t.Errorf("%s: %q hasn't the folders it should have", lib, one[0])
		}
	}
}
