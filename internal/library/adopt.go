package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/library/nfo"
	"github.com/KRDucky/curator/internal/metadata"
)

// Adopting records a folder that's already on disk as a title, with its
// files where they are. Nothing on disk changes. A folder is adopted only on
// a sure match (DESIGN.md, BUILD-PLAN milestone 4): provider IDs that all
// lead to one title (identify.go), or a title and year that match exactly
// one result. Anything else is kept as unmatched with the reason and the
// titles it might be.

// maxFilesPerFolder caps the files read from one title folder.
const maxFilesPerFolder = 50_000

// AdoptResult says what adopting one folder did.
type AdoptResult struct {
	Path  string
	Title *Title // nil when the folder wasn't adopted
	// Existing is true when the folder already was a title's.
	Existing bool
	// MatchedBy says how the folder was matched ("tvdb-73244 tag",
	// "title and year").
	MatchedBy string
	FileCounts
	// Reason says why the folder wasn't adopted.
	Reason string
	Notes  []string
}

// AdoptFolder adopts one folder into lib (the library of the root folder
// it's in when lib is ""). The folder must sit inside a root folder.
// Problems with the folder are kept as unmatched and reported in the
// result; the error is for failures of Curator itself.
func (s *Service) AdoptFolder(ctx context.Context, dir string, lib metadata.Library) (AdoptResult, error) {
	return s.adopt(ctx, dir, lib, nil)
}

// adoptChoice is what the user decided about a folder in a folder import.
type adoptChoice struct {
	row    uuid.UUID // the scan's folder, which notes a title that's added
	match  metadata.ID
	picked bool // the user picked match; else it's what the scan found
	track  TrackMode
}

