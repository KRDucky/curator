package library

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

func TestFindReleaseGroup(t *testing.T) {
	show := GroupQuery{Library: metadata.LibraryTV, Titles: []string{"Dark Matter"}, Year: 2015,
		Name:     "Dark Matter (2015) - S01E02 - Part [WEBDL-1080p][x264]",
		Episodes: []Episode{{Season: 1, Number: 2, Aired: time.Date(2015, 6, 19, 0, 0, 0, 0, time.UTC)}}}
	film := GroupQuery{Library: metadata.LibraryMovies, Titles: []string{"Some Movie"}, Year: 2015, Name: "Some Movie (2015) [Bluray-1080p]"}
	anime := GroupQuery{Library: metadata.LibraryAnime, Titles: []string{"Show Two"}, Name: "Show Two - 013 [1080p]",
		Episodes: []Episode{{Season: 2, Number: 1, Absolute: 13}}}
	named := func(q GroupQuery, name string) GroupQuery { q.Name = name; return q }
	r := "Dark.Matter.S01E02.1080p.WEB-DL.x264-GRP"
	scene := "\xdb\xdb\xdb  some art \xdb\xdb\r\n\xba Release Name : " + r + " \xba\r\n\xba Notes: re-encoded - enjoy-it \xba\r\n"
	for name, x := range map[string]struct {
		q          GroupQuery
		file, text string
		own        bool
		want       string
	}{
		"scene NFO":                          {show, "info.nfo", scene, false, "GRP"},
		"its own scene NFO":                  {show, "a.nfo", scene, true, "GRP"},
		"the NFO's own name":                 {show, r + ".nfo", "nothing of use", false, "GRP"},
		"the NFO of the season":              {show, "info.nfo", "Dark.Matter.S01.1080p.WEB-DL.x264-GRP", false, "GRP"},
		"another episode":                    {show, "info.nfo", strings.ReplaceAll(scene, "E02", "E03"), true, ""},
		"another title":                      {show, "info.nfo", strings.ReplaceAll(scene, "Dark", "Grey"), false, ""},
		"another resolution":                 {show, "info.nfo", strings.ReplaceAll(scene, "1080p", "720p"), true, ""},
		"another source":                     {show, "info.nfo", strings.ReplaceAll(scene, "WEB-DL", "BluRay"), true, ""},
		"a group that is there":              {named(show, r[:len(r)-3]+"OTHER"), "a.nfo", scene, true, ""},
		"a group named like a tag":           {named(show, r[:len(r)-3]+"DUAL"), "a.nfo", scene, true, ""},
		"prose":                              {show, "a.nfo", "S01E02 was re-encoded, thanks to the-others", true, ""},
		"labelled":                           {show, "a.nfo", "Release Group....: GRP\n", true, "GRP"},
		"labelled, but of what":              {show, "info.nfo", "Release Group....: GRP\n", false, ""},
		"labelled none":                      {show, "a.nfo", "Release Group: N/A\n", true, ""},
		"the first file name":                {show, "a.nfo", "<episodedetails><original_filename>" + r + ".mkv</original_filename></episodedetails>", true, "GRP"},
		"the first path":                     {show, "a.nfo", `<episodedetails><filenameandpath>C:\tv\` + r + `.mkv</filenameandpath></episodedetails>`, true, "GRP"},
		"a group field":                      {show, "a.nfo", "<episodedetails><releasegroup>A&amp;C</releasegroup></episodedetails>", true, "A&C"},
		"a plot":                             {show, "a.nfo", "<episodedetails><plot>" + r + "</plot></episodedetails>", true, ""},
		"a file name that isn't a release's": {show, "a.nfo", "<episodedetails><original_filename>foo-bar.mkv</original_filename></episodedetails>", true, ""},
		"a path as a group":                  {show, "a.nfo", "<episodedetails><releasegroup>../../etc</releasegroup></episodedetails>", true, ""},
		"a codec in its place":               {named(show, "Dark Matter - S01E02 [x264]"), "info.nfo", scene, false, "GRP"},
		"movie":                              {film, "info.nfo", "Some.Movie.2015.1080p.BluRay.x264-GRP", false, "GRP"},
		"movie of another year":              {film, "a.nfo", "Some.Movie.1987.1080p.BluRay.x264-GRP", true, ""},
		"fansub":                             {anime, "info.nfo", "[Subs] Show Two - 13 [1080p][WEB].mkv", false, "Subs"},
		"fansub of another episode":          {anime, "info.nfo", "[Subs] Show Two - 14 [1080p][WEB].mkv", false, ""},
		"an obfuscated file":                 {named(show, "b7f3a9c2d4e8"), "a.nfo", scene, true, "GRP"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			putTestNFO(t, dir, x.file, x.text)
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			got, note := FindReleaseGroup(x.q, []GroupNFO{{root, x.file, x.own}})
			if got.Group != x.want || note != "" || x.want != "" && got.NFO != x.file {
				t.Errorf("got %+v, %q; want %q", got, note, x.want)
			}
		})
	}

	dir := t.TempDir()
	putTestNFO(t, dir, "a.nfo", scene)
	putTestNFO(t, dir, "b.nfo", strings.ReplaceAll(scene, "GRP", "TWO"))
	if err := os.Symlink(filepath.Join(dir, "a.nfo"), filepath.Join(dir, "link.nfo")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	got, note := FindReleaseGroup(show, []GroupNFO{{root, "a.nfo", false}, {root, "b.nfo", false}})
	if got.Group != "" || !strings.Contains(note, "GRP (a.nfo), TWO (b.nfo)") {
		t.Errorf("they disagree: %+v %q", got, note)
	}
	if got, _ := FindReleaseGroup(show, []GroupNFO{{root, "a.nfo", false}, {root, "b.nfo", true}}); got.Group != "TWO" {
		t.Errorf("its own comes first: %+v", got)
	}
	if got, _ := FindReleaseGroup(show, []GroupNFO{{root, "link.nfo", true}, {root, "gone.nfo", true}}); got.Group != "" {
		t.Errorf("a link was followed: %+v", got)
	}
}

func TestWithReleaseGroup(t *testing.T) {
	for _, x := range [][2]string{
		{"Show.S01E02.1080p.WEB-DL.x264", "Show.S01E02.1080p.WEB-DL.x264-GRP"},
		{"Show (2015) - S01E02 - Part [WEBDL-1080p][x264]", "Show (2015) - S01E02 - Part [WEBDL-1080p][x264]-GRP"},
		{"Show.S01E02.1080p.WEB-DL.x264-ONE", "Show.S01E02.1080p.WEB-DL.x264-ONE"},
		{"Show - S01E02 [1080p]", "Show - S01E02 [1080p]-GRP"},
		{"", ""},
	} {
		if got := WithReleaseGroup(x[0], "GRP", metadata.LibraryTV); got != x[1] {
			t.Errorf("%q became %q", x[0], got)
		}
	}
}

// A rescan fills in what another app took out of the names, and nothing else.
func TestRescanRecoversReleaseGroups(t *testing.T) {
	f := newIdentifyFixture(t)
	dir := filepath.Join(f.tv, "The Office (US) {tvdb-73244}")
	lost, kept := "Season 01/The Office (US) - S01E01 [1080p].mkv", "Season 01/The.Office.US.S01E02.1080p.WEB-DL.x264-KEPT.mkv"
	touch(t, dir, lost, kept)
	r, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title == nil || r.Files != 2 {
		t.Fatalf("adopt: %+v, %v", r, err)
	}
	check := func(when, group, from, release string) {
		t.Helper()
		files, err := f.lib.Files(f.ctx, r.Title.ID)
		if err != nil || len(files) != 2 {
			t.Fatalf("%+v, %v", files, err)
		}
		for _, m := range files {
			var p ParsedFile
			if err := json.Unmarshal(m.Parsed, &p); err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(m.Path, kept) {
				if p.Group != "KEPT" || p.GroupFrom != "" {
					t.Errorf("%s: the group that was there is %+v", when, p)
				}
			} else if p.Group != group || p.GroupFrom != from || m.ReleaseName != release {
				t.Errorf("%s: %q from %q, %q", when, p.Group, p.GroupFrom, m.ReleaseName)
			}
		}
	}
	name := strings.TrimSuffix(filepath.Base(lost), ".mkv")
	check("adopted", "", "", name)
	putTestNFO(t, dir, "Season 01/one.nfo", "The.Office.US.S01E01.1080p.WEB-DL.x264-GRP\nThe.Office.US.S01E02.1080p.WEB-DL.x264-NEW")

	cfg, err := f.lib.NFOSettings(f.ctx, metadata.LibraryTV)
	if err != nil {
		t.Fatal(err)
	}
	for _, read := range []bool{false, true} {
		cfg.Read = read
		if err := f.lib.SetNFOSettings(f.ctx, metadata.LibraryTV, cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.RescanTitle(f.ctx, r.Title.ID); err != nil {
			t.Fatal(err)
		}
		if !read {
			check("with reading off", "", "", name)
		}
	}
	check("rescanned", "GRP", "one.nfo", name+"-GRP")
	if _, err := os.Stat(filepath.Join(dir, lost)); err != nil {
		t.Error("a rescan renamed the file")
	}
}
