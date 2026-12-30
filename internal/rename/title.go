package rename

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/naming"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/transfer"
)

// maxEntries is how many files a title's folder may have.
const maxEntries = 100_000

// planTitle says what a title's folder and files are to be called. It returns
// nil if they are called that already. Nothing is changed.
func (s *Service) planTitle(ctx context.Context, t library.Title, set Settings) (*titleRow, error) {
	root, err := s.root(ctx, t)
	if err != nil {
		return nil, err
	}
	r := &titleRow{ID: db.NewID(), TitleID: t.ID, Root: root, Folder: t.Path, NewFolder: t.Path, State: planned}
	files, err := s.library.Files(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(f library.MediaFile) bool { return !f.MissingSince.IsZero() })
	if _, err := os.Lstat(t.Path); errors.Is(err, fs.ErrNotExist) && len(files) == 0 {
		return nil, nil // it has nothing yet
	}
	if r.Problem, err = s.unfit(ctx, t, root); r.Problem != "" || err != nil {
		return r, err
	}
	there, sizes, why, err := look(ctx, t.Path)
	if err != nil {
		return nil, err
	}
	if r.Problem = why; why != "" {
		return r, nil
	}
	known, err := s.decisions.Describe(ctx, t)
	if err != nil {
		return nil, err
	}
	name := titleOf(known)
	want, problems, err := s.names(ctx, known, name, files, set)
	if err != nil {
		return nil, err
	}
	if t.Kind == metadata.Series && ignoresCase(t.Path) {
		// A folder that differs only in capitals is the same one here.
		for was, to := range want {
			want[was] = spelled(there, to)
		}
	}
	for _, m := range planFiles(there, want) {
		f := sizes[m.Was]
		r.Moves = append(r.Moves, moveRow{ID: db.NewID(), TitleRow: r.ID, Was: m.Was, Path: m.Path, Problem: m.Problem, Size: f.size, ModifiedAt: f.modified})
	}
	for _, was := range slices.Sorted(maps.Keys(problems)) {
		f := sizes[was]
		r.Moves = append(r.Moves, moveRow{ID: db.NewID(), TitleRow: r.ID, Was: was, Problem: problems[was], Size: f.size, ModifiedAt: f.modified})
	}
	folder, err := set.title(name)
	switch to := filepath.Join(filepath.Dir(t.Path), folder); {
	case err != nil:
		r.Problem = err.Error()
	case to != t.Path:
		r.NewFolder = to
		if r.Problem, err = s.taken(ctx, t, to); err != nil {
			return nil, err
		}
	}
	if len(r.Moves) == 0 && r.NewFolder == r.Folder && r.Problem == "" {
		return nil, nil
	}
	return r, nil
}

func (s *Service) root(ctx context.Context, t library.Title) (string, error) {
	all, err := s.library.RootFolders(ctx)
	if err != nil {
		return "", err
	}
	for _, f := range all {
		if f.ID == t.RootFolderID {
			return filepath.Clean(f.Path), nil
		}
	}
	return "", fmt.Errorf("%s has no root folder", t.Name)
}

// unfit says why nothing of a title can be renamed.
func (s *Service) unfit(ctx context.Context, t library.Title, root string) (string, error) {
	if rel, err := filepath.Rel(root, t.Path); err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "It has no folder of its own inside " + root, nil
	}
	conf, err := s.library.Confiner(ctx)
	if err != nil {
		return "", err
	}
	real, err := conf.Check(t.Path)
	if r, ok := library.IsRefused(err); ok {
		return r.Reason, nil
	}
	if err != nil {
		return "", err
	}
	if base, err := filepath.EvalSymlinks(root); err != nil || filepath.Join(base, strings.TrimPrefix(t.Path, root)) != real {
		return t.Path + " is a link or lies behind one, which Curator doesn't follow", nil
	}
	for _, f := range conf.Folders() {
		if strings.HasPrefix(f+"/", t.Path+"/") {
			return "The root folder " + f + " is inside it", nil
		}
	}
	var other string
	err = s.db.Bun.NewRaw(`SELECT name FROM titles WHERE id <> ?0 AND (path = ?1 OR starts_with(path, ?1 || '/') OR starts_with(?1, path || '/'))
		UNION ALL SELECT t.name FROM media_files f JOIN titles t ON t.id = f.title_id WHERE f.title_id <> ?0 AND starts_with(f.path, ?1 || '/') LIMIT 1`,
		t.ID, t.Path).Scan(ctx, &other)
	if db.IsNoRows(err) {
		return "", nil
	}
	return "Its folder also holds " + other, err
}

