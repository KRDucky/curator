package rename

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/importer"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/naming"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/secrets"
	"github.com/KRDucky/curator/internal/transfer"
)

type noClients struct{}

func (noClients) List(context.Context) ([]downloadclient.Listed, error) { return nil, nil }
func (noClients) Items(context.Context, uuid.UUID, []string) (map[string]downloadclient.Item, error) {
	return nil, nil
}
func (noClients) Remove(context.Context, uuid.UUID, string, bool) error { return nil }

// house is a library of its own with one series and one film.
type house struct {
	*testing.T
	*Service
	ctx        context.Context
	db         *db.DB
	lib        *library.Store
	info       metadata.Title
	tv, movies string
	show, film library.Title
	eps        []library.Episode
	deaf       error // for who is told
	log        bytes.Buffer
}

func (h *house) Stored(_ context.Context, k metadata.Kind, _ metadata.ID) (metadata.Title, bool, error) {
	return h.info, h.info.Kind == k, nil
}

func (h *house) must(err error) {
	h.Helper()
	if err != nil {
		h.Fatal(err)
	}
}

func (h *house) exec(q string, args ...any) {
	h.Helper()
	_, err := h.db.Bun.ExecContext(h.ctx, q, args...)
	h.must(err)
}

var plainNames = Settings{Folder: "{Series Title} ({Series Year}) [{Source Id}]", Season: "Season {season:00}", Specials: "Specials",
	File: "{Series Title} - S{season:00}E{episode:00} - {Episode Title} [{Quality Full}]"}

func newHouse(t *testing.T) *house {
	d := dbtest.Migrated(t)
	h := &house{T: t, ctx: t.Context(), db: d, lib: library.NewStore(d)}
	base, err := filepath.EvalSymlinks(t.TempDir())
	h.must(err)
	h.tv, h.movies = filepath.Join(base, "tv"), filepath.Join(base, "movies")
	for lib, dir := range map[metadata.Library]string{metadata.LibraryTV: h.tv, metadata.LibraryMovies: h.movies} {
		h.must(os.Mkdir(dir, 0o755))
		_, err := h.lib.AddRootFolder(h.ctx, lib, dir, false)
		h.must(err)
	}
	h.show = h.title(metadata.LibraryTV, "Dark Matter", "292174", "Dark Matter")
	h.film = h.title(metadata.LibraryMovies, "Some Movie", "77", "Some Movie")
	for n := range 2 {
		se := metadata.Season{Number: n}
		for i := range 3 {
			se.Episodes = append(se.Episodes, metadata.Episode{SourceID: fmt.Sprint(n*10 + i + 1), Season: n, Number: i + 1, Name: "Part " + string(rune('A'+i)), Aired: time.Now().AddDate(0, 0, i-30)})
		}
		h.info.Seasons = append(h.info.Seasons, se)
	}
	_, err = h.lib.SyncEpisodes(h.ctx, h.show, h.info.Seasons, library.TrackAll, time.Now())
	h.must(err)
	h.eps, err = h.lib.Episodes(h.ctx, h.show.ID)
	h.must(err)
	keys, err := secrets.New(d.Bun, bytes.Repeat([]byte{7}, 32), nil)
	h.must(err)
	ds, err := decision.NewService(decision.ServiceConfig{DB: d, Metadata: h})
	h.must(err)
	im := importer.NewService(importer.Config{DB: d, Downloads: search.NewStore(d, keys), Clients: noClients{}, Decisions: ds, Library: h.lib})
	h.Service = NewService(Config{DB: d, Decisions: ds, Titles: im, Log: slog.New(slog.NewTextHandler(&h.log, nil)), Renamed: func(ctx context.Context, tx bun.Tx, before, after library.Title) error {
		if before.ID != after.ID || before.Name == "" || before.Library != after.Library {
			t.Errorf("told of %+v and %+v", before, after)
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO told (line) VALUES (?)", filepath.Base(before.Path)+" > "+filepath.Base(after.Path))
		return errors.Join(err, h.deaf)
	}})
	h.exec("CREATE TABLE told (id bigserial, line text)")
	h.must(SaveSettings(h.ctx, d, metadata.LibraryTV, plainNames))
	return h
}

// told is what a media server would have heard since the last time.
func (h *house) told() string {
	h.Helper()
	var out []string
	h.must(h.db.Bun.NewRaw("SELECT line FROM told ORDER BY id").Scan(h.ctx, &out))
	h.exec("DELETE FROM told")
	return strings.Join(out, "\n")
}

func (h *house) title(lib metadata.Library, name, id, folder string) library.Title {
	h.Helper()
	src, dir := metadata.ID{Provider: metadata.TVDB, Value: id}, h.tv
	if lib == metadata.LibraryMovies {
		src.Provider, dir = metadata.TMDB, h.movies
	}
	item, err := metadata.NewStore(h.db).Resolve(h.ctx, lib.Kind(), []metadata.ID{src}, string(src.Provider))
	h.must(err)
	t, err := h.lib.AddTitle(h.ctx, library.NewTitle{Library: lib, Item: item, Source: src, Name: name, Year: 2015, Path: filepath.Join(dir, folder)})
	h.must(err)
	return t
}

// put writes files into a title's folder.
func (h *house) put(t library.Title, names ...string) {
	h.Helper()
	for _, n := range names {
		p := filepath.Join(t.Path, n)
		h.must(os.MkdirAll(filepath.Dir(p), 0o755))
		h.must(os.WriteFile(p, []byte(n), 0o644))
	}
}

// have puts a video there that is in the library.
func (h *house) have(t library.Title, name, quality string, eps ...string) uuid.UUID {
	h.Helper()
	h.put(t, name)
	st, err := os.Stat(filepath.Join(t.Path, name))
	h.must(err)
	var ids []uuid.UUID
	for _, e := range h.eps {
		if slices.Contains(eps, fmt.Sprintf("S%02dE%02d", e.Season, e.Number)) {
			ids = append(ids, e.ID)
		}
	}
	f, err := h.lib.AddFile(h.ctx, library.NewFile{TitleID: t.ID, Path: filepath.Join(t.Path, name), Size: st.Size(), ModifiedAt: st.ModTime(),
		ReleaseName: strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)), Method: library.ImportAdopted, Episodes: ids, Parsed: library.ParsedFile{Quality: quality, Group: "GRP"}})
	h.must(err)
	return f.ID
}