// adopt is AdoptFolder; with a choice it adopts only what the user saw or
// picked, and a folder it can't adopt isn't kept as unmatched.
func (s *Service) adopt(ctx context.Context, dir string, lib metadata.Library, choice *adoptChoice) (AdoptResult, error) {
	res := AdoptResult{Path: dir}
	dir, err := CleanFolder(dir)
	if err != nil {
		return res, err
	}
	res.Path = dir
	conf, err := s.store.Confiner(ctx)
	if err != nil {
		return res, err
	}
	if _, err := conf.Check(dir); err != nil {
		return res, err
	}
	rf, err := rootFolderFor(ctx, s.store.db, dir)
	if err != nil {
		return res, err
	}
	if lib == "" {
		lib = rf.Library
	}
	if !validLibrary(lib) {
		return res, fmt.Errorf("unknown library %q", lib)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return res, refuse(fmt.Sprintf("%s isn't a folder Curator can read", dir))
	}
	if t, err := s.store.TitleByPath(ctx, dir); err == nil {
		res.Title, res.Existing = &t, true
		// A previous adoption may have stopped between adding the title
		// and reading the folder. Resume only that unfinished scan.
		if t.Kind == metadata.Series && entrySource(t.EpisodeSource().Provider) {
			waiting, err := s.store.waitingOnFolder(ctx, t.ID)
			if err != nil {
				return res, err
			}
			if waiting {
				scan, err := s.RescanTitle(ctx, t.ID)
				res.FileCounts, res.Notes = scan.FileCounts, scan.Notes
				return res, err
			}
		}
		return res, nil
	} else if !errors.Is(err, ErrNoTitle) {
		return res, err
	}

	unmatched := func(reason string, cands []Candidate, parsed any) (AdoptResult, error) {
		res.Reason = reason
		if choice != nil {
			return res, nil
		}
		b, _ := json.Marshal(parsed)
		return res, putUnmatched(ctx, s.store.db, &Unmatched{
			Path: dir, Kind: UnmatchedFolder, Library: lib, RootFolderID: rf.ID,
			Reason: reason, Candidates: cands, Parsed: b,
		})
	}

	name := ReadFolderName(filepath.Base(dir), lib.Kind())
	track := TrackAll
	var match Identity
	var ev []Evidence
	if choice != nil {
		track = choice.track
	}
	if choice != nil && choice.picked {
		match = Identity{Found: true, ID: choice.match, By: "your choice", tagged: true}
	} else if match, ev, err = s.sureMatch(ctx, conf, rf, dir, lib, name, nil); err != nil {
		return res, err
	}
	read, cands, by := folderRead{name, ev}, match.Candidates, match.By
	res.Notes = match.Notes
	if !match.Found {
		return unmatched(match.Reason, cands, read)
	}
	if choice != nil && match.ID != choice.match {
		return unmatched(fmt.Sprintf("it matches %s now, not %s as you saw; scan the folder again", tagText(match.ID), tagText(choice.match)), cands, read)
	}
	req := AddRequest{Library: lib, ID: match.ID, Folder: dir, Track: track, Choose: !match.tagged, same: match.same}
	if choice != nil {
		req.with = recordAdded(choice.row)
	}
	added, err := s.Add(ctx, req)
	if err != nil {
		if r, ok := IsRefused(err); ok {
			return unmatched(r.Reason, cands, read)
		}
		if ctx.Err() != nil {
			return res, err
		}
		return unmatched(fmt.Sprintf("matched %s, but its details couldn't be fetched: %v", by, err), cands, read)
	}
	res.Title, res.MatchedBy, res.Notes = &added.Title, by, append(res.Notes, added.Notes...)
	if match.tagged {
		res.Notes = s.noteBetterSource(ctx, added.Title, res.Notes)
	}
	if err := clearUnmatched(ctx, s.store.db, dir); err != nil {
		return res, err
	}
	if err := s.recordFiles(ctx, conf, rf, added.Title, &res); err != nil {
		return res, err
	}
	if added.Title.Kind == metadata.Series && entrySource(added.Title.EpisodeSource().Provider) {
		if err := s.store.filesRead(ctx, added.Title.ID); err != nil {
			return res, err
		}
		// Now that the files are known, they can say which season it is.
		_, note, err := s.syncAniListOrLater(ctx, added.Title, true)
		if err != nil {
			return res, err
		}
		res.Notes = append(res.Notes, note)
	}
	s.queueAutomaticNFO(ctx, added.Title, &res.Notes)
	s.log.Info("folder adopted", "path", dir, "title", added.Title.Name, "matched_by", by,
		"files", res.Files, "unmatched", res.Unmatched)
	return res, nil
}

// sureMatch is matchFolder without the matches that a name alone can't settle:
// a later part of a series, whose numbers may count from there.
func (s *Service) sureMatch(ctx context.Context, conf *Confiner, rf RootFolder, dir string, lib metadata.Library, name FolderName, extra []Evidence) (Identity, []Evidence, error) {
	match, ev, err := s.matchFolder(ctx, conf, rf, dir, lib, name, extra)
	if err != nil || !match.Found || !match.ByName || lib.Kind() != metadata.Series || match.ID.Provider.OnePerTitle(metadata.Series) {
		return match, ev, err
	}
	src, _, err := s.chooseSource(ctx, lib, match.ID, match.same, metadata.ID{})
	if err != nil {
		return match, ev, err
	}
	if s.laterPart(match.ID, src) {
		match.Found = false
		match.Reason = fmt.Sprintf("%s is a later part of a series at %s, so its episode numbers may count from there; pick the series, or add an ID tag to the folder name",
			tagText(match.ID), src.Provider.Name())
	}
	return match, ev, nil
}

// folderRead is what's kept of an unmatched folder: what its name says and
// the IDs found.
type folderRead struct {
	FolderName
	Evidence []Evidence `json:"evidence,omitempty"`
}