// taken says why a title's folder can't get a name.
func (s *Service) taken(ctx context.Context, t library.Title, to string) (string, error) {
	other, err := s.db.Bun.NewSelect().Table("titles").Where("path = ? AND id <> ?", to, t.ID).Exists(ctx)
	if err != nil {
		return "", err
	}
	now, serr := os.Lstat(to)
	was, werr := os.Lstat(t.Path)
	switch {
	case other:
		return filepath.Base(to) + " is another title's folder", nil
	case serr == nil && (werr != nil || !os.SameFile(now, was)):
		return "There is a " + filepath.Base(to) + " already", nil
	case serr != nil && !errors.Is(serr, fs.ErrNotExist):
		return plain(serr), nil
	}
	return "", nil
}

type stat struct {
	size     int64
	modified time.Time
}

// look lists what is in a title's folder.
func look(ctx context.Context, dir string) (out []file, sizes map[string]stat, why string, err error) {
	sizes = map[string]stat{}
	bad := ""
	err = filepath.WalkDir(dir, func(at string, e fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if e.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, at)
		if err != nil {
			return err
		}
		if !utf8.ValidString(rel) {
			bad = fmt.Sprintf("The name of %q isn't valid UTF-8, so Curator can't keep track of it; rename it first", rel)
			return fs.SkipAll
		}
		if len(out) == maxEntries {
			bad = fmt.Sprintf("It has more than %d files", maxEntries)
			return fs.SkipAll
		}
		out = append(out, file{Path: rel, Special: !e.Type().IsRegular()})
		st, err := e.Info()
		if err != nil {
			return err
		}
		sizes[rel] = stat{st.Size(), st.ModTime()}
		return nil
	})
	switch {
	case ctx.Err() != nil:
		return nil, nil, "", ctx.Err()
	case err != nil:
		return nil, nil, "Its folder can't be read: " + plain(err), nil
	}
	return out, sizes, bad, nil
}

// titleOf is a title as names have it.
func titleOf(t decision.Title) naming.Title {
	out := naming.Title{Movie: t.Kind == metadata.Movie, Anime: t.Library.Anime(), Name: t.Name, Year: t.Year, Source: t.SourceProvider,
		IDs: map[metadata.Provider]string{}, Original: t.Info.OriginalName, Translations: map[string]string{}}
	for _, id := range t.IDs {
		if out.IDs[id.Provider] == "" {
			out.IDs[id.Provider] = id.Value
		}
	}
	out.IDs[t.SourceProvider] = t.SourceID
	for _, a := range t.Info.Aliases {
		if a.Type == metadata.AltTranslation && a.Language != "" && out.Translations[strings.ToLower(a.Language)] == "" {
			out.Translations[strings.ToLower(a.Language)] = a.Name
		}
	}
	for _, c := range t.Info.Certifications { // as Sonarr and Radarr, whose country is the US unless told otherwise
		if c.Country == "US" && c.Rating != "" && out.Certification == "" {
			out.Certification = c.Rating
		}
	}
	if t.Info.Collection != nil {
		out.Collection = t.Info.Collection.Name
	}
	if len(t.Info.Networks) > 0 {
		out.Network = t.Info.Networks[0]
	}
	return out
}