// tree is every file below a folder, with a "was" for content that isn't its
// first name.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			raw, _ := os.ReadFile(p)
			out = append(out, rel+" = "+string(raw))
		} else if err == nil {
			if in, _ := os.ReadDir(p); len(in) == 0 {
				out = append(out, p+" is empty")
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

// recorded is where the database says that the files are.
func (h *house) recorded() string {
	h.Helper()
	var out []string
	h.must(h.db.Bun.NewRaw(`SELECT id::text || ' ' || path FROM media_files UNION ALL SELECT id::text || ' ' || path FROM titles
		UNION ALL SELECT 'nfo ' || path || ' ' || title_path FROM library_nfo_sidecars UNION ALL SELECT 'import ' || root || '/' || target FROM import_files ORDER BY 1`).Scan(h.ctx, &out))
	return strings.Join(out, "\n")
}

func (h *house) state(id uuid.UUID) (r renameRow) {
	h.Helper()
	h.must(h.db.Bun.NewSelect().Model(&r).Where("id = ?", id).Scan(h.ctx))
	return r
}

func (h *house) preview(lib metadata.Library) (uuid.UUID, Report) {
	h.Helper()
	set, err := ReadSettings(h.ctx, h.db, lib)
	h.must(err)
	id, err := h.Preview(h.ctx, lib, set)
	h.must(err)
	h.must(h.run(h.ctx, id))
	r, err := h.Report(h.ctx, lib, id, 0)
	h.must(err)
	if r.State != Ready || r.Revision == "" {
		h.Fatalf("the preview is %+v", r)
	}
	return id, r
}

func (h *house) apply(lib metadata.Library, r Report) Report {
	h.Helper()
	set, err := ReadSettings(h.ctx, h.db, lib)
	h.must(err)
	id, err := h.Apply(h.ctx, lib, set, r.Revision)
	h.must(err)
	h.must(h.run(h.ctx, id))
	r, err = h.Report(h.ctx, lib, id, 0)
	h.must(err)
	return r
}

func lines(rows []Row) string {
	var out []string
	for _, r := range rows {
		if r.Problem != "" {
			out = append(out, r.From+" ! "+r.Problem)
		} else {
			out = append(out, r.From+" > "+r.To)
		}
	}
	return strings.Join(out, "\n")
}

func same(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n%s\n\nwant:\n%s", what, got, want)
	}
}

func refusedWith(t *testing.T, err error, reason string) {
	t.Helper()
	var r *decision.Refused
	if !errors.As(err, &r) || !strings.Contains(r.Reason, reason) {
		t.Errorf("%v; want a refusal: %s", err, reason)
	}
}

// messy is a series named by hand, with all that a media server and a person
// put beside it.
func (h *house) messy() {
	h.Helper()
	h.have(h.show, "Season 1/one.mkv", "webdl-1080p", "S01E01")
	h.have(h.show, "Season 1/two.mkv", "bluray-1080p", "S01E02", "S01E03")
	h.have(h.show, "extra.mkv", "", "S00E01")
	h.put(h.show, "Season 1/one.en.srt", "Season 1/one.nfo", "Season 1/one-thumb.jpg", "Season 1/season.nfo", "Season 1/extras/making of.mkv", "tvshow.nfo", "poster.jpg")
	h.exec(`INSERT INTO library_nfo_sidecars (root_folder_id, path, title_path, scope, snapshot, document) VALUES (?, ?, ?, 'episodedetails', '{}', '{}')`,
		h.show.RootFolderID, filepath.Join(h.show.Path, "Season 1/one.nfo"), h.show.Path)
	id := db.NewID()
	h.exec(`INSERT INTO downloads (id, title_id, title_name, library, release_name, protocol, indexer, client, item_id, state) VALUES (?, ?, 'x', 'tv', 'x', 'torrent', 'x', 'x', 'x', 'seeding')`, id, h.show.ID)
	h.exec(`INSERT INTO import_files (id, download_id, source, size, modified_at, root, target, kind, method, state) VALUES (?, ?, '/downloads/x', 1, now(), ?, 'Dark Matter/Season 1/one.mkv', 'video', 'hardlink', 'recorded')`, db.NewID(), id, h.tv)
}

const newShow = "Dark Matter (2015) [tvdbid-292174]"

func TestRenameAndUndo(t *testing.T) {
	h := newHouse(t)
	h.messy()
	disk, records := tree(t, h.tv), h.recorded()
	id, r := h.preview(metadata.LibraryTV)
	const at = "Dark Matter/"
	same(t, "the preview", lines(r.Rows), strings.Join([]string{
		at + "Season 1/one.mkv > " + newShow + "/Season 01/Dark Matter - S01E01 - Part A [WEBDL-1080p].mkv",
		at + "Season 1/one-thumb.jpg > " + newShow + "/Season 01/Dark Matter - S01E01 - Part A [WEBDL-1080p]-thumb.jpg",
		at + "Season 1/one.en.srt > " + newShow + "/Season 01/Dark Matter - S01E01 - Part A [WEBDL-1080p].en.srt",
		at + "Season 1/one.nfo > " + newShow + "/Season 01/Dark Matter - S01E01 - Part A [WEBDL-1080p].nfo",
		at + "Season 1/two.mkv > " + newShow + "/Season 01/Dark Matter - S01E02-E03 - Part B + Part C [Bluray-1080p].mkv",
		at + "extra.mkv > " + newShow + "/Specials/Dark Matter - S00E01 - Part A.mkv",
		at + "Season 1/extras/making of.mkv > " + newShow + "/Season 01/extras/making of.mkv",
		at + "Season 1/season.nfo > " + newShow + "/Season 01/season.nfo",
		"Dark Matter > " + newShow}, "\n"))
	same(t, "the disk after a preview", tree(t, h.tv), disk)
	same(t, "the records after a preview", h.recorded(), records)
	if r = h.apply(metadata.LibraryTV, r); r.State != Done {
		t.Fatalf("%+v", r)
	}
	same(t, "told", h.told(), "Dark Matter > "+newShow)
	got := tree(t, h.tv)
	for _, want := range []string{"/Season 01/Dark Matter - S01E01 - Part A [WEBDL-1080p].en.srt = Season 1/one.en.srt", "/Season 01/extras/making of.mkv = ", "/poster.jpg = ", "/tvshow.nfo = "} {
		if !strings.Contains(got, newShow+want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
	if n := strings.Count(got, "\n"); n != strings.Count(disk, "\n") || strings.Contains(got, "empty") {
		t.Errorf("files were lost, or empty folders left:\n%s", got)
	}
	if now := h.recorded(); strings.Contains(now, "/Dark Matter/") || strings.Contains(now, "Season 1/") || !strings.Contains(now, "import "+h.tv+"/"+newShow+"/Season 01/Dark Matter - S01E01") {
		t.Errorf("the records didn't follow:\n%s", now)
	}
	// All is well now, so nothing is left to do.
	if _, again := h.preview(metadata.LibraryTV); len(again.Rows) != 0 {
		t.Errorf("there is more to rename:\n%s", lines(again.Rows))
	}
	h.must(h.Undo(h.ctx, metadata.LibraryTV, id))
	h.must(h.run(h.ctx, id))
	if s := h.state(id); s.State != Undone {
		t.Errorf("%+v", s)
	}
	same(t, "told of undoing", h.told(), newShow+" > Dark Matter")
	same(t, "the disk after undoing", tree(t, h.tv), disk)
	same(t, "the records after undoing", h.recorded(), records)
	if err := h.Undo(h.ctx, metadata.LibraryTV, id); !errors.Is(err, ErrNotFound) {
		t.Error("undone twice", err)
	}
}

// crash has the database fail at the nth write of a rename, when the disk may
// be ahead of it, as if Curator was killed there.
func (h *house) crash(n int) {
	h.exec("DROP SEQUENCE IF EXISTS crash CASCADE")
	h.exec("CREATE SEQUENCE crash")
	h.exec(fmt.Sprintf(`CREATE OR REPLACE FUNCTION crash() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF nextval('crash') = %d THEN RAISE EXCEPTION 'crash'; END IF; RETURN NULL; END $$`, n))
	for _, table := range []string{"rename_moves", "rename_titles", "titles", "told"} {
		h.exec("DROP TRIGGER IF EXISTS crash ON " + table)
		// At the commit, so that all the rest was done.
		write := "UPDATE"
		if table == "told" {
			write = "INSERT"
		}
		h.exec("CREATE CONSTRAINT TRIGGER crash AFTER " + write + " ON " + table + " DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION crash()")
	}
}

func (h *house) crashed(n int) bool {
	h.Helper()
	var at int
	h.must(h.db.Bun.NewRaw("SELECT last_value FROM crash").Scan(h.ctx, &at))
	return at >= n
}

func TestRenameSurvivesACrashAnywhere(t *testing.T) {
	h := newHouse(t)
	h.messy()
	disk, records := tree(t, h.tv), h.recorded()
	after, afterRecords, steps := "", "", 0
	for n := 0; ; n++ { // 0 doesn't crash
		if n > 100 {
			t.Fatal("it never ends")
		}
		id, r := h.preview(metadata.LibraryTV)
		h.crash(n)
		h.apply(metadata.LibraryTV, r)
		hit := n > 0 && h.crashed(n)
		for range 3 { // as the job does a minute later
			h.must(h.run(h.ctx, id))
		}
		if s := h.state(id); s.State != Done {
			t.Fatalf("crash %d: %+v", n, s)
		}
		if n == 0 {
			after, afterRecords = tree(t, h.tv), h.recorded()
		}
		same(t, fmt.Sprintf("crash %d: told", n), h.told(), "Dark Matter > "+newShow)
		same(t, fmt.Sprintf("crash %d: the disk", n), tree(t, h.tv), after)
		same(t, fmt.Sprintf("crash %d: the records", n), h.recorded(), afterRecords)
		h.crash(n)
		h.must(h.Undo(h.ctx, metadata.LibraryTV, id))
		for range 4 {
			h.must(h.run(h.ctx, id))
		}
		hit = hit || n > 0 && h.crashed(n)
		if s := h.state(id); s.State != Undone {
			t.Fatalf("crash %d, undoing: %+v", n, s)
		}
		same(t, fmt.Sprintf("crash %d, undoing: told", n), h.told(), newShow+" > Dark Matter")
		same(t, fmt.Sprintf("crash %d, undoing: the disk", n), tree(t, h.tv), disk)
		same(t, fmt.Sprintf("crash %d, undoing: the records", n), h.recorded(), records)
		if t.Failed() {
			return
		}
		if steps = n; n > 0 && !hit {
			break
		}
	}
	t.Logf("crashed at each of %d writes", steps-1)
	if steps < 12 {
		t.Errorf("only %d steps were tried", steps)
	}
}

// A file that can't move has the whole title keep its names, and others go on.
func TestRenameRollsBack(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write anywhere")
	}
	h := newHouse(t)
	h.messy()
	other := h.title(metadata.LibraryTV, "Other", "5", "other")
	h.put(other, "tvshow.nfo")
	h.put(h.show, "Specials/keep.txt")
	h.must(os.Chmod(filepath.Join(h.show.Path, "Specials"), 0o555))
	defer os.Chmod(filepath.Join(h.show.Path, "Specials"), 0o755)
	disk, records := tree(t, h.show.Path), h.recorded()
	_, r := h.preview(metadata.LibraryTV)
	r = h.apply(metadata.LibraryTV, r)
	same(t, "told", h.told(), "other > Other (2015) [tvdbid-5]") // and not of the one that kept its names
	same(t, "the disk", tree(t, h.show.Path), disk)
	same(t, "the records", strings.ReplaceAll(h.recorded(), "Other (2015) [tvdbid-5]", "other"), records)
	if r.State != Done || !strings.Contains(r.Message, "1 couldn't") || !strings.Contains(r.Rows[0].Problem, "extra.mkv can't be renamed to Specials/") {
		t.Errorf("%s\n%s", r.Message, lines(r.Rows))
	}
	if _, err := os.Stat(filepath.Join(h.tv, "Other (2015) [tvdbid-5]")); err != nil {
		t.Error("the other title has to go on", err)
	}
}

// chained is a series in which each file waits for the next one's name, and
// the last can't have its own once the folder it goes to is closed.
func (h *house) chained() (closed string) {
	h.Helper()
	for i := range 3 {
		h.have(h.show, fmt.Sprintf("Season 01/Dark Matter - S01E%02d.mkv", i+2), "", fmt.Sprintf("S01E%02d", i+1))
	}
	h.put(h.show, "Specials/keep.txt")
	h.have(h.show, "x.mkv", "", "S00E01")
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, Settings{Folder: plainNames.Folder, Season: plainNames.Season, Specials: "Specials", File: "{Series Title} - S{season:00}E{episode:00}"}))
	return filepath.Join(h.show.Path, "Specials")
}