// matchFolder finds the title a folder is, by the IDs in its name and the
// folders above it, else by those inside it, else by its title and year.
// Without a sure match the Identity has the reason. The evidence is what was
// used. extra is evidence from elsewhere (what AniDB says of a file), which has to
// agree with the IDs in names and NFOs like any other.
func (s *Service) matchFolder(ctx context.Context, conf *Confiner, rf RootFolder, dir string, lib metadata.Library, name FolderName, extra []Evidence) (Identity, []Evidence, error) {
	idx, err := s.store.openNFOIndex(ctx, rf, lib, dir)
	if err != nil {
		return Identity{}, nil, err
	}
	defer idx.close()

	var notes []string
	obs, err := idx.titleNFO(ctx, lib.Kind())
	if err != nil {
		return Identity{}, nil, err
	}
	files, _, err := walkTitle(ctx, conf, dir, new([]string))
	if err != nil {
		return Identity{}, nil, err
	}
	// Inspect movie and anime-cour NFOs inside the folder as well as its
	// own NFO. Episode metadata is indexed but never used as title IDs.
	seen := map[string]bool{}
	for _, o := range obs {
		seen[o.Path] = true
	}
	for _, f := range files {
		if !IsVideo(f.rel) || extraReason(f.rel) != "" {
			continue
		}
		var local []nfoObservation
		if lib.Kind() == metadata.Movie {
			local, err = idx.fileNFO(ctx, lib.Kind(), f)
		} else {
			local, err = idx.seasonNFO(ctx, f)
		}
		if err != nil {
			return Identity{}, nil, err
		}
		for _, o := range local {
			if seen[o.Path] || o.Scope == nfo.Episode {
				continue
			}
			seen[o.Path] = true
			obs = append(obs, o)
		}
	}

	pathIDs := PathEvidence(dir, rf.Path, dir)
	localIDs := titleNFOEvidence(obs)
	ev := append(append(localIDs, pathIDs...), extra...)
	// IDs in the folder's own path identify it without a sidecar.
	if why := nfoProblem(obs, &notes, len(pathIDs) > 0); why != "" {
		return Identity{Conflict: true, Reason: why, Notes: notes}, ev, nil
	}
	// NFO titles are a stronger name hint than directory names. Explicit
	// IDs, including path tags, must still agree with one another.
	localName, why := nfoFolderName(name, obs)
	if why != "" && len(ev) == 0 {
		return Identity{Conflict: true, Reason: why, Notes: notes}, ev, nil
	}
	if why == "" {
		name = localName
	}
	inside := insideEvidence(files, rf.Path, dir, lib.Kind())
	if len(ev) > 0 {
		if len(distinct(ev)) > 128 {
			return Identity{Conflict: true, Reason: "too many explicit IDs to reconcile safely", Notes: notes}, ev, nil
		}
		l, err := s.newLookup(ctx, lib)
		if err != nil {
			return Identity{}, ev, err
		}
		id, err := l.identify(ctx, name, ev)
		id.Notes = append(notes, id.Notes...)
		if src, ok := l.taggedSource(filepath.Base(dir), ev); ok && id.Found && err == nil {
			id.ID, id.tagged = src, true
		}
		return id, ev, err
	}
	ev = inside
	switch {
	case len(ev) > maxFileIDs:
		notes = append(notes, fmt.Sprintf("its files carry %d different IDs, too many to tell the title from", len(ev)))
		ev = ev[:maxFileIDs]
	case len(ev) > 0:
		id, err := s.Identify(ctx, lib, name, ev)
		if err != nil || id.Found || id.Conflict {
			id.Notes = append(notes, id.Notes...)
			return id, ev, err
		}
		notes = append(notes, id.Reason)
	}
	id, err := s.matchName(ctx, lib, name)
	if err == nil && id.unnamed && lib.Anime() {
		id, err = s.matchAniDB(ctx, lib, name, filepath.Base(dir), files, id)
	}
	id.Notes = append(notes, id.Notes...)
	return id, ev, err
}

