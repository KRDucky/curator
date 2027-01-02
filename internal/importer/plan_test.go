package importer

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/search"
)

// write makes files, each holding its own path, and returns the folder.
func write(t *testing.T, dir string, names ...string) string {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// shelf is a world with a series of 3 episodes and a movie in real folders.
type shelf struct {
	*world
	tv, movies, drop string
	show, film       library.Title
	eps              []library.Episode
}

func newShelf(t *testing.T) *shelf {
	w := newWorld(t)
	base := t.TempDir()
	s := &shelf{world: w, tv: filepath.Join(base, "tv"), movies: filepath.Join(base, "movies"), drop: filepath.Join(base, "drop")}
	for _, d := range []string{s.tv, s.movies, s.drop} {
		w.must(os.Mkdir(d, 0o755))
	}
	for lib, dir := range map[metadata.Library]string{metadata.LibraryTV: s.tv, metadata.LibraryMovies: s.movies} {
		_, err := w.lib.AddRootFolder(w.ctx, lib, dir, false)
		w.must(err)
	}
	add := func(lib metadata.Library, dir, name string, id metadata.ID) library.Title {
		item, err := w.meta.Resolve(w.ctx, lib.Kind(), []metadata.ID{id}, string(id.Provider))
		w.must(err)
		ti, err := w.lib.AddTitle(w.ctx, library.NewTitle{Library: lib, Item: item, Source: id, Name: name, Year: 2015, Path: filepath.Join(dir, name+" (2015)")})
		w.must(err)
		return ti
	}
	s.mapped(s.drop)
	s.show = add(metadata.LibraryTV, s.tv, "Dark Matter", metadata.ID{Provider: metadata.TVDB, Value: "292174"})
	s.film = add(metadata.LibraryMovies, s.movies, "Some Movie", metadata.ID{Provider: metadata.TMDB, Value: "77"})
	se := metadata.Season{Number: 1}
	for i := range 3 {
		se.Episodes = append(se.Episodes, metadata.Episode{SourceID: strconv.Itoa(i + 1), Season: 1, Number: i + 1, Name: "Part", Aired: w.now.AddDate(0, 0, i-30), Runtime: 45})
	}
	_, err := w.lib.SyncEpisodes(w.ctx, s.show, []metadata.Season{se}, library.TrackAll, w.now)
	w.must(err)
	s.eps, err = w.lib.Episodes(w.ctx, s.show.ID)
	w.must(err)
	return s
}

// grab is a finished download of a title, with its files in a folder.
func (s *shelf) grab(t library.Title, release string, eps []uuid.UUID, files ...string) search.Download {
	s.Helper()
	id := s.add(release, profile.Usenet)
	if eps == nil {
		eps = []uuid.UUID{}
	}
	s.exec("UPDATE downloads SET title_id = ?, title_name = ?, library = ?, release_name = ?, state = 'importing', path = ? WHERE id = ?",
		t.ID, t.Name, t.Library, release, write(s.T, filepath.Join(s.drop, release), files...), id)
	s.exec("UPDATE downloads SET episodes = ?::jsonb WHERE id = ?", idsJSON(eps), id)
	d := s.get(id)
	s.client.items[release] = downloadclient.Item{ID: release, State: downloadclient.Completed, Path: d.Path}
	return d
}

// have records a file that is on the shelf already.
func (s *shelf) have(t library.Title, rel, release string, eps ...uuid.UUID) uuid.UUID {
	s.Helper()
	write(s.T, t.Path, rel)
	st, err := os.Stat(filepath.Join(t.Path, rel))
	s.must(err)
	f, err := s.lib.AddFile(s.ctx, library.NewFile{TitleID: t.ID, Path: filepath.Join(t.Path, rel), Size: st.Size(), ModifiedAt: st.ModTime(), ReleaseName: release, Method: library.ImportAdopted, Episodes: eps,
		Parsed: library.ReadSeriesFile("", release+".mkv", false).Parsed})
	s.must(err)
	return f.ID
}

func (s *shelf) ep(n ...int) (out []uuid.UUID) {
	for _, i := range n {
		out = append(out, s.eps[i-1].ID)
	}
	return out
}

func rel(ep, src string) string { return "Dark.Matter." + ep + ".1080p." + src + ".x264-GRP" }

// mapped sets the folder that the clients' downloads are mapped to.
func (s *shelf) mapped(dir string) {
	for i := range s.client.list {
		s.client.list[i].Settings.Mappings = []downloadclient.Mapping{{Remote: dir, Local: dir}}
	}
}

func (s *shelf) plan(d search.Download) plan {
	s.Helper()
	p, err := s.prepare(s.ctx, d)
	s.must(err)
	return p
}

// goes compares where files would go, as "name -> path inside the library".
func (s *shelf) goes(p plan, want ...string) {
	s.Helper()
	var got []string
	for _, f := range p.Files {
		got = append(got, filepath.Base(f.Source)+" -> "+f.Target)
	}
	slices.Sort(got)
	slices.Sort(want)
	if p.Problem != "" || !slices.Equal(got, want) {
		s.Errorf("problem %q\n got %q\nwant %q", p.Problem, got, want)
	}
}

func (s *shelf) stops(p plan, why string) {
	s.Helper()
	if len(p.Files) != 0 || !strings.Contains(p.Problem, why) {
		s.Errorf("problem %q with %d files, want %q", p.Problem, len(p.Files), why)
	}
}

func TestPlanEpisode(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	p := s.plan(s.grab(s.show, r, s.ep(2), r+".mkv", "sample/"+r+"-sample.mkv", r+".nfo", r+".en.srt"))
	s.goes(p, r+".mkv -> Dark Matter (2015)/Season 01/"+r+".mkv", r+".en.srt -> Dark Matter (2015)/Season 01/"+r+".en.srt")
	for _, f := range p.Files {
		if f.Kind == kindVideo && (!slices.Equal(f.Episodes, s.ep(2)) || f.ReleaseName != r || f.Parsed.Quality != "webdl-1080p") {
			t.Errorf("%+v", f)
		}
	}
	if _, err := os.Stat(s.show.Path); !os.IsNotExist(err) {
		t.Error("planning touched the library")
	}
}

// The only video of a release may have any name; the release says what it is.
func TestPlanObfuscated(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	s.goes(s.plan(s.grab(s.show, r, s.ep(2), "b7f3a9c2d4e8.mkv")), "b7f3a9c2d4e8.mkv -> Dark Matter (2015)/Season 01/"+r+".mkv")
	m := "Some.Movie.2015.1080p.BluRay.x264-GRP"
	s.goes(s.plan(s.grab(s.film, m, nil, "grp-smv1080.mkv")), "grp-smv1080.mkv -> Some Movie (2015)/"+m+".mkv")
}

// What a file says about itself comes before what the release claimed.
func TestPlanContradicted(t *testing.T) {
	s := newShelf(t)
	for name, x := range map[string]struct{ release, file, why string }{
		"title":   {rel("S01E02", "WEB-DL.a"), "Other.Show.S01E02.1080p.WEB-DL-GRP.mkv", "isn't a known name of Dark Matter"},
		"episode": {rel("S01E02", "WEB-DL.b"), rel("S01E03", "WEB-DL") + ".mkv", "S01E03"},
	} {
		t.Run(name, func(t *testing.T) { s.stops(s.plan(s.grab(s.show, x.release, s.ep(2), x.file)), x.why) })
	}
	s.stops(s.plan(s.grab(s.film, "Some.Movie.2015.1080p.BluRay-GRP", nil, "Some.Movie.1987.1080p.BluRay.mkv")), "1987")
}

func TestPlanPack(t *testing.T) {
	s := newShelf(t)
	d := s.grab(s.show, rel("S01", "WEB-DL"), s.ep(1, 2, 3), "S01E01.mkv", rel("S01E02", "WEB-DL")+".mkv")
	p := s.plan(d)
	s.goes(p, "S01E01.mkv -> Dark Matter (2015)/Season 01/S01E01.mkv", rel("S01E02", "WEB-DL")+".mkv -> Dark Matter (2015)/Season 01/"+rel("S01E02", "WEB-DL")+".mkv")
	if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "S01E03") {
		t.Errorf("notes %q", p.Notes)
	}
	for _, f := range p.Files {
		if f.Parsed.Quality != "webdl-1080p" { // the first only has the release's
			t.Errorf("%s: quality %q", f.Source, f.Parsed.Quality)
		}
	}
	// One file that is something else stops all of it.
	s.stops(s.plan(s.grab(s.show, rel("S01", "WEB-DL.b"), s.ep(1, 2, 3), rel("S01E01", "WEB-DL")+".mkv", "Other.Show.S01E02.1080p.WEB-DL-GRP.mkv")), "Other")
	// Two files for one episode: which one is for the user to say.
	s.stops(s.plan(s.grab(s.show, rel("S01", "WEB-DL.c"), s.ep(1), rel("S01E01", "WEB-DL")+".mkv", "S01E01.mkv")), "more than one file")
}