func TestRollbackSurvivesACrashAnywhere(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write anywhere")
	}
	h := newHouse(t)
	closed := h.chained()
	disk, records := tree(t, h.tv), h.recorded()
	h.must(os.Chmod(closed, 0o555))
	defer os.Chmod(closed, 0o755)
	for n := 1; ; n++ {
		id, r := h.preview(metadata.LibraryTV)
		if n == 1 {
			const s = "Dark Matter/Season 01/Dark Matter - S01E0"
			const to = newShow + "/Season 01/Dark Matter - S01E0"
			same(t, "the order", lines(r.Rows), s+"2.mkv > "+to+"1.mkv\n"+s+"3.mkv > "+to+"2.mkv\n"+s+"4.mkv > "+to+"3.mkv\nDark Matter/x.mkv > "+newShow+"/Specials/Dark Matter - S00E01.mkv\nDark Matter > "+newShow)
		}
		h.crash(n)
		h.apply(metadata.LibraryTV, r)
		hit := h.crashed(n)
		for range 3 {
			h.must(h.run(h.ctx, id))
		}
		same(t, fmt.Sprintf("crash %d: told", n), h.told(), "")
		same(t, fmt.Sprintf("crash %d: the disk", n), tree(t, h.tv), disk)
		same(t, fmt.Sprintf("crash %d: the records", n), h.recorded(), records)
		r, err := h.Report(h.ctx, metadata.LibraryTV, id, 0)
		h.must(err)
		if !strings.Contains(r.Rows[0].Problem, "x.mkv can't be renamed to Specials/") {
			t.Errorf("crash %d: %s", n, lines(r.Rows))
		}
		if t.Failed() || !hit {
			t.Logf("crashed at each of %d writes", n-1)
			if n < 9 {
				t.Error("that's too few")
			}
			return
		}
	}
}

