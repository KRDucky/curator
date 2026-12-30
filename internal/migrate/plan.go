package migrate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser"
)

// SourceLibrary, chosen for a root, keeps the library the source gives each
// title, such as Sonarr's anime series type.
const SourceLibrary metadata.Library = "source"

func destination(lib metadata.Library) bool {
	return lib == SourceLibrary || slices.Contains(metadata.Libraries, lib)
}

// Plan resolves only explicitly mapped roots. A source cannot grant itself
// access to a directory by returning an arbitrary absolute path.
func Plan(s Source, rows []Entry) error {
	if s.Library != "" && !destination(s.Library) {
		return errors.New("unknown destination library")
	}
	roots := map[string]string{}
	destinations := map[string]metadata.Library{}
	for from, to := range s.Roots {
		from = normalizeRoot(from)
		clean, err := library.CleanFolder(to)
		if from == "" || roots[from] != "" || err != nil || clean == "/" {
			return fmt.Errorf("invalid or repeated root mapping %q", from)
		}
		roots[from] = clean
		destinations[from] = s.Library
	}
	assigned := map[string]bool{}
	for from, lib := range s.RootLibraries {
		key := normalizeRoot(from)
		if roots[key] == "" || assigned[key] || !destination(lib) {
			return fmt.Errorf("invalid or repeated destination library for root %q", from)
		}
		destinations[key] = lib
		assigned[key] = true
	}
	seen := map[string]int{}
	for i := range rows {
		e := &rows[i]
		if e.Problem != "" {
			continue
		}
		p := strings.ReplaceAll(e.SourcePath, "\\", "/")
		longest := ""
		for from, to := range roots {
			if len(p) > len(from) && p[len(from)] == '/' && rootKey(p[:len(from)]) == from && len(from) > len(longest) {
				longest = from
				e.Root = to
			}
		}
		if longest == "" {
			e.Problem = "map this source root to its mounted Curator folder"
			continue
		}
		switch chosen := destinations[longest]; {
		case chosen == "":
			e.Problem = "choose a destination library for source root " + longest
			continue
		case chosen == SourceLibrary:
		case chosen.Kind() != e.Library.Kind():
			e.Problem = "library kind does not match"
			continue
		default:
			e.Library = chosen
		}
		folder, err := library.CleanFolder(e.Root + p[len(longest):])
		if err != nil || folder == e.Root {
			e.Problem = "invalid title folder"
			continue
		}
		e.Folder = folder
		conf := library.NewConfiner(e.Root)
		resolved, err := conf.Check(folder)
		root, rootErr := conf.Check(e.Root)
		if err != nil || rootErr != nil || resolved == root {
			e.Problem = "folder escapes its mapped root or root is unavailable"
			continue
		}
		st, err := os.Stat(resolved)
		if s.IncludeWanted && e.NoFiles && e.Monitored && errors.Is(err, os.ErrNotExist) && absentLeaf(folder) {
			e.Wanted = true
		} else if err != nil || !st.IsDir() {
			e.Problem = "title folder is missing or not mounted"
			continue
		}
		if j, ok := seen[resolved]; ok {
			rows[j].Problem = "more than one source title uses this folder: " + resolved
			e.Problem = rows[j].Problem
		} else {
			seen[resolved] = i
		}
		if e.Problem == "" {
			e.Problem = e.validate()
		}
	}
	refuseSharedIDs(rows)
	counts := map[string]map[metadata.Library]int{}
	for _, e := range rows {
		if e.Problem != "" {
			continue
		}
		if counts[e.Root] == nil {
			counts[e.Root] = map[metadata.Library]int{}
		}
		counts[e.Root][e.Library]++
	}
	for i := range rows {
		e := &rows[i]
		libraries := counts[e.Root]
		e.MixedRoot = len(libraries) > 1
		for _, lib := range metadata.Libraries {
			if libraries[lib] > libraries[e.RootLibrary] {
				e.RootLibrary = lib
			}
		}
	}
	return nil
}