// matchName finds the title a folder is by its name. Every provider's answer
// counts: titles of that name that aren't the same one need the user, or a
// year in the folder's name. Without a sure match the Reason is set, with any
// candidates. The error is only for a cancelled context or the database.
func (s *Service) matchName(ctx context.Context, lib metadata.Library, name FolderName) (Identity, error) {
	kind := lib.Kind()
	none := func(reason string, cands []Candidate) (Identity, error) {
		return Identity{unnamed: true, Reason: reason, Candidates: cands}, nil
	}
	if strings.TrimSpace(name.Title) == "" {
		return none("the folder name has no title to search for", nil)
	}
	query := name.Title
	if len([]rune(query)) > 200 {
		return none("the folder name is too long to search for", nil)
	}
	out, err := s.meta.Search(ctx, lib, query, 0)
	if err != nil {
		if ctx.Err() != nil {
			return Identity{}, err
		}
		return none("couldn't search for it: "+err.Error(), nil)
	}
	if len(out.Results) == 0 {
		r := fmt.Sprintf("no %s named %q found", kindSingular(kind), name.Title)
		if len(out.Skipped) > 0 {
			var why []string
			for _, sk := range out.Skipped {
				why = append(why, sk.Reason)
			}
			r += " (" + strings.Join(dedupe(why), "; ") + ")"
		}
		return none(r, nil)
	}
	key := MatchKey(name.Title)
	var cands []Candidate
	var exact, inYear []metadata.SearchResult
	for _, r := range out.Results {
		if r.Kind != kind {
			continue
		}
		if len(cands) < 5 {
			cands = append(cands, Candidate{ID: r.ID, Name: r.Name, Year: r.Year})
		}
		if name.Year != 0 && r.Year == name.Year {
			inYear = append(inYear, r)
		}
		if nameMatches(key, r) {
			exact = append(exact, r)
		}
	}
	if name.Year == 0 {
		return s.agree(ctx, kind, name, exact, cands, "title")
	}
	if same := slices.DeleteFunc(slices.Clone(exact), func(r metadata.SearchResult) bool { return r.Year != name.Year }); len(same) > 0 {
		return s.agree(ctx, kind, name, same, cands, "title and year")
	}
	// Search results don't have every name. The full record does, and with the
	// right year another name of the title is good enough.
	var also []metadata.SearchResult
	for _, r := range inYear[:min(len(inYear), 5)] {
		_, t, err := s.meta.Get(ctx, kind, r.ID)
		if ctx.Err() != nil {
			return Identity{}, ctx.Err()
		}
		if err == nil && titleMatches(name, t) {
			also = append(also, r)
		}
	}
	if len(also) == 0 && len(exact) > 0 {
		return Identity{Candidates: cands, Reason: fmt.Sprintf("%q matches, but not from %d; pick one", name.Title, name.Year)}, nil
	}
	return s.agree(ctx, kind, name, also, cands, "another of its titles and year")
}

// agree takes the titles that fit a folder's name, in the library's provider
// order, and accepts the first if the others are the same title.
func (s *Service) agree(ctx context.Context, kind metadata.Kind, name FolderName, fit []metadata.SearchResult, cands []Candidate, by string) (Identity, error) {
	if len(fit) == 0 {
		return Identity{unnamed: true, Candidates: cands, Reason: fmt.Sprintf("no %s is named exactly %q; pick one", kindSingular(kind), name.Title)}, nil
	}
	pick := fit[0]
	out := Identity{Found: true, ByName: true, ID: pick.ID, By: by}
	var item *metadata.Item
	differ := []metadata.SearchResult{pick}
	per := map[metadata.Provider]int{}
	for _, r := range fit {
		per[r.ID.Provider]++
	}
	for _, r := range fit[1:] {
		if r.ID == pick.ID {
			continue
		}
		if r.ID.Provider != pick.ID.Provider && per[r.ID.Provider] == 1 && (r.Year == pick.Year || r.Year == 0 || pick.Year == 0) {
			if r.Year == pick.Year && r.Year != 0 {
				out.same = append(out.same, r.ID)
			}
			continue
		}
		// Another year, or a second title there. It's the same one if an ID says so.
		if item == nil {
			it, _, err := s.meta.Get(ctx, kind, pick.ID)
			if err != nil {
				if ctx.Err() != nil {
					return Identity{}, ctx.Err()
				}
				it = metadata.Item{}
			}
			item = &it
		}
		if !item.Has(r.ID) {
			differ = append(differ, r)
		}
	}
	if len(differ) == 1 {
		return out, nil
	}
	var names []string
	cands = nil
	for _, r := range differ {
		if len(cands) < 5 {
			names = append(names, fmt.Sprintf("%s at %s", nameYear(metadata.Title{Name: r.Name, Year: r.Year}), r.ID.Provider.Name()))
			cands = append(cands, Candidate{ID: r.ID, Name: r.Name, Year: r.Year})
		}
	}
	return Identity{Candidates: cands, Reason: fmt.Sprintf("%d titles are named %q: %s; pick one, or add the year or an ID tag to the folder name",
		len(differ), name.Title, strings.Join(names, ", "))}, nil
}