// What happens to the files between a crash and the next start is noticed.
func TestRenameAfterACrashLooksAgain(t *testing.T) {
	last := "Season 01/Dark Matter - S01E04.mkv" // its old name, which no other gets
	for name, c := range map[string]struct {
		meanwhile func(h *house)
		want      string // in the problem
		state     State
	}{
		"changed": {func(h *house) {
			h.must(os.WriteFile(filepath.Join(h.show.Path, "x.mkv"), []byte("new content"), 0o644))
		}, "x.mkv has changed since", Done},
		"deleted":     {func(h *house) { h.must(os.Remove(filepath.Join(h.show.Path, "x.mkv"))) }, "It isn't there any more", Done},
		"taken":       {func(h *house) { h.put(h.show, "Specials/Dark Matter - S00E01.mkv") }, "There is a file named Specials/", Done},
		"not mounted": {func(h *house) { h.must(os.Rename(h.show.Path, h.show.Path+"~")) }, "", renaming},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHouse(t)
			h.chained()
			_, r := h.preview(metadata.LibraryTV)
			h.crash(4)
			id, err := h.Apply(h.ctx, metadata.LibraryTV, h.state(h.last()).Formats, r.Revision)
			h.must(err)
			h.must(h.run(h.ctx, id))
			if s := h.state(id); s.State != renaming || !strings.Contains(s.Message, "tries again in a minute") {
				t.Fatalf("it should wait: %+v", s)
			}
			c.meanwhile(h)
			h.must(h.run(h.ctx, id))
			if s := h.state(id); s.State != c.state {
				t.Fatalf("%+v, want %s", s, c.state)
			}
			if c.state == renaming { // the disk is back
				h.must(os.Rename(h.show.Path+"~", h.show.Path))
				h.must(h.run(h.ctx, id))
				if s := h.state(id); s.State != Done || !strings.HasPrefix(s.Message, "1 titles have their new names") {
					t.Errorf("%+v", s)
				}
				return
			}
			r, err = h.Report(h.ctx, metadata.LibraryTV, id, 0)
			h.must(err)
			if !strings.Contains(lines(r.Rows), c.want) {
				t.Errorf("no %q in\n%s", c.want, lines(r.Rows))
			}
			if _, err := os.Stat(filepath.Join(h.show.Path, last)); (err == nil) != (name != "deleted") {
				t.Error("the others' names", err)
			}
		})
	}
}

// A title can't go while its files have some new names and some old: what
// happened to them would be forgotten.
func TestDeleteTitleWaitsForRename(t *testing.T) {
	h := newHouse(t)
	h.chained()
	id, r := h.preview(metadata.LibraryTV)
	h.crash(4)
	h.apply(metadata.LibraryTV, r)
	if err := h.lib.DeleteTitle(h.ctx, h.show.ID); err == nil || !strings.Contains(err.Error(), "names of its files") {
		t.Fatal("it was deleted halfway", err)
	}
	h.must(h.run(h.ctx, id))
	if s := h.state(id); s.State != Done {
		t.Fatalf("%+v", s)
	}
	h.must(h.lib.DeleteTitle(h.ctx, h.show.ID))
	h.must(h.Undo(h.ctx, metadata.LibraryTV, id)) // nothing is left to undo
	h.must(h.run(h.ctx, id))
	if s := h.state(id); s.State != Undone {
		t.Errorf("%+v", s)
	}
}

// A title that was deleted after the rename read its row isn't touched.
func TestRenameOfADeletedTitle(t *testing.T) {
	h := newHouse(t)
	h.chained()
	id, _ := h.preview(metadata.LibraryTV)
	var row titleRow
	h.must(h.db.Bun.NewSelect().Model(&row).Where("rename_id = ?", id).Scan(h.ctx))
	h.must(h.lib.DeleteTitle(h.ctx, h.show.ID))
	if err := h.setTitle(h.ctx, &row, moving, ""); !errors.Is(err, library.ErrNoTitle) {
		t.Error("it goes on without a record", err)
	}
}