// The season's folder is found by its number, however it's written.
func TestPlanSeasonFolder(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.must(os.MkdirAll(filepath.Join(s.show.Path, "season 1"), 0o755))
	s.must(os.MkdirAll(filepath.Join(s.show.Path, "Season 1 Extras"), 0o755))
	s.goes(s.plan(d), r+".mkv -> Dark Matter (2015)/season 1/"+r+".mkv")
	// Where the season's files are now counts more than any name.
	s.have(s.show, "Flat.S01E01.mkv", "", s.ep(1)...)
	s.goes(s.plan(d), r+".mkv -> Dark Matter (2015)/"+r+".mkv")
}

func TestPlanUpgrade(t *testing.T) {
	s := newShelf(t)
	old := s.have(s.show, "Season 01/old.mkv", rel("S01E02", "WEB-DL"), s.ep(2)...)
	r := rel("S01E02", "BluRay")
	if p := s.plan(s.grab(s.show, r, s.ep(2), r+".mkv")); len(p.Files) != 1 || !slices.Equal(p.Files[0].Replaces, []uuid.UUID{old}) {
		t.Errorf("%+v", p)
	}
	// What came in meanwhile is as good: nothing is replaced.
	same := rel("S01E02", "WEB-DL.b")
	d := s.grab(s.show, same, s.ep(2), same+".mkv")
	s.stops(s.plan(d), "isn't better")
	s.exec("UPDATE downloads SET import_now = true WHERE id = ?", d.ID) // says nothing about quality
	s.stops(s.plan(s.get(d.ID)), "isn't better")
}

