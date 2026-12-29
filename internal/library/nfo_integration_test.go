package library

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library/nfo"
	"github.com/KRDucky/curator/internal/metadata"
)

func putTestNFO(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestNFOAdoptsOpaqueMultiEpisodeFile(t *testing.T) {
	f := newIdentifyFixture(t)
	dir := filepath.Join(f.tv, "Unrecognizable folder")
	touch(t, dir, "Season 01/picture.mkv")
	show := `<tvshow><title>The Office (US)</title><uniqueid type="tvdb">73244</uniqueid></tvshow>`
	putTestNFO(t, dir, "tvshow.nfo", show)
	putTestNFO(t, dir, "Season 01/season.nfo", `<season><season>1</season><tmdbid>999</tmdbid></season>`)
	putTestNFO(t, dir, "Season 01/picture.nfo", `<episodedetails><season>1</season><episode>1</episode><tvdbid>901</tvdbid></episodedetails>
		<episodedetails><season>1</season><episode>2</episode><tvdbid>902</tvdbid></episodedetails>`)

	r, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title == nil || r.Files != 1 || r.Unmatched != 0 {
		t.Fatalf("adopt: %+v, %v; unmatched: %+v", r, err, f.unmatched(t, metadata.LibraryTV))
	}
	fs, err := f.lib.Files(f.ctx, r.Title.ID)
	if err != nil || len(fs) != 1 || len(fs[0].EpisodeIDs) != 2 ||
		!strings.Contains(string(fs[0].Parsed), "nfoSlots") {
		t.Fatalf("files: %+v, %v", fs, err)
	}
	var indexed int
	if err := f.db.Bun.NewRaw("SELECT count(*) FROM library_nfo_sidecars WHERE title_path=?", dir).Scan(f.ctx, &indexed); err != nil || indexed != 3 {
		t.Fatalf("sidecar index count=%d: %v", indexed, err)
	}
	before := slices.Clone(fs[0].EpisodeIDs)
	putTestNFO(t, dir, "tvshow.nfo", `<tvshow><title>Breaking Bad</title><tvdbid>81189</tvdbid></tvshow>`)
	res, err := f.svc.RescanTitle(f.ctx, r.Title.ID)
	if err != nil || res.Unmatched != 1 || res.Files != 0 {
		t.Fatalf("rescan: %+v, %v", res, err)
	}
	u := f.unmatched(t, metadata.LibraryTV)["picture.mkv"]
	if !strings.Contains(u.Reason, "NFO review:") || !strings.Contains(u.Reason, "Breaking Bad") {
		t.Fatalf("review reason: %+v", u)
	}
	fs, err = f.lib.Files(f.ctx, r.Title.ID)
	if err != nil || !slices.Equal(fs[0].EpisodeIDs, before) {
		t.Fatalf("verified associations changed: %+v %v", fs, err)
	}
	putTestNFO(t, dir, "tvshow.nfo", show)
	if _, err := f.svc.RescanTitle(f.ctx, r.Title.ID); err != nil {
		t.Fatal(err)
	}
	if entries := f.unmatched(t, metadata.LibraryTV); len(entries) != 0 {
		t.Fatalf("resolved review remains: %+v", entries)
	}
}

func TestNFOConflictsWithExplicitPathID(t *testing.T) {
	f := newIdentifyFixture(t)
	dir := filepath.Join(f.tv, "The Office {tvdb-73244}")
	touch(t, dir, "episode.mkv")
	putTestNFO(t, dir, "tvshow.nfo", `<tvshow><tvdbid>81189</tvdbid></tvshow>`)
	r, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title != nil || !strings.Contains(r.Reason, "81189") || !strings.Contains(r.Reason, "73244") {
		t.Fatalf("conflict: %+v %v", r, err)
	}
}

func TestNFOMovieSidecarsIdentifyAllMovieLibraries(t *testing.T) {
	for _, lib := range []metadata.Library{metadata.LibraryMovies, metadata.LibraryAnimeMovies} {
		t.Run(string(lib), func(t *testing.T) {
			f := newIdentifyFixture(t)
			root := f.mov
			if lib == metadata.LibraryAnimeMovies {
				root = filepath.Join(filepath.Dir(f.mov), "anime-films")
				if _, err := f.lib.AddRootFolder(f.ctx, lib, root, true); err != nil {
					t.Fatal(err)
				}
			}
			dir := filepath.Join(root, "Opaque folder")
			touch(t, dir, "video.mkv")
			putTestNFO(t, dir, "video.nfo", `<movie><title>The Matrix</title><tmdbid>603</tmdbid><custom>preserve</custom></movie>`)
			r, err := f.svc.AdoptFolder(f.ctx, dir, "")
			if err != nil || r.Title == nil || r.Title.Library != lib || r.Title.Source() != tmdb("603") || r.Files != 1 {
				t.Fatalf("adopt: %+v, %v", r, err)
			}
			plan, err := f.svc.PreviewNFO(f.ctx, r.Title.ID)
			if err != nil || len(plan.Entries) != 1 || filepath.Base(plan.Entries[0].Path) != "video.nfo" {
				t.Fatalf("preview: %+v %v", plan, err)
			}
			e := plan.Entries[0]
			out, err := f.svc.ExportNFO(f.ctx, NFOExportRequest{Title: r.Title.ID, Fill: map[string]nfo.Snapshot{e.Path: e.Snapshot}})
			if err != nil || out.Written != 1 {
				t.Fatalf("fill: %+v %v", out, err)
			}
			b, err := os.ReadFile(e.Path)
			if err != nil || !strings.Contains(string(b), "<custom>preserve</custom>") || !strings.Contains(string(b), "<year>1999</year>") {
				t.Fatalf("filled sidecar: %s, %v", b, err)
			}
			owner, err := f.lib.lastNFOExport(f.ctx, r.Title.RootFolderID, e.Path)
			if err != nil || owner != nil {
				t.Fatalf("third-party NFO became owned: %v %v", owner, err)
			}
		})
	}
}

func TestNFOAnimeCourSeasonMetadata(t *testing.T) {
	f := newIdentifyFixture(t)
	dir := filepath.Join(f.anime, "Unrecognizable anime")
	touch(t, dir, "Season 02/video.mkv")
	putTestNFO(t, dir, "Season 02/season.nfo", `<season><season>2</season><anidbid>200</anidbid></season>`)
	putTestNFO(t, dir, "Season 02/video.nfo", `<episodedetails><episode>1</episode><absolute_number>3</absolute_number></episodedetails>`)
	r, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title == nil || r.Title.Source() != tvdb("5000") || r.Files != 1 {
		t.Fatalf("adopt: %+v, %v; unmatched: %+v", r, err, f.unmatched(t, metadata.LibraryAnime))
	}
	fs, _ := f.lib.Files(f.ctx, r.Title.ID)
	eps, _ := f.lib.Episodes(f.ctx, r.Title.ID)
	for _, e := range eps {
		if e.Season == 2 && e.Number == 1 && !slices.Equal(fs[0].EpisodeIDs, []uuid.UUID{e.ID}) {
			t.Fatalf("anime cour linked to wrong episode: %+v", fs)
		}
	}
}

func TestNFOExportOwnershipAndAutomation(t *testing.T) {
	f := newIdentifyFixture(t)
	cfg := NFOSettings{Read: true, AutoWrite: true, Detail: nfo.IdentificationOnly}
	if err := f.lib.SetNFOSettings(f.ctx, metadata.LibraryTV, cfg); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.tv, "The Office {tvdb-73244}")
	touch(t, dir, "Season 01/The Office - S01E01.mkv")
	r, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title == nil {
		t.Fatalf("adopt: %+v, %v", r, err)
	}
	var queued int
	if err := f.db.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind=?", JobNFOExport).Scan(f.ctx, &queued); err != nil || queued != 1 {
		t.Fatalf("automatic jobs=%d %v", queued, err)
	}
	f.svc.FilesImported(f.ctx, r.Title.ID)
	if err := f.db.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind=?", JobNFOExport).Scan(f.ctx, &queued); err != nil || queued != 2 {
		t.Fatalf("after an import: jobs=%d %v", queued, err)
	}
	out, err := f.svc.ExportNFO(f.ctx, NFOExportRequest{Title: r.Title.ID, Automatic: true, Regenerate: true})
	if err != nil || out.Written != 3 {
		t.Fatalf("export: %+v, %v", out, err)
	}
	path := filepath.Join(dir, "Season 01", "The Office - S01E01.nfo")
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), ">901</uniqueid>") || strings.Contains(string(b), ">73244</uniqueid>") {
		t.Fatalf("episode NFO IDs: %s %v", b, err)
	}
	out, err = f.svc.ExportNFO(f.ctx, NFOExportRequest{Title: r.Title.ID, Regenerate: true})
	if err != nil || out.Unchanged != 3 || out.Written != 0 {
		t.Fatalf("repeat export: %+v %v", out, err)
	}
	edited := strings.Replace(string(b), "</episodedetails>", "<custom>keep</custom></episodedetails>", 1)
	putTestNFO(t, dir, "Season 01/The Office - S01E01.nfo", edited)
	out, err = f.svc.ExportNFO(f.ctx, NFOExportRequest{Title: r.Title.ID, Regenerate: true})
	if err != nil || out.Protected != 1 {
		t.Fatalf("regenerate edited: %+v %v", out, err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != edited {
		t.Fatalf("user edit overwritten: %s %v", got, err)
	}
}