// All titles that have to wait are counted.
func TestRenameTellsOfEveryFailure(t *testing.T) {
	h := newHouse(t)
	for i := range 3 {
		h.put(h.title(metadata.LibraryTV, fmt.Sprintf("Show %d", i), fmt.Sprint(100+i), fmt.Sprintf("s%d", i)), "x")
	}
	id, r := h.preview(metadata.LibraryTV)
	h.exec(`CREATE FUNCTION no() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no'; END $$`)
	h.exec("CREATE TRIGGER no BEFORE UPDATE ON rename_titles FOR EACH ROW EXECUTE FUNCTION no()")
	h.apply(metadata.LibraryTV, r)
	if s := h.state(id); !strings.Contains(s.Message, "s0: ") || !strings.Contains(s.Message, "and 2 more titles") {
		t.Errorf("%q", s.Message)
	}
}

func TestSeasonFolderName(t *testing.T) {
	h := newHouse(t)
	set := plainNames
	set.Season, set.Specials = "S{season}", "Extras"
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, set))
	for n, want := range map[int]string{0: "Extras", 1: "S1"} {
		if got, err := SeasonFolder(h.ctx, h.db, h.decisions, h.show, n); err != nil || got != want {
			t.Errorf("season %d: %q %v; want %q", n, got, err, want)
		}
	}
}

func (h *house) last() (id uuid.UUID) {
	h.Helper()
	h.must(h.db.Bun.NewRaw("SELECT id FROM renames ORDER BY id DESC LIMIT 1").Scan(h.ctx, &id))
	return id
}

// What can't be undone now can be later.
func TestUndoInTheWay(t *testing.T) {
	h := newHouse(t)
	h.messy()
	disk := tree(t, h.tv)
	id, r := h.preview(metadata.LibraryTV)
	h.apply(metadata.LibraryTV, r)
	same(t, "told", h.told(), "Dark Matter > "+newShow)
	h.must(os.Mkdir(h.show.Path, 0o755)) // somebody made it again
	h.must(h.Undo(h.ctx, metadata.LibraryTV, id))
	h.must(h.run(h.ctx, id))
	if s := h.state(id); s.State != Done || !strings.Contains(s.Message, "Not all old names are back") {
		t.Errorf("%+v", s)
	}
	same(t, "told of an undo that failed", h.told(), "")
	h.must(os.Remove(h.show.Path))
	h.must(h.Undo(h.ctx, metadata.LibraryTV, id))
	h.must(h.run(h.ctx, id))
	if s := h.state(id); s.State != Undone {
		t.Errorf("%+v", s)
	}
	same(t, "told in the end", h.told(), newShow+" > Dark Matter")
	same(t, "the disk", tree(t, h.tv), disk)
}

// A title whose folder keeps its name is told of for its files, and one that
// keeps all its names isn't.
func TestRenameTellsOnlyOfChanges(t *testing.T) {
	h := newHouse(t)
	h.have(h.show, "a.mkv", "", "S01E01")
	first, second := h.title(metadata.LibraryTV, "Twin", "8", "twin a"), h.title(metadata.LibraryTV, "Twin", "9", "twin b")
	h.put(first, "tvshow.nfo")
	h.put(second, "tvshow.nfo")
	set := plainNames
	set.Folder = "{Series Title} ({Series Year})"
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, set))
	h.exec("UPDATE titles SET name = 'Twin' WHERE id = ?", h.show.ID) // so all three want one folder
	id, r := h.preview(metadata.LibraryTV)
	h.apply(metadata.LibraryTV, r)
	same(t, "told", h.told(), "Dark Matter > Dark Matter")
	h.must(h.Undo(h.ctx, metadata.LibraryTV, id))
	h.must(h.run(h.ctx, id))
	same(t, "told of undoing", h.told(), "Dark Matter > Dark Matter")
}

// If a notice can't be written down, the title isn't done, and the next try
// tells of it.
func TestRenameKeepsANotice(t *testing.T) {
	h := newHouse(t)
	h.messy()
	id, r := h.preview(metadata.LibraryTV)
	h.deaf = errors.New("nobody listens")
	h.apply(metadata.LibraryTV, r)
	if s := h.state(id); s.State != renaming || !strings.Contains(s.Message, "tries again") || !strings.Contains(s.Message, "nobody listens") {
		t.Errorf("%+v", s)
	}
	same(t, "told too early", h.told(), "")
	if strings.Contains(h.log.String(), "msg=renamed") {
		t.Error("logged too early")
	}
	h.deaf = nil
	h.must(h.run(h.ctx, id))
	if s := h.state(id); s.State != Done {
		t.Errorf("%+v", s)
	}
	same(t, "told", h.told(), "Dark Matter > "+newShow)
}

// Undoing what was stopped halfway doesn't tell of a folder that never was.
func TestUndoOfAStoppedRollback(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write anywhere")
	}
	h := newHouse(t)
	h.have(h.show, "a.mkv", "", "S01E01")
	id, r := h.preview(metadata.LibraryTV)
	h.crash(3) // the file has its new name, and the folder doesn't
	h.apply(metadata.LibraryTV, r)
	h.crash(0)
	h.put(h.show, "a.mkv") // somebody made it again
	h.must(os.Chmod(h.tv, 0o555))
	defer os.Chmod(h.tv, 0o755)
	h.must(h.run(h.ctx, id))
	var row titleRow
	h.must(h.db.Bun.NewSelect().Model(&row).Where("rename_id = ?", id).Scan(h.ctx))
	if row.State != stopped {
		t.Fatalf("%+v", row)
	}
	same(t, "told", h.told(), "")
	h.must(os.Chmod(h.tv, 0o755))
	h.must(os.Remove(filepath.Join(h.show.Path, "a.mkv")))
	h.must(h.Undo(h.ctx, metadata.LibraryTV, id))
	h.must(h.run(h.ctx, id))
	if s := h.state(id); s.State != Undone {
		t.Errorf("%+v", s)
	}
	same(t, "told of undoing", h.told(), "Dark Matter > Dark Matter")
}