// Not knowing which is better is no reason to replace what is there.
func TestPlanUndecided(t *testing.T) {
	s := newShelf(t)
	id := s.have(s.show, "Season 01/old.mkv", rel("S01E02", "WEB-DL"), s.ep(2)...)
	s.exec("UPDATE media_files SET parsed = parsed - 'quality' WHERE id = ?", id)
	r := rel("S01E02", "BluRay")
	s.stops(s.plan(s.grab(s.show, r, s.ep(2), r+".mkv")), "doesn't know the quality")
}

// A file with another episode as well stays, or that one would be lost.
func TestPlanKeepsDouble(t *testing.T) {
	s := newShelf(t)
	s.have(s.show, "Season 01/double.mkv", rel("S01E01E02", "WEB-DL"), s.ep(1, 2)...)
	r := rel("S01E02", "BluRay")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.stops(s.plan(d), "S01E01")
	// Not even if the user insists: they said nothing about the other one.
	s.forced(d.ID)
	s.stops(s.plan(s.get(d.ID)), "would be lost")
}

func TestPlanTargetTaken(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	write(t, s.show.Path, "Season 01/"+r+".mkv")
	s.stops(s.plan(s.grab(s.show, r, s.ep(2), r+".mkv")), "rescan")
}

// A better file of the same name goes beside the old one, which only leaves
// once the new one is there.
func TestPlanSameName(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	s.have(s.show, "Season 01/"+r+".mkv", r, s.ep(2)...)
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.forced(d.ID)
	s.goes(s.plan(s.get(d.ID)), r+".mkv -> Dark Matter (2015)/Season 01/"+r+" (2).mkv")
	// Its subtitles are named like it.
	write(s.T, d.Path, r+".en.srt")
	s.goes(s.plan(s.get(d.ID)), r+".mkv -> Dark Matter (2015)/Season 01/"+r+" (2).mkv", r+".en.srt -> Dark Matter (2015)/Season 01/"+r+" (2).en.srt")
}

func TestPlanNothingUsable(t *testing.T) {
	s := newShelf(t)
	s.stops(s.plan(s.grab(s.show, rel("S01E02", "a"), s.ep(2), "x.rar", "x.r00")), "still packed")
	s.stops(s.plan(s.grab(s.show, rel("S01E02", "b"), s.ep(2), "readme.txt")), "no video")
	d := s.grab(s.show, rel("S01E02", "c"), s.ep(2))
	s.stops(s.plan(d), "path mapping") // Curator doesn't see the folder
}