// refuseSharedIDs leaves every title for review whose provider ID another
// source title claims too, even one that couldn't be imported itself: Curator
// can't tell which of them is right.
func refuseSharedIDs(rows []Entry) {
	type claim struct {
		kind metadata.Kind
		id   metadata.ID
	}
	type claimants struct {
		first []int // enough to name a few others
		count int
	}
	claims := map[claim]*claimants{}
	for i, e := range rows {
		for _, id := range e.IDs {
			c := claim{e.Library.Kind(), id}
			if claims[c] == nil {
				claims[c] = &claimants{}
			}
			claims[c].count++
			if len(claims[c].first) <= fewNames {
				claims[c].first = append(claims[c].first, i)
			}
		}
	}
	for i := range rows {
		e := &rows[i]
		for _, id := range e.IDs {
			shared := claims[claim{e.Library.Kind(), id}]
			if e.Problem != "" || shared.count < 2 {
				continue
			}
			var others []string
			for _, j := range shared.first {
				if j != i && len(others) < fewNames {
					others = append(others, fmt.Sprintf("%q", shorten(rows[j].Name)))
				}
			}
			e.Problem = fmt.Sprintf("the source also gives %s to %s, correct it there and preview again", id, few(others, shared.count-1))
		}
	}
}

// Require an existing parent and a genuinely absent leaf, never a dangling
// symlink or a missing intermediate mount.
func absentLeaf(folder string) bool {
	parent, err := os.Stat(filepath.Dir(folder))
	if err != nil || !parent.IsDir() {
		return false
	}
	_, err = os.Lstat(folder)
	return errors.Is(err, os.ErrNotExist)
}

func (e Entry) validate() string {
	if strings.TrimSpace(e.Name) == "" {
		return "source title has no name"
	}
	used := map[metadata.Provider]string{}
	for _, id := range e.IDs {
		v := id.Value
		if id.Provider == metadata.IMDb {
			v = strings.TrimPrefix(v, "tt")
		}
		n, err := strconv.ParseUint(v, 10, 63)
		if id.Check() != nil || err != nil || n == 0 {
			return "invalid provider ID: " + id.String()
		}
		if old := used[id.Provider]; old != "" && old != id.Value {
			return "multiple IDs for " + string(id.Provider) + " require review"
		}
		used[id.Provider] = id.Value
	}
	if e.primary().Value == "" {
		return "no supported metadata source for this title"
	}
	tags, err := parser.ExtractIDs(filepath.Base(e.Folder))
	if err != nil {
		return "could not verify folder IDs"
	}
	for _, tag := range tags {
		if used[metadata.Provider(tag.Provider)] != tag.Value {
			return "folder ID disagrees with or is absent from the source: " + tag.String()
		}
	}
	return ""
}

func (e Entry) primary() metadata.ID {
	order := []metadata.Provider{metadata.TVDB, metadata.TMDB, metadata.AniList}
	if e.Library.Kind() == metadata.Movie {
		order = []metadata.Provider{metadata.TMDB, metadata.AniList, metadata.TVDB}
	}
	for _, p := range order {
		for _, id := range e.IDs {
			if id.Provider == p {
				return id
			}
		}
	}
	return metadata.ID{}
}

type Outcome struct {
	PresentFiles *int      `json:",omitempty"`
	Added        bool      `json:",omitempty"`
	TitleID      uuid.UUID `json:",omitzero"`
	Entry
	Status string
	Counts library.FileCounts
	Notes  []string
}