func TestEpisodesInOrder(t *testing.T) {
	a, b, c := library.Episode{ID: db.NewID(), Season: 1, Number: 9}, library.Episode{ID: db.NewID(), Season: 2, Number: 1}, library.Episode{ID: db.NewID(), Season: 2, Number: 2}
	f := fileOf(naming.Title{}, library.MediaFile{EpisodeIDs: []uuid.UUID{c.ID, b.ID, a.ID}}, map[uuid.UUID]library.Episode{a.ID: a, b.ID: b, c.ID: c}, nil)
	if len(f.Episodes) != 3 || f.Episodes[0].Number != 9 || f.Episodes[1].Number != 1 {
		t.Errorf("%+v", f.Episodes)
	}
}

func TestRenameLeavesAlone(t *testing.T) {
	for name, c := range map[string]struct {
		before, between func(h *house)
		preview, after  string // in a row's problem
	}{
		"another title in the folder": {before: func(h *house) {
			film := h.title(metadata.LibraryTV, "Inside", "9", "Dark Matter/Inside")
			h.put(film, "x.nfo")
		}, preview: "Its folder also holds Inside"},
		"a folder that's a link": {before: func(h *house) {
			h.must(os.Rename(h.show.Path, h.show.Path+"-real"))
			h.must(os.Symlink(h.show.Path+"-real", h.show.Path))
		}, preview: "is a link"},
		"the new folder is there": {before: func(h *house) {
			h.must(os.Mkdir(filepath.Join(h.tv, newShow), 0o755))
		}, preview: "There is a " + newShow + " already"},
		"a root folder inside it": {before: func(h *house) {
			h.must(os.Mkdir(filepath.Join(h.show.Path, "anime"), 0o755))
			h.exec("INSERT INTO root_folders (id, library, path) VALUES (?, 'anime', ?)", db.NewID(), filepath.Join(h.show.Path, "anime"))
		}, preview: "The root folder"},
		"the new folder is made since": {between: func(h *house) { h.must(os.Mkdir(filepath.Join(h.tv, newShow), 0o755)) }, after: "It has changed since the preview"},
		"two titles for one folder": {before: func(h *house) {
			h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, Settings{Folder: "{Series Title}s", Season: plainNames.Season, Specials: plainNames.Specials, File: plainNames.File}))
			h.put(h.title(metadata.LibraryTV, "Dark matter", "8", "dm"), "x")
		}, preview: "Another title would get the folder"},
		"a file added since": {between: func(h *house) { h.put(h.show, "Season 1/one.de.srt") }, after: "It has changed since the preview"},
		"a file changed since": {between: func(h *house) {
			h.must(os.WriteFile(filepath.Join(h.show.Path, "Season 1/one.mkv"), []byte("other"), 0o644))
		}, after: "It has changed since the preview"},
		"an import that isn't finished": {between: func(h *house) {
			h.exec("UPDATE downloads SET state = 'importing'")
			h.exec("UPDATE import_files SET state = 'planned'")
		}, after: "An import for this title isn't finished"},
		"season folders being merged": {between: func(h *house) {
			h.exec("INSERT INTO season_merges (id, title_id, season, root, folder, state) VALUES (?, ?, 1, ?, 'Dark Matter/Season 01', 'moving')", db.NewID(), h.show.ID, h.tv)
		}, after: "still merging"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHouse(t)
			h.messy()
			if c.before != nil {
				c.before(h)
			}
			_, r := h.preview(metadata.LibraryTV)
			if !strings.Contains(lines(r.Rows), c.preview) {
				t.Errorf("no %q in\n%s", c.preview, lines(r.Rows))
			}
			if c.between != nil {
				c.between(h)
			}
			r = h.apply(metadata.LibraryTV, r)
			if _, err := os.Lstat(h.show.Path); err != nil || r.State != Done {
				t.Error("the folder went", err, r.State)
			}
			if c.after != "" {
				if !strings.Contains(r.Rows[0].Problem, c.after) {
					t.Errorf("no %q in\n%s", c.after, lines(r.Rows))
				}
				if _, err := os.Lstat(filepath.Join(h.show.Path, "Season 1/one.mkv")); err != nil {
					t.Error("a file went", err)
				}
			}
		})
	}
}

// A file that went missing isn't there to be renamed, and a title without any
// has no folder yet.
func TestRenameMissingFiles(t *testing.T) {
	h := newHouse(t)
	h.have(h.show, "Season 01/a.mkv", "", "S01E01")
	h.exec("UPDATE media_files SET missing_since = now()")
	h.must(os.RemoveAll(h.show.Path))
	if _, r := h.preview(metadata.LibraryTV); len(r.Rows) != 0 {
		t.Error(lines(r.Rows))
	}
	h.put(h.show, "tvshow.nfo")
	_, r := h.preview(metadata.LibraryTV)
	same(t, "with a folder", lines(r.Rows), "Dark Matter > "+newShow)
	h.exec("UPDATE titles SET path = ? WHERE id = ?", h.tv, h.show.ID)
	_, r = h.preview(metadata.LibraryTV)
	if !strings.Contains(lines(r.Rows), "It has no folder of its own") {
		t.Error("the root folder itself", lines(r.Rows))
	}
}

// What is in a file has to be known if its name says so.
func TestRenameWaitsForDetails(t *testing.T) {
	h := newHouse(t)
	h.have(h.film, "a.mkv", "webdl-1080p")
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryMovies, Settings{Folder: "{Movie Title} ({Release Year})", File: "{Movie Title} ({Release Year}) {MediaInfo VideoCodec}"}))
	_, r := h.preview(metadata.LibraryMovies)
	if r.Changes != 1 || r.Problems != 1 {
		t.Errorf("%d changes, %d problems", r.Changes, r.Problems)
	}
	same(t, "unread", lines(r.Rows), "Some Movie/a.mkv ! Curator hasn't read what is in this file yet, and the name says so\nSome Movie > Some Movie (2015)")
	h.exec(`UPDATE media_files SET probe_needed = false, probe = '{"video":{"codec":"av1","width":1920,"height":1080}}'`)
	_, r = h.preview(metadata.LibraryMovies)
	same(t, "read", lines(r.Rows), "Some Movie/a.mkv > Some Movie (2015)/Some Movie (2015) AV1.mkv\nSome Movie > Some Movie (2015)")
}