// A link out of the download, or a download that holds a library, would let
// a move take files that aren't the download's.
func TestPlanConfined(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), "readme.txt")
	outside := write(t, t.TempDir(), r+".mkv")
	s.must(os.Symlink(filepath.Join(outside, r+".mkv"), filepath.Join(d.Path, r+".mkv")))
	s.must(os.Symlink(outside, filepath.Join(d.Path, "more")))
	s.stops(s.plan(d), "no video")
	s.mapped("/") // even if the user mapped far too much
	d.Path = "/"
	s.stops(s.plan(d), "whole download folder")
	for _, p := range []string{s.tv, filepath.Dir(s.tv), s.show.Path} {
		s.must(os.MkdirAll(s.show.Path, 0o755))
		d.Path = p
		s.stops(s.plan(d), "library")
	}
	// Nor may the title's folder lead out of the library.
	s.must(os.RemoveAll(s.show.Path))
	s.must(os.Symlink(outside, s.show.Path))
	e := s.grab(s.show, rel("S01E02", "WEB-DL.e"), s.ep(2), "x.mkv")
	s.stops(s.plan(e), "outside")
}

// The download itself may not be a link, nor lie behind one: moving what it
// leads to would take a file from anywhere.
func TestPlanLinkedDownload(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	folder := d.Path
	link := filepath.Join(s.drop, "link")
	s.must(os.Symlink(folder, link))
	s.must(os.Symlink(s.drop, filepath.Join(s.drop, "behind")))
	s.must(os.Symlink(filepath.Join(folder, r+".mkv"), filepath.Join(s.drop, "file.mkv")))
	for _, p := range []string{link, filepath.Join(s.drop, "behind", r), filepath.Join(s.drop, "file.mkv")} {
		d.Path = p
		s.stops(s.plan(d), "link")
	}
	// The folder that is mapped may be reached by a link: the user chose it.
	mapped := filepath.Join(filepath.Dir(s.drop), "mapped")
	s.must(os.Symlink(s.drop, mapped))
	s.mapped(mapped)
	d.Path = filepath.Join(mapped, r)
	if p := s.plan(d); p.Problem != "" || len(p.Files) != 1 {
		t.Errorf("%+v", p)
	}
	d.Path = filepath.Join(mapped, "link")
	s.stops(s.plan(d), "link")
	// But it's never a download: it has everyone's files.
	d.Path = mapped
	s.stops(s.plan(d), "whole download folder")
}

// A single file, not a folder, is what a client reports for some torrents.
func TestPlanSingleFile(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv", "Another.Release.S01E01.mkv")
	d.Path = filepath.Join(d.Path, r+".mkv")
	s.goes(s.plan(d), r+".mkv -> Dark Matter (2015)/Season 01/"+r+".mkv")
}

func TestPlanTitleGone(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.must(s.lib.DeleteTitle(s.ctx, s.show.ID))
	s.stops(s.plan(s.get(d.ID)), "no longer in the library")
}

// A client may only have Curator touch files in a folder the user mapped, even
// if both see the same paths.
func TestPlanUnmapped(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	d := s.grab(s.show, r, s.ep(2), r+".mkv")
	s.mapped(filepath.Join(s.drop, "other"))
	s.stops(s.plan(d), "path mapping")
	s.mapped(s.drop + "x")
	s.stops(s.plan(d), "path mapping")
	for i := range s.client.list {
		s.client.list[i].Settings.Mappings = nil
	}
	s.stops(s.plan(d), "path mapping")
	s.exec("UPDATE downloads SET state = 'blocked', client_state = 'completed', reason = 'x' WHERE id = ?", d.ID)
	if err := s.Remove(s.ctx, d.ID, RemoveOptions{Files: true}); err == nil || !strings.Contains(err.Error(), "path mapping") {
		t.Errorf("remove with files: %v", err)
	}
	if _, err := os.Stat(filepath.Join(d.Path, r+".mkv")); err != nil {
		t.Error(err)
	}
}