func nameMatches(key string, r metadata.SearchResult) bool {
	if MatchKey(r.Name) == key || (r.OriginalName != "" && MatchKey(r.OriginalName) == key) {
		return true
	}
	for _, a := range r.Aliases {
		if MatchKey(a.Name) == key {
			return true
		}
	}
	return false
}

func tagText(id metadata.ID) string { return string(id.Provider) + "-" + id.Value }

func kindSingular(k metadata.Kind) string {
	if k == metadata.Movie {
		return "movie"
	}
	return "series"
}

func dedupe(s []string) []string {
	var out []string
	for _, v := range s {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// skipDir reports folders that are never media: hidden folders and NAS
// housekeeping.
func skipDir(name string) bool {
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@") || strings.HasPrefix(name, "#") || strings.HasPrefix(name, "$") {
		return true
	}
	switch strings.ToLower(name) {
	case "lost+found", "system volume information":
		return true
	}
	return false
}

// foundFile is a video file found under a title folder.
type foundFile struct {
	path, rel string
	size      int64
	mod       time.Time
}

// walkTitle lists the files under a title folder, confined to the root
// folders (a symlink leading out is skipped with a note).
func walkTitle(ctx context.Context, conf *Confiner, dir string, notes *[]string) ([]foundFile, int, error) {
	var out []foundFile
	skipped := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return err
			}
			*notes = append(*notes, fmt.Sprintf("%s couldn't be read: %v", p, err))
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if p != dir && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if len(out) >= maxFilesPerFolder {
			*notes = append(*notes, fmt.Sprintf("only the first %d files were read", maxFilesPerFolder))
			return filepath.SkipAll
		}
		if strings.HasPrefix(d.Name(), ".") {
			skipped++
			return nil
		}
		info, err := d.Info()
		if err != nil {
			skipped++
			return nil
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			if _, err := conf.Check(p); err != nil {
				*notes = append(*notes, fmt.Sprintf("%s skipped: %v", p, err))
				skipped++
				return nil
			}
			if info, err = os.Stat(p); err != nil || !info.Mode().IsRegular() {
				skipped++
				return nil
			}
		} else if !info.Mode().IsRegular() {
			skipped++
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		out = append(out, foundFile{path: p, rel: filepath.ToSlash(rel), size: info.Size(), mod: info.ModTime()})
		return nil
	})
	return out, skipped, err
}

// FileCounts says what recording a title's files did.
type FileCounts struct {
	Files     int // files recorded
	Pending   int // episodes made for files the provider doesn't list yet
	Skipped   int // not videos, extras, samples, already recorded
	Unmatched int // files kept as unmatched
}

// recordFiles records the files of a newly adopted title where they are.
func (s *Service) recordFiles(ctx context.Context, conf *Confiner, rf RootFolder, t Title, res *AdoptResult) error {
	files, skipped, err := walkTitle(ctx, conf, t.Path, &res.Notes)
	res.Skipped += skipped
	if err != nil {
		return err
	}
	return s.addFiles(ctx, rf, t, files, &res.FileCounts, &res.Notes)
}