// names says what a title's files are to be called, inside its folder, and
// why some can't be named.
func (s *Service) names(ctx context.Context, t decision.Title, name naming.Title, files []library.MediaFile, set Settings) (want, problems map[string]string, err error) {
	want, problems = map[string]string{}, map[string]string{}
	eps := map[uuid.UUID]library.Episode{}
	if t.Kind == metadata.Series {
		all, err := s.library.Episodes(ctx, t.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, e := range all {
			eps[e.ID] = e
		}
	}
	formats, err := s.decisions.FormatsInNames(ctx, t, files)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		was, ok := strings.CutPrefix(f.Path, t.Path+"/")
		if !ok {
			continue // not in the title's folder, so it isn't Curator's to name
		}
		want[was] = was
		if naming.NeedsMedia(set.File, name.Movie) && f.Probed() == nil {
			problems[was] = unread
			if f.ProbeError != "" {
				problems[was] = "Curator can't read what is in this file: " + f.ProbeError
			}
			continue
		}
		to, err := set.inside(fileOf(name, f, eps, formats[f.ID]))
		if err != nil {
			problems[was] = capital(err.Error())
			continue
		}
		want[was] = to
	}
	return want, problems, nil
}

func fileOf(t naming.Title, f library.MediaFile, eps map[uuid.UUID]library.Episode, formats []string) naming.File {
	var p library.ParsedFile
	_ = json.Unmarshal(f.Parsed, &p)
	ext := filepath.Ext(f.Path)
	out := naming.File{Title: t, Version: p.Version, Group: p.Group, Edition: p.Edition, Formats: formats, Release: f.ReleaseName,
		Current: strings.TrimSuffix(filepath.Base(f.Path), ext), Ext: ext, Media: f.Probed()}
	if q, ok := quality.ByKey(p.Quality); ok && q.Key != quality.KeyUnknown {
		out.Quality = q.Name()
	}
	for _, id := range f.EpisodeIDs {
		if e, ok := eps[id]; ok {
			ep := naming.Episode{Season: e.Season, Number: e.Number, Absolute: e.Absolute, Name: e.Name}
			if !e.Aired.IsZero() {
				ep.Aired = e.Aired.Format(time.DateOnly)
			}
			out.Episodes = append(out.Episodes, ep)
		}
	}
	slices.SortFunc(out.Episodes, func(a, b naming.Episode) int {
		if a.Season != b.Season {
			return a.Season - b.Season
		}
		return a.Number - b.Number
	})
	return out
}

// ignoresCase reports whether a folder's filesystem takes other capitals for
// the same name.
func ignoresCase(dir string) bool {
	base := filepath.Base(dir)
	other := strings.Map(func(r rune) rune {
		if unicode.IsUpper(r) {
			return unicode.ToLower(r)
		}
		return unicode.ToUpper(r)
	}, base)
	a, err := os.Lstat(dir)
	b, err2 := os.Lstat(filepath.Join(filepath.Dir(dir), other))
	return other != base && err == nil && err2 == nil && os.SameFile(a, b) && !transfer.Listed(filepath.Dir(dir), other)
}

// spelled is a path with its folders written as they are on disk.
func spelled(there []file, to string) string {
	dir := filepath.Dir(to)
	for _, f := range there {
		for d := filepath.Dir(f.Path); d != "."; d = filepath.Dir(d) {
			if fold(d) == fold(dir) {
				return filepath.Join(d, filepath.Base(to))
			}
		}
	}
	return to
}

// plain is an error without the path, which the message has already.
func plain(err error) string {
	if p := (*fs.PathError)(nil); errors.As(err, &p) {
		return p.Err.Error()
	}
	return err.Error()
}

func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// SeasonFolder is what a season's folder is called by the library's formats.
func SeasonFolder(ctx context.Context, d *db.DB, decisions *decision.Service, t library.Title, season int) (string, error) {
	set, err := ReadSettings(ctx, d, t.Library)
	if err != nil {
		return "", err
	}
	known, err := decisions.Describe(ctx, t)
	if err != nil {
		return "", err
	}
	return set.season(titleOf(known), season)
}

// unread is the problem of a file that only waits for Curator to read it.
const unread = "Curator hasn't read what is in this file yet, and the name says so"