func TestRenameWithCustomFormats(t *testing.T) {
	h := newHouse(t)
	ps := profile.NewStore(h.db, func(context.Context) (customformat.Origin, string, error) { return customformat.TRaSH, "", nil })
	scores := []profile.Score{}
	for name, shown := range map[string]bool{"GRP": true, "Hidden": false} {
		def, err := json.Marshal(customformat.Definition{Name: name, IncludeWhenRenaming: shown,
			Conditions: []customformat.Condition{{Name: "x", Type: "release_title", Pattern: "one", Required: true}}})
		h.must(err)
		id, score := db.NewID(), 5
		h.exec("INSERT INTO custom_formats (id, app, origin, definition) VALUES (?, 'sonarr', 'user', ?::jsonb)", id, string(def))
		scores = append(scores, profile.Score{FormatID: id, User: &score})
	}
	p, err := ps.Create(h.ctx, profile.Profile{App: customformat.Sonarr, Origin: customformat.User, Prefer: customformat.User, Name: "Test", Scores: scores, Settings: profile.Settings{
		Qualities: []profile.QualityItem{{Name: "bluray-1080p", Qualities: []string{"bluray-1080p"}, Allowed: true}}, UpgradeUntil: "bluray-1080p", MinUpgradeScore: 1, Language: "any"}})
	h.must(err)
	h.must(ps.SetLibraryDefault(h.ctx, metadata.LibraryTV, &p.ID))
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, Settings{Folder: "{Series Title}", Season: "Season {season}", Specials: "Specials", File: "S{season:00}E{episode:00} {[Custom Formats]}"}))
	h.have(h.show, "Season 1/one.mkv", "", "S01E01")
	h.have(h.show, "Season 1/two.mkv", "", "S01E02")
	_, r := h.preview(metadata.LibraryTV)
	same(t, "names", lines(r.Rows), "Dark Matter/Season 1/one.mkv > Dark Matter/Season 1/S01E01 [GRP].mkv\nDark Matter/Season 1/two.mkv > Dark Matter/Season 1/S01E02.mkv")
	h.apply(metadata.LibraryTV, r)
	if _, again := h.preview(metadata.LibraryTV); len(again.Rows) != 0 {
		t.Errorf("the new name matches other formats:\n%s", lines(again.Rows))
	}
}

// Only what the user looked at is done, and one thing at a time.
func TestRenameApproval(t *testing.T) {
	h := newHouse(t)
	h.messy()
	_, err := h.Preview(h.ctx, metadata.LibraryTV, Settings{})
	refusedWith(t, err, "Save the formats first")
	id, err := h.Preview(h.ctx, metadata.LibraryTV, plainNames)
	h.must(err)
	_, err = h.Preview(h.ctx, metadata.LibraryTV, plainNames)
	refusedWith(t, err, "still busy")
	_, err = h.Apply(h.ctx, metadata.LibraryTV, plainNames, "")
	refusedWith(t, err, "no longer up to date")
	h.must(h.run(h.ctx, id))
	rev := h.state(id).Revision
	_, err = h.Apply(h.ctx, metadata.LibraryAnime, plainNames, rev)
	refusedWith(t, err, "no longer up to date")
	if err := h.Undo(h.ctx, metadata.LibraryTV, id); !errors.Is(err, ErrNotFound) {
		t.Error("a preview was undone", err)
	}
	other := plainNames
	other.Season = "S{season:00}"
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, other))
	for _, f := range []Settings{plainNames, other} {
		_, err = h.Apply(h.ctx, metadata.LibraryTV, f, rev)
		refusedWith(t, err, "no longer up to date")
	}
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, plainNames))
	_, err = h.Apply(h.ctx, metadata.LibraryTV, plainNames, rev)
	h.must(err)
	_, err = h.Preview(h.ctx, metadata.LibraryTV, plainNames)
	refusedWith(t, err, "still busy")
	h.must(h.run(h.ctx, id))
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, other))
	_, r := h.preview(metadata.LibraryTV)
	h.apply(metadata.LibraryTV, r)
	refusedWith(t, h.Undo(h.ctx, metadata.LibraryTV, id), "Undo the later rename")
	if _, err := h.Report(h.ctx, metadata.LibraryMovies, id, 0); !errors.Is(err, ErrNotFound) {
		t.Error("another library's report", err)
	}
}

func TestRenameReportPages(t *testing.T) {
	h := newHouse(t)
	for i := range 150 {
		h.put(h.title(metadata.LibraryTV, fmt.Sprintf("Show %03d", i), fmt.Sprint(1000+i), fmt.Sprintf("s%03d", i)), "x")
	}
	id, r := h.preview(metadata.LibraryTV)
	next, err := h.Report(h.ctx, metadata.LibraryTV, id, len(r.Rows))
	h.must(err)
	if r.Changes != 150 || r.Problems != 0 || next.Changes != 150 {
		t.Errorf("%d changes and %d problems, then %d", r.Changes, r.Problems, next.Changes)
	}
	if len(r.Rows) != pageSize || !r.More || len(next.Rows) != 50 || next.More || next.Revision != r.Revision || next.Rows[0].From != "s100" {
		t.Errorf("%d %v, then %d %v", len(r.Rows), r.More, len(next.Rows), next.More)
	}
}