// addFiles records files of a title that aren't recorded yet: placed on
// their episodes, or kept as unmatched with the reason.
func (s *Service) addFiles(ctx context.Context, rf RootFolder, t Title, files []foundFile, res *FileCounts, notes *[]string) error {
	var err error
	anime := t.Library == metadata.LibraryAnime || t.Library == metadata.LibraryAnimeMovies
	folder := filepath.Base(t.Path)

	var eps []Episode
	if t.Kind == metadata.Series {
		if eps, err = s.store.Episodes(ctx, t.ID); err != nil {
			return err
		}
	}
	have, err := s.store.Files(ctx, t.ID)
	if err != nil {
		return err
	}
	recorded := map[string]MediaFile{}
	for _, f := range have {
		recorded[f.Path] = f
	}
	// Files already unmatched are tried again (the provider may list their
	// episodes now) but only counted if they're new.
	var known []string
	if err := s.store.db.NewSelect().Model((*Unmatched)(nil)).Column("path").
		Where("title_id = ?", t.ID).Scan(ctx, &known); err != nil {
		return err
	}
	wasUnmatched := make(map[string]bool, len(known))
	for _, p := range known {
		wasUnmatched[p] = true
	}

	var check *titleCheck // made for the first file with IDs of its own
	var idx *nfoIndex
	var titleObs []nfoObservation
	if len(files) > 0 {
		idx, err = s.store.openNFOIndex(ctx, rf, t.Library, t.Path)
		if err != nil {
			return err
		}
		defer idx.close()
		titleObs, err = idx.titleNFO(ctx, t.Kind)
		if err != nil {
			return err
		}
		titleObs = othersNFO(titleObs)
	}
	for _, f := range files {
		if !IsVideo(f.rel) || extraReason(f.rel) != "" {
			res.Skipped++
			continue
		}
		local, err := idx.fileNFO(ctx, t.Kind, f)
		if err != nil {
			return err
		}
		obs := append(slices.Clone(titleObs), local...)
		// A movie.nfo may be both the title and file candidate.
		obs = uniqueNFOObservations(obs)
		if t.Kind == metadata.Movie {
			obs = othersNFO(obs)
		}
		if existing, ok := recorded[f.path]; ok {
			obs = othersNFO(obs)
			if idx != nil {
				if err := s.reviewRecordedNFO(ctx, rf, t, existing, f, eps, obs, notes, &check, wasUnmatched[f.path], res); err != nil {
					return err
				}
			}
			continue // never change an existing verified media association
		}
		var parsed ParsedFile
		var episodes []uuid.UUID
		var pending [][2]int
		var pendingAbsolute map[[2]int]int
		problem := ""
		ev := append(titleNFOEvidence(obs), PathEvidence(f.path, rf.Path, t.Path)...)
		if t.Kind == metadata.Movie {
			mf := ReadMovieFile(folder, f.rel, anime)
			if mf.Skip != "" {
				res.Skipped++
				continue
			}
			parsed = mf.Parsed
		} else {
			sf := ReadSeriesFile(folder, f.rel, anime)
			if sf.Skip != "" {
				res.Skipped++
				continue
			}
			parsed, problem = sf.Parsed, sf.Problem
			if problem == "" {
				episodes, pending, problem = placeEpisodes(eps, parsed, t.EpisodeSource().Provider)
				if parsed.Season == nil {
					episodes, problem = s.settleCour(t, eps, ev, parsed.Absolute, episodes, problem)
				}
			}
		}
		if problem == "" {
			obs = othersNFO(obs)
		}
		// The title is known by now, and a readable file name says which
		// episodes; only an unreadable sidecar of an unreadable name matters.
		why := nfoProblem(titleObs, notes, true)
		if why == "" {
			why = nfoProblem(local, notes, problem == "")
		}
		if why != "" {
			problem = why
		} else if t.Kind == metadata.Series {
			n := nfoEpisodes(t, eps, obs, notes)
			if n.used || n.problem != "" {
				why := s.settleNFOPlacement(t, eps, ev, parsed, problem, n)
				if why != "" {
					problem = why
				} else {
					episodes, pending, problem = n.ids, n.pending, ""
					keepNFOPlacement(&parsed, n)
					pendingAbsolute = n.absolute
				}
			}
			if problem == "" {
				problem = seasonNFOProblem(n, eps, episodes, pending)
			}
		}
		parsed.Evidence = ev
		parsed.NFOPaths = nfoPaths(obs)
		var cands []Candidate
		if slices.ContainsFunc(ev, func(e Evidence) bool { return e.Scope != ScopeTitle || e.Origin == OriginNFO }) {
			if check == nil {
				if check, err = s.newTitleCheck(ctx, t, notes); err != nil {
					return err
				}
			}
			on := episodes
			if len(pending) > 0 && on == nil {
				on = []uuid.UUID{}
			}
			// A file of another title is that first, whatever its numbers.
			why, c, err := check.check(ctx, ev, eps, on)
			if err != nil {
				return err
			}
			if why != "" {
				problem, cands = why, c
			}
		}
		if problem == "" {
			problem = s.wrongPart(t, eps, ev, episodes, pending, pendingAbsolute)
		}
		if problem == "" {
			for _, slot := range pending {
				e, err := s.store.AddPendingEpisode(ctx, t.ID, slot[0], slot[1], pendingAbsolute[slot])
				if err != nil {
					return err
				}
				eps = append(eps, e)
				episodes = append(episodes, e.ID)
				res.Pending++
			}
		}
		if problem != "" {
			b, _ := json.Marshal(parsed)
			size := f.size
			if err := putUnmatched(ctx, s.store.db, &Unmatched{
				Path: f.path, Kind: UnmatchedFile, Library: t.Library, RootFolderID: rf.ID,
				TitleID: t.ID, Reason: problem, Candidates: cands, Parsed: b, Size: &size,
			}); err != nil {
				return err
			}
			if !wasUnmatched[f.path] {
				res.Unmatched++
			}
			continue
		}
		if _, err := s.store.AddFile(ctx, NewFile{
			TitleID: t.ID, Path: f.path, Size: f.size, ModifiedAt: f.mod,
			ReleaseName: strings.TrimSuffix(filepath.Base(f.path), filepath.Ext(f.path)),
			Parsed:      parsed, Method: ImportAdopted, Episodes: episodes,
		}); err != nil {
			if r, ok := IsRefused(err); ok {
				*notes = append(*notes, f.path+": "+r.Reason)
				res.Skipped++
				continue
			}
			return err
		}
		if err := clearUnmatched(ctx, s.store.db, f.path); err != nil {
			return err
		}
		res.Files++
	}
	return idx.pruneMissing(ctx)
}