// Apply never changes an existing title's monitoring or moves files.
// A second run can safely resume an interrupted initial file scan.
func Apply(ctx context.Context, lib *library.Service, meta library.Metadata, e Entry) (out Outcome) {
	out.Entry = e
	out.Status = "review"
	if e.Problem != "" {
		return
	}
	fail := func(err error) Outcome { out.Problem = err.Error(); return out }
	if e.Root == "" || e.Root == "/" || !strings.HasPrefix(e.Folder, e.Root+"/") {
		return fail(errors.New("unmapped folder"))
	}
	if problem := e.validate(); problem != "" {
		return fail(errors.New(problem))
	}
	conf := library.NewConfiner(e.Root)
	resolved, err := conf.Check(e.Folder)
	if err != nil {
		return fail(err)
	}
	if root, err := conf.Check(e.Root); err != nil || root == resolved {
		return fail(errors.New("title folder resolves to the library root"))
	}
	if e.Wanted {
		if !e.NoFiles || !e.Monitored || !absentLeaf(e.Folder) {
			return fail(errors.New("wanted folder changed, preview again"))
		}
	} else if st, err := os.Stat(resolved); err != nil || !st.IsDir() {
		return fail(errors.New("title folder disappeared"))
	}
	store := lib.Store()
	title, err := store.TitleByPath(ctx, e.Folder)
	if err == nil {
		same, err := lib.SameIdentity(ctx, title, e.IDs)
		if err != nil {
			return fail(err)
		}
		if title.Library != e.Library || !same {
			return fail(errors.New("folder already belongs to a different library or provider identity"))
		}
		out.Status = "existing"
		if title.Tracked != e.Monitored || e.TrackNew != nil && title.TrackNew != *e.TrackNew {
			out.Problem = "existing title monitoring differs from source"
		}
		if e.episodeError != "" {
			out.Problem += " " + e.episodeError
		}
		if e.Episodes != nil {
			if err := monitoring(ctx, store, title, e.Episodes, false); err != nil {
				out.Problem += " " + err.Error()
			}
		}
	} else if !errors.Is(err, library.ErrNoTitle) {
		return fail(err)
	} else {
		if e.episodeError != "" {
			return fail(errors.New(e.episodeError))
		}
		id, tagged, err := lib.TaggedSource(ctx, e.Library, e.Folder)
		if err != nil {
			return fail(err)
		}
		if !tagged {
			id = e.primary()
		} else if !slices.Contains(e.IDs, id) {
			return fail(errors.New("folder source is absent from the source inventory"))
		}
		item, _, err := meta.Get(ctx, e.Library.Kind(), id)
		if err != nil {
			return fail(err)
		}
		for _, other := range e.IDs {
			if item.Has(other) {
				continue
			}
			for _, known := range item.IDs {
				if known.Provider == other.Provider && known.Provider.OnePerTitle(e.Library.Kind()) {
					return fail(fmt.Errorf("metadata disagrees with %s", other))
				}
			}
			out.Notes = append(out.Notes, "provider did not corroborate "+other.String())
		}
		roots, err := store.RootFolders(ctx)
		if err != nil {
			return fail(err)
		}
		if !slices.ContainsFunc(roots, func(r library.RootFolder) bool { return r.Path == e.Root || strings.HasPrefix(e.Root, r.Path+"/") }) {
			if _, err := store.AddRootFolder(ctx, e.RootLibrary, e.Root, false); err != nil {
				return fail(err)
			}
		}
		track := library.TrackNone
		if e.Monitored {
			track = library.TrackAll
		}
		add, err := lib.Add(ctx, library.AddRequest{Library: e.Library, ID: id, Folder: e.Folder, Track: track, TrackNew: e.TrackNew, Choose: !tagged})
		if err != nil {
			return fail(err)
		}
		out.Notes = append(out.Notes, add.Notes...)
		title = add.Title
		if e.Episodes != nil {
			if err := monitoring(ctx, store, title, e.Episodes, true); err != nil {
				out.Problem = err.Error()
			}
		}
		out.Status = "added"
		out.Added = true
	}
	out.TitleID = title.ID
	if e.Wanted {
		if !out.Added {
			files, err := store.Files(ctx, title.ID)
			if err != nil {
				return fail(err)
			}
			if len(files) > 0 {
				out.Problem += " existing title has no mounted folder; verify its files"
			}
		}
		out.Notes = append(out.Notes, "Wanted title only. No folder created or files scanned.")
		return out
	}
	scan, err := lib.RescanTitle(ctx, title.ID)
	if err != nil {
		out.Status = "scan failed"
		return fail(err)
	}
	out.Counts = scan.FileCounts
	present, err := store.PresentFileCount(ctx, title.ID)
	if err != nil {
		return fail(err)
	}
	out.PresentFiles = &present
	if present < e.ExpectedFiles {
		out.Problem += fmt.Sprintf(" found %d of at least %d expected media files. Check folder mapping and unmatched files", present, e.ExpectedFiles)
	}
	out.Notes = append(out.Notes, scan.Notes...)
	if scan.Unmatched > 0 {
		out.Problem += " some files require review"
	}
	return out
}