// A job that was lost is queued again when Curator starts.
func TestRenameResumed(t *testing.T) {
	h := newHouse(t)
	id, err := h.Preview(h.ctx, metadata.LibraryTV, plainNames)
	h.must(err)
	h.exec("DELETE FROM jobs")
	h.must(h.Resume(h.ctx))
	h.must(h.Resume(h.ctx))
	var n int
	h.must(h.db.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind = ? AND payload->>'rename' = ?", Job, id.String()).Scan(h.ctx, &n))
	if n != 1 {
		t.Errorf("%d jobs", n)
	}
	h.must(h.giveUp(h.ctx, id, errors.New("the disk is gone")))
	if s := h.state(id); s.State != Failed || !strings.Contains(s.Message, "the disk is gone") {
		t.Errorf("%+v", s)
	}
}

// Names that only get other capitals. On most filesystems that's a rename like
// any other; where case is ignored, a file is in its own way. docs/BETA-5-HANDOFF.md
// says how to run this on such a filesystem.
func TestRenameOnlyCapitals(t *testing.T) {
	h := newHouse(t)
	h.must(os.WriteFile(filepath.Join(h.tv, "Probe"), nil, 0o644))
	ignored := ignoresCase(filepath.Join(h.tv, "Probe"))
	h.must(os.Remove(filepath.Join(h.tv, "Probe")))
	if os.Getenv("CURATOR_TEST_IGNORES_CASE") != "" && !ignored {
		t.Fatal("this filesystem doesn't ignore case")
	}
	h.exec("UPDATE titles SET path = ? WHERE id = ?", filepath.Join(h.tv, strings.ToLower(newShow)), h.show.ID)
	var err error
	h.show, err = h.lib.Title(h.ctx, h.show.ID)
	h.must(err)
	h.have(h.show, "season 01/dark matter - s01e01 - part a.mkv", "", "S01E01")
	h.put(h.show, "season 01/dark matter - s01e01 - part a.en.srt")
	season := "Season 01"
	if ignored {
		season = "season 01" // it's the same folder, so it stays
	}
	old := strings.ToLower(newShow)
	disk, records := tree(t, h.tv), h.recorded()
	for n := 0; ; n++ {
		id, r := h.preview(metadata.LibraryTV)
		same(t, "the preview", lines(r.Rows), old+"/season 01/dark matter - s01e01 - part a.mkv > "+newShow+"/"+season+"/Dark Matter - S01E01 - Part A.mkv\n"+
			old+"/season 01/dark matter - s01e01 - part a.en.srt > "+newShow+"/"+season+"/Dark Matter - S01E01 - Part A.en.srt\n"+old+" > "+newShow)
		h.crash(n)
		h.apply(metadata.LibraryTV, r)
		hit := n > 0 && h.crashed(n)
		h.must(h.run(h.ctx, id))
		if got := tree(t, h.tv); h.state(id).State != Done || !strings.Contains(got, newShow+"/"+season+"/Dark Matter - S01E01 - Part A.en.srt") || strings.Contains(got, "part a.mkv =") {
			t.Fatalf("crash %d: %+v\n%s", n, h.state(id), got)
		}
		if now := h.recorded(); !strings.Contains(now, newShow+"/"+season+"/Dark Matter - S01E01 - Part A.mkv") {
			t.Fatalf("crash %d: %s", n, now)
		}
		h.crash(n)
		h.must(h.Undo(h.ctx, metadata.LibraryTV, id))
		h.must(h.run(h.ctx, id))
		h.must(h.run(h.ctx, id))
		same(t, fmt.Sprintf("crash %d: the disk after undoing", n), tree(t, h.tv), disk)
		same(t, fmt.Sprintf("crash %d: the records after undoing", n), h.recorded(), records)
		if t.Failed() || n > 0 && !hit {
			break
		}
	}

	// A crash halfway through changing capitals leaves a third name.
	between := func(name string) string {
		sum := sha256.Sum256([]byte(strings.ToLower(name)))
		return filepath.Join(filepath.Dir(name), ".curator-rename-"+hex.EncodeToString(sum[:16]))
	}
	for name, at := range map[string]struct {
		write int
		dir   string
		found string
	}{
		"a file":     {2, filepath.Join(h.tv, old, "season 01"), "Dark Matter - S01E01 - Part A.mkv"},
		"the folder": {5, h.tv, newShow},
	} {
		id, r := h.preview(metadata.LibraryTV)
		h.crash(at.write)
		h.apply(metadata.LibraryTV, r)
		dir := at.dir
		if !ignored && name == "a file" {
			dir = filepath.Join(h.tv, old, "Season 01")
		}
		if !transfer.Listed(dir, at.found) || strings.Contains(h.recorded(), at.found) || h.state(id).State != renaming {
			t.Fatalf("%s: that wasn't the write meant:\n%s", name, tree(t, h.tv))
		}
		h.must(os.Rename(filepath.Join(dir, at.found), filepath.Join(dir, filepath.Base(between(at.found)))))
		if !ignored && name == "a file" { // there its old name is in another folder
			h.must(os.Rename(filepath.Join(dir, filepath.Base(between(at.found))), filepath.Join(h.tv, old, "season 01", filepath.Base(between(at.found)))))
		}
		h.must(h.run(h.ctx, id))
		if got := tree(t, h.tv); h.state(id).State != Done || !strings.Contains(got, newShow+"/"+season+"/Dark Matter - S01E01 - Part A.mkv") || strings.Contains(got, ".curator") {
			t.Fatalf("%s: %+v\n%s", name, h.state(id), got)
		}
		h.crash(0)
		h.must(h.Undo(h.ctx, metadata.LibraryTV, id))
		h.must(h.run(h.ctx, id))
		same(t, name+": the disk after undoing", tree(t, h.tv), disk)
	}
}

// Names that lost their release group get it back from the NFO, once the user
// has seen it in the preview.
func TestRenameRestoresGroupFromNFO(t *testing.T) {
	h := newHouse(t)
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, Settings{Folder: "{Series Title}", Season: "Season {season}", Specials: "Specials", File: "{Series Title} - S{season:00}E{episode:00} {[Quality Full]}{-Release Group}"}))
	h.have(h.show, "Season 1/Dark Matter - S01E01 [WEBDL-1080p].mkv", "webdl-1080p", "S01E01")
	h.have(h.show, "Season 1/Dark Matter - S01E02 [WEBDL-1080p]-GRP.mkv", "webdl-1080p", "S01E02")
	h.exec("UPDATE media_files SET parsed = parsed - 'group' WHERE path LIKE '%S01E01%'")
	h.put(h.show, "Season 1/Dark.Matter.S01E01.1080p.WEB-DL.x264-LOST.nfo")
	before := tree(t, h.tv)
	_, r := h.preview(metadata.LibraryTV)
	same(t, "preview", lines(r.Rows), "Dark Matter/Season 1/Dark Matter - S01E01 [WEBDL-1080p].mkv > Dark Matter/Season 1/Dark Matter - S01E01 [WEBDL-1080p]-LOST.mkv")
	same(t, "disk", tree(t, h.tv), before)
	h.apply(metadata.LibraryTV, r)
	if _, err := os.Stat(filepath.Join(h.show.Path, "Season 1/Dark Matter - S01E01 [WEBDL-1080p]-LOST.mkv")); err != nil {
		t.Error(err)
	}
	if _, again := h.preview(metadata.LibraryTV); len(again.Rows) != 0 {
		t.Errorf("it isn't settled:\n%s", lines(again.Rows))
	}
}