// placeEpisodes finds the episodes a file holds. Season-and-episode
// numbers the provider doesn't list yet come back as pending slots;
// absolute numbers and air dates must match a listed episode.
func placeEpisodes(eps []Episode, p ParsedFile, source metadata.Provider) (ids []uuid.UUID, pending [][2]int, problem string) {
	switch {
	case p.Season != nil && len(p.Episodes) > 0:
		slot := map[[2]int]uuid.UUID{}
		for _, e := range eps {
			slot[[2]int{e.Season, e.Number}] = e.ID
		}
		for _, n := range p.Episodes {
			if id, ok := slot[[2]int{*p.Season, n}]; ok {
				ids = append(ids, id)
			} else {
				pending = append(pending, [2]int{*p.Season, n})
			}
		}
		return ids, pending, ""
	case len(p.Absolute) > 0:
		for _, a := range p.Absolute {
			var hit []Episode
			for _, e := range eps {
				if e.Absolute == a {
					hit = append(hit, e)
				}
			}
			switch len(hit) {
			case 0:
				return nil, nil, fmt.Sprintf("absolute episode %d isn't listed at %s yet; it's placed once it is", a, source.Name())
			case 1:
				ids = append(ids, hit[0].ID)
			default:
				return nil, nil, fmt.Sprintf("%d episodes have absolute number %d; pick one", len(hit), a)
			}
		}
		return ids, nil, ""
	case p.AirDate != "":
		var hit []Episode
		for _, e := range eps {
			if !e.Aired.IsZero() && e.Aired.UTC().Format("2006-01-02") == p.AirDate {
				hit = append(hit, e)
			}
		}
		switch len(hit) {
		case 0:
			return nil, nil, fmt.Sprintf("no episode aired on %s at %s", p.AirDate, source.Name())
		case 1:
			return []uuid.UUID{hit[0].ID}, nil, ""
		default:
			return nil, nil, fmt.Sprintf("%d episodes aired on %s; pick one", len(hit), p.AirDate)
		}
	}
	return nil, nil, "the file name has no episode numbers Curator can read"
}