// In a pack, a subtitle that belongs to none of the videos is left out,
// wherever it comes in the list.
func TestPlanStraySubtitle(t *testing.T) {
	s := newShelf(t)
	a, b := rel("S01E01", "WEB-DL"), rel("S01E02", "WEB-DL")
	p := s.plan(s.grab(s.show, rel("S01", "WEB-DL"), s.ep(1, 2, 3), a+".mkv", b+".mkv", a+".en.srt", "stray.srt", "zz.srt"))
	s.goes(p, a+".mkv -> Dark Matter (2015)/Season 01/"+a+".mkv", b+".mkv -> Dark Matter (2015)/Season 01/"+b+".mkv", a+".en.srt -> Dark Matter (2015)/Season 01/"+a+".en.srt")
}

// A release without a group gets the one its NFO names, in the file's name too.
func TestPlanGroupFromNFO(t *testing.T) {
	s := newShelf(t)
	r := rel("S01E02", "WEB-DL")
	bare := strings.TrimSuffix(r, "-GRP")
	d := s.grab(s.show, bare, s.ep(2), bare+".mkv", bare+".en.srt", "info.nfo")
	s.must(os.WriteFile(filepath.Join(d.Path, "info.nfo"), []byte("Release: "+r+"\n"), 0o644))
	p := s.plan(d)
	s.goes(p, bare+".mkv -> Dark Matter (2015)/Season 01/"+r+".mkv", bare+".en.srt -> Dark Matter (2015)/Season 01/"+r+".en.srt")
	if f := p.Files[0]; f.ReleaseName != r || f.Parsed.Group != "GRP" || f.Parsed.GroupFrom != "info.nfo" {
		t.Errorf("%+v", f)
	}
	if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "GRP was read from info.nfo") {
		t.Errorf("notes %q", p.Notes)
	}

	// One that is there stays, whatever the NFO says.
	d = s.grab(s.show, r, s.ep(2), r+".mkv", "info.nfo")
	s.must(os.WriteFile(filepath.Join(d.Path, "info.nfo"), []byte(bare+"-OTHER"), 0o644))
	s.goes(s.plan(d), r+".mkv -> Dark Matter (2015)/Season 01/"+r+".mkv")

	// A stray NFO has to name the title, even beside a single video.
	d = s.grab(s.show, bare+".a", s.ep(2), bare+".mkv", "stray.nfo", "sample.nfo")
	s.must(os.WriteFile(filepath.Join(d.Path, "stray.nfo"), []byte("Release Group: STRAY\n"), 0o644))
	s.must(os.WriteFile(filepath.Join(d.Path, "sample.nfo"), []byte("Other.Show.S01E02.1080p.WEB-DL.x264-STRAY\n"), 0o644))
	s.goes(s.plan(d), bare+".mkv -> Dark Matter (2015)/Season 01/"+bare+".a.mkv")

	// In a pack, each NFO speaks for its own episode.
	pack := "Dark.Matter.S01.1080p.WEB-DL.x264"
	one, two := strings.Replace(bare, "E02", "E01", 1), bare
	d = s.grab(s.show, pack, s.ep(1, 2), one+".mkv", two+".mkv", one+".nfo")
	s.must(os.WriteFile(filepath.Join(d.Path, one+".nfo"), []byte(one+"-GRP"), 0o644))
	s.goes(s.plan(d), one+".mkv -> Dark Matter (2015)/Season 01/"+one+"-GRP.mkv", two+".mkv -> Dark Matter (2015)/Season 01/"+two+".mkv")

	m := "Some.Movie.2015.1080p.BluRay.x264"
	d = s.grab(s.film, m, nil, m+".mkv", m+"-GRP.nfo")
	s.goes(s.plan(d), m+".mkv -> Some Movie (2015)/"+m+"-GRP.mkv")
}

// The import goes on without an NFO that can't be read, and says so.
func TestGroupUnreadNFO(t *testing.T) {
	b := builder{unread: "permission denied"}
	var with decision.Decision
	with.Release.Group = "GRP"
	b.group(source{}, &planned{}, with)
	if len(b.out.Notes) != 0 {
		t.Errorf("no NFO was needed: %q", b.out.Notes)
	}
	b.group(source{}, &planned{}, decision.Decision{})
	if len(b.out.Notes) != 1 || !strings.Contains(b.out.Notes[0], "permission denied") {
		t.Errorf("notes %q", b.out.Notes)
	}
}