// ScanResult says what scanning a root folder found.
type ScanResult struct {
	RootFolder string
	Adopted    []AdoptResult // folders adopted now
	Existing   int           // folders already titles
	Unmatched  []AdoptResult // folders kept as unmatched
	LooseFiles int           // videos directly in the root folder
}

// ScanRootFolder adopts every folder in a root folder that no title owns.
func (s *Service) ScanRootFolder(ctx context.Context, id uuid.UUID) (ScanResult, error) {
	var res ScanResult
	var rf RootFolder
	if err := s.store.db.NewSelect().Model(&rf).Where("id = ?", id).Scan(ctx); err != nil {
		if db.IsNoRows(err) {
			return res, refuse("that root folder no longer exists")
		}
		return res, err
	}
	res.RootFolder = rf.Path
	entries, err := os.ReadDir(rf.Path)
	if err != nil {
		return res, refuse(fmt.Sprintf("%s can't be read: %v", rf.Path, err))
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		p := filepath.Join(rf.Path, e.Name())
		if skipDir(e.Name()) {
			continue
		}
		isDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			if st, err := os.Stat(p); err == nil {
				isDir = st.IsDir()
			}
		}
		if !isDir {
			if IsVideo(e.Name()) {
				var size *int64
				if info, err := os.Stat(p); err == nil {
					n := info.Size()
					size = &n
				}
				if err := putUnmatched(ctx, s.store.db, &Unmatched{
					Path: p, Kind: UnmatchedFile, Library: rf.Library, RootFolderID: rf.ID, Size: size,
					Reason: "it sits directly in the root folder; Curator needs each title in a folder of its own",
				}); err != nil {
					return res, err
				}
				res.LooseFiles++
			}
			continue
		}
		r, err := s.AdoptFolder(ctx, p, rf.Library)
		if err != nil {
			if rr, ok := IsRefused(err); ok {
				r.Reason = rr.Reason
				if err := putUnmatched(ctx, s.store.db, &Unmatched{
					Path: p, Kind: UnmatchedFolder, Library: rf.Library, RootFolderID: rf.ID, Reason: rr.Reason,
				}); err != nil {
					return res, err
				}
				res.Unmatched = append(res.Unmatched, r)
				continue
			}
			return res, err
		}
		switch {
		case r.Existing:
			res.Existing++
		case r.Title != nil:
			res.Adopted = append(res.Adopted, r)
		default:
			res.Unmatched = append(res.Unmatched, r)
		}
	}
	// Entries for folders and files that are gone are forgotten.
	var old []Unmatched
	if err := s.store.db.NewSelect().Model(&old).Column("id", "path").
		Where("root_folder_id = ? AND title_id IS NULL", rf.ID).Scan(ctx); err != nil {
		return res, err
	}
	for _, u := range old {
		if _, err := os.Lstat(u.Path); errors.Is(err, fs.ErrNotExist) {
			if _, err := s.store.db.NewDelete().Model((*Unmatched)(nil)).Where("id = ?", u.ID).Exec(ctx); err != nil {
				return res, err
			}
		}
	}
	s.log.Info("root folder scanned", "path", rf.Path, "adopted", len(res.Adopted),
		"existing", res.Existing, "unmatched", len(res.Unmatched), "loose_files", res.LooseFiles)
	return res, nil
}
