package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/search"
)

type kind string

const (
	kindVideo    kind = "video"
	kindSubtitle kind = "subtitle"
)

// planned is one file and where it goes.
type planned struct {
	Source   string // absolute, with symlinks resolved
	Size     int64
	Modified time.Time
	Root     string // the root folder
	Target   string // inside Root
	Kind     kind
	// For videos.
	ReleaseName string
	Episodes    []uuid.UUID
	Parsed      library.ParsedFile
	Replaces    []uuid.UUID // files that make way for it
	// For subtitles: the Source of the video they are named after.
	With string
}

// plan is what an import would do. With a Problem it does nothing: the user
// has to decide.
type plan struct {
	Files   []planned
	Problem string
	Notes   []string
	// Left are videos that aren't taken along, so the download has to stay.
	Left []string
}

func stop(format string, args ...any) plan { return plan{Problem: fmt.Sprintf(format, args...)} }

// maxEntries caps how much of a download is looked through.
const maxEntries = 20000

var (
	subtitles = []string{".srt", ".ass", ".ssa", ".sub", ".idx", ".sup", ".vtt", ".smi"}
	packed    = regexp.MustCompile(`(?i)\.(?:rar|r\d\d|7z|zip|7z\.\d{3}|zip\.\d{3})$`)
	// plainSeason names a season and nothing more.
	plainSeason = regexp.MustCompile(`(?i)^(?:season|series|s)[ ._-]*0*(\d{1,4})$`)
)

// source is a file of a download.
type source struct {
	path, rel string
	size      int64
	modified  time.Time
}

func (f source) base() string { return strings.TrimSuffix(filepath.Base(f.rel), filepath.Ext(f.rel)) }

// prepare works out what importing a download would do. It changes nothing.
func (s *Service) prepare(ctx context.Context, d search.Download) (plan, error) {
	if d.TitleID == nil {
		return stop("%s is no longer in the library", d.Title), nil
	}
	c, err := s.decisions.Open(ctx, *d.TitleID)
	var refused *decision.Refused
	if errors.Is(err, library.ErrNoTitle) {
		return stop("%s is no longer in the library", d.Title), nil
	}
	if errors.As(err, &refused) {
		return stop("%s", refused.Reason), nil
	}
	if err != nil {
		return plan{}, err
	}
	roots, err := s.library.RootFolders(ctx)
	if err != nil {
		return plan{}, err
	}
	t := c.Title().Title
	var root string
	for _, r := range roots {
		if r.ID == t.RootFolderID {
			root = r.Path
		}
	}
	inside, err := filepath.Rel(root, t.Path)
	if root == "" || err != nil || !filepath.IsLocal(inside) || inside == "." {
		return stop("The folder of %s isn't in a root folder", t.Name), nil
	}
	if _, err := library.NewConfiner(root).Check(t.Path); err != nil {
		if r, ok := library.IsRefused(err); ok {
			return stop("%s", r.Reason), nil
		}
		return stop("The folder of %s can't be read: %v", t.Name, err), nil
	}

	settings, there, err := s.settings(ctx, d)
	if err != nil {
		return plan{}, err
	}
	if !there {
		return plan{Problem: orphaned(d.Path)}, nil
	}
	files, problem, err := look(ctx, d.Path, settings.Mappings, roots)
	if err != nil {
		return plan{}, err
	}
	if problem != "" {
		return plan{Problem: problem}, nil
	}
	var videos []source
	archives := false
	for _, f := range files {
		archives = archives || packed.MatchString(f.rel)
		if library.IsVideo(f.rel) && !extra(t, f.rel) {
			videos = append(videos, f)
		}
	}
	switch {
	case len(videos) == 0 && archives:
		return stop("The files are still packed; unpack them, or let the download client do it"), nil
	case len(videos) == 0:
		return stop("There's no video in the download"), nil
	}

	b := builder{ctx: ctx, named: func(n int) string { return s.seasonFolder(ctx, t, n) }, d: d, c: c, t: t, root: root, inside: inside, only: len(videos) == 1}
	if b.whole, err = c.Judge(ctx, decision.Release{Name: d.ReleaseName}, nil); err != nil {
		return plan{}, err
	}
	if b.forced, err = s.forced(ctx, d); err != nil {
		return plan{}, err
	}
	nfo, err := s.library.NFOSettings(ctx, t.Library)
	if err != nil {
		return plan{}, err
	}
	for _, f := range files {
		if nfo.Read && strings.EqualFold(filepath.Ext(f.rel), ".nfo") {
			b.nfos = append(b.nfos, library.GroupNFO{Path: f.rel})
		}
	}
	if len(b.nfos) > 0 {
		// What a link in the download leads to can't be read through this.
		dir, err := os.OpenRoot(strings.TrimSuffix(files[0].path, files[0].rel))
		if err != nil {
			b.unread, b.nfos = plain(err), nil
		} else {
			defer dir.Close()
			for i := range b.nfos {
				b.nfos[i].Root = dir
			}
		}
	}
	for _, f := range videos {
		b.stems = append(b.stems, strings.TrimSuffix(f.rel, filepath.Ext(f.rel)))
	}
	for _, f := range videos {
		problem, err := b.video(f)
		if err != nil {
			return plan{}, err
		}
		if problem != "" {
			return plan{Problem: problem}, nil
		}
	}
	if problem := b.settle(); problem != "" {
		return plan{Problem: problem, Left: b.out.Left}, nil
	}
	b.subtitles(files, videos)
	if problem := b.free(); problem != "" {
		return plan{Problem: problem}, nil
	}
	return b.out, nil
}

// forced reports whether the user took the release against the rules.
func (s *Service) forced(ctx context.Context, d search.Download) (bool, error) {
	if d.DecisionID == nil {
		return false, nil
	}
	r, err := s.decisions.Store().Get(ctx, *d.DecisionID)
	if errors.Is(err, decision.ErrNotFound) {
		return false, nil
	}
	return r.Verdict == decision.Override, err
}

// extra reports a sample or bonus video, which isn't the release itself.
func extra(t library.Title, rel string) bool {
	rel = filepath.ToSlash(rel)
	if t.Kind == metadata.Movie {
		return library.ReadMovieFile("", rel, t.Library.Anime()).Skip != ""
	}
	return library.ReadSeriesFile("", rel, t.Library.Anime()).Skip != ""
}

// look lists the files of a download. Links in it aren't followed.
func look(ctx context.Context, p string, mapped []downloadclient.Mapping, roots []library.RootFolder) ([]source, string, error) {
	real, problem := locate(p, mapped, roots)
	if problem != "" {
		return nil, problem, nil
	}
	out, _, err := walk(ctx, real)
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if err != nil {
		return nil, fmt.Sprintf("Curator can't read all of %s: %s", p, plain(err)), nil
	}
	return out, "", nil
}

// locate finds a download on disk, or says why Curator won't touch it. It has
// to be in a folder that the user mapped: a client can report any path. Neither
// the download nor a folder on the way to it may be a link, apart from the
// folders the user mapped: it could lead to any file. One that is in a
// library, or has one in it, is refused, since its files may be ones that
// Curator already keeps.
func locate(p string, mapped []downloadclient.Mapping, roots []library.RootFolder) (real, problem string) {
	if !filepath.IsAbs(p) {
		return "", "Curator doesn't know where the files are"
	}
	p = filepath.Clean(p)
	if why := unmapped(p, mapped); why != "" {
		return "", why
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", fmt.Sprintf("Curator can't see %s: %s. Mount the client's download folder in Curator's container, or correct the client's path mapping", p, plain(err))
	}
	want, best := "", "" // want is where it is if there are no links
	for _, m := range mapped {
		dir := filepath.Clean(m.Local)
		if under(dir, p) {
			return "", p + " is the client's whole download folder, not one download"
		}
		if under(p, dir) && len(dir) > len(best) {
			base, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return "", fmt.Sprintf("Curator can't see %s: %s", dir, plain(err))
			}
			best, want = dir, filepath.Join(base, strings.TrimPrefix(p, dir))
		}
	}
	if real != want {
		return "", p + " is a link or lies behind one, which Curator doesn't follow. Map the client's download folder to the folder that it really is"
	}
	for _, r := range roots {
		dir := r.Path
		if res, err := filepath.EvalSymlinks(dir); err == nil {
			dir = res
		}
		if under(real, dir) || under(dir, real) {
			return "", fmt.Sprintf("%s overlaps the library folder %s; the client needs a download folder of its own", p, r.Path)
		}
	}
	return real, ""
}

// unmapped says why Curator won't touch a path: it isn't in a folder that the
// user mapped, now that the mappings may have changed.
func unmapped(p string, mapped []downloadclient.Mapping) string {
	if slices.ContainsFunc(mapped, func(m downloadclient.Mapping) bool { return under(p, filepath.Clean(m.Local)) }) {
		return ""
	}
	return p + " isn't in a folder that the client has a path mapping for. Add one for the client's download folder, even if Curator sees it at the same path"
}

// orphaned says why nothing is taken from a path once its client is deleted.
// The mappings went with it, and nothing else says that Curator may read
// there: a path on record may be older than that rule.
func orphaned(p string) string {
	return fmt.Sprintf("The client was deleted from Curator, and its path mappings with it, so Curator won't take files from %s. Choose Stop following, then check the files yourself", p)
}

// offLimits says why a file of a stored plan isn't taken, now that mappings
// and folders may have changed. A plan has the paths behind links, so the
// mapped folders are resolved too, and none may be on the way any more.
func offLimits(source string, mapped []downloadclient.Mapping, there bool) string {
	if !there {
		return orphaned(source)
	}
	var behind []downloadclient.Mapping
	unseen := ""
	for _, m := range mapped {
		dir, err := filepath.EvalSymlinks(m.Local)
		if err != nil { // where it leads isn't known, so it allows nothing
			unseen = fmt.Sprintf("Curator can't see %s: %s", m.Local, plain(err))
			continue
		}
		behind = append(behind, downloadclient.Mapping{Local: dir})
	}
	if why := unmapped(source, behind); why != "" {
		if unseen != "" {
			return unseen
		}
		return why
	}
	dir := filepath.Dir(source)
	switch real, err := filepath.EvalSymlinks(dir); {
	case errors.Is(err, fs.ErrNotExist):
		return "" // place says that the file is gone
	case err != nil:
		return fmt.Sprintf("Curator can't see %s: %s", dir, plain(err))
	case real != dir:
		return dir + " is a link or lies behind one now, which Curator doesn't follow"
	}
	return ""
}

// walk lists the regular files under p, which may be one itself. other
// reports that there are links or the like too.
func walk(ctx context.Context, p string) (out []source, other bool, err error) {
	n := 0
	err = filepath.WalkDir(p, func(at string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > maxEntries {
			return fmt.Errorf("it has more than %d files", maxEntries)
		}
		if e.IsDir() {
			return ctx.Err()
		}
		if !e.Type().IsRegular() {
			other = true
			return ctx.Err()
		}
		st, err := e.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(p, at)
		if rel == "." {
			rel = filepath.Base(at)
		}
		out = append(out, source{at, rel, st.Size(), st.ModTime()})
		return err
	})
	return out, other, err
}

func under(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && filepath.IsLocal(rel)
}

// plain is an error without the path, which the message has already.
func plain(err error) string {
	var p *fs.PathError
	if errors.As(err, &p) {
		return p.Err.Error()
	}
	return err.Error()
}

type builder struct {
	ctx          context.Context
	d            search.Download
	c            *decision.Case
	t            library.Title
	root, inside string
	only         bool              // the download has a single video
	forced       bool              // the user took it against the rules
	whole        decision.Decision // on the release's own name, as things are now
	out          plan
	notNeeded    []string
	named        func(season int) string // the folder of a season
	nfos         []library.GroupNFO      // of the download, to look up a missing release group in
	unread       string                  // why they can't be read
	stems        []string                // the videos' paths in the download, without extension
}

func failed(d decision.Decision, k decision.CheckKind) bool { return d.Outcome(k) == decision.Failed }

func reason(d decision.Decision, k decision.CheckKind) string {
	for _, c := range d.Checks {
		if c.Kind == k {
			return c.Reason
		}
	}
	return ""
}

// identify judges a file by its own name, by the rules for releases. The name
// may say less than the release's, but not something else.
func (b *builder) identify(f source) (d decision.Decision, byRelease bool, problem string, err error) {
	judge := func(name string) (decision.Decision, error) {
		return b.c.Judge(b.ctx, decision.Release{Name: name}, nil)
	}
	if d, err = judge(f.base()); err != nil {
		return d, false, "", err
	}
	name := filepath.Base(f.rel)
	series := b.t.Kind == metadata.Series
	if failed(d, decision.CheckTitle) {
		readable := d.Release.Unread == "" && len(d.Release.Titles) > 0 && (d.Release.Numbers != "" || !series && d.Release.Year != 0)
		conflict := slices.ContainsFunc(d.Identity.IDs, func(i decision.IDTrace) bool { return i.Finding == decision.IDConflicts })
		if readable || conflict {
			return d, false, fmt.Sprintf("%s: %s", name, reason(d, decision.CheckTitle)), nil
		}
		// It names no title: only numbers ("S01E02"), or nothing at all.
		if series {
			with, err := judge(b.t.Name + "." + f.base())
			if err != nil {
				return d, false, "", err
			}
			if !failed(with, decision.CheckTitle) && !failed(with, decision.CheckEpisodes) {
				return with, false, "", nil
			}
		}
		if b.only {
			return b.whole, true, "", nil
		}
		if !series {
			return d, false, fmt.Sprintf("The download has more than one video, and %s doesn't say what it is", name), nil
		}
		return d, false, fmt.Sprintf("Curator can't tell which episode %s is", name), nil
	}
	if failed(d, decision.CheckEpisodes) {
		if b.only && d.Release.Numbers == "" {
			return b.whole, true, "", nil
		}
		return d, false, fmt.Sprintf("%s: %s", name, reason(d, decision.CheckEpisodes)), nil
	}
	return d, false, "", nil
}

// video adds one to the plan, unless what is there already is as good.
func (b *builder) video(f source) (problem string, err error) {
	d, byRelease, problem, err := b.identify(f)
	if problem != "" || err != nil {
		return problem, err
	}
	name := filepath.Base(f.rel)
	for _, k := range []decision.CheckKind{decision.CheckTitle, decision.CheckEpisodes} {
		if failed(d, k) {
			return fmt.Sprintf("%s: %s", name, reason(d, k)), nil
		}
	}
	p := planned{Source: f.path, Size: f.size, Modified: f.modified, Root: b.root, Kind: kindVideo, ReleaseName: f.base()}
	if d.Coverage != nil {
		for _, e := range d.Coverage.Episodes {
			p.Episodes = append(p.Episodes, e.ID)
			if !slices.Contains(b.d.Episodes, e.ID) {
				return fmt.Sprintf("%s is %s, and %s was downloaded for other episodes", name, e.Code, b.d.ReleaseName), nil
			}
		}
	}
	if b.only {
		p.ReleaseName = b.d.ReleaseName
	}
	// What the file's name doesn't say, the release's does.
	judged := d
	if b.only || d.Release.Quality == "" || d.Release.Quality == quality.KeyUnknown {
		judged = b.whole
	}
	if !byRelease && b.only && (failed(b.whole, decision.CheckTitle) || failed(b.whole, decision.CheckEpisodes)) {
		judged = d // the title's names have changed since
	}
	if !b.forced {
		for _, k := range []decision.CheckKind{decision.CheckUpgrade, decision.CheckCutoff} {
			// Undecided counts too: a file is never replaced on a guess.
			if o := judged.Outcome(k); o == decision.Failed || o == decision.Undecided {
				b.notNeeded = append(b.notNeeded, fmt.Sprintf("%s isn't better than what is there: %s", name, reason(judged, k)))
				b.out.Left = append(b.out.Left, name)
				return "", nil
			}
		}
	}
	group := b.group(f, &p, judged)
	leaf := safe(p.ReleaseName) + strings.ToLower(filepath.Ext(f.rel))
	p.Target = filepath.Join(b.inside, b.season(p.Episodes), leaf)
	p.Parsed = b.parsed(p, judged)
	if group.Group != "" {
		p.Parsed.Group, p.Parsed.GroupFrom = group.Group, group.NFO
	}
	b.out.Files = append(b.out.Files, p)
	return "", nil
}

// group looks a missing release group up in the download's NFOs, and adds it
// to the release's name, which the file is named after.
func (b *builder) group(f source, p *planned, d decision.Decision) library.FoundGroup {
	if !library.NoReleaseGroup(d.Release.Group) {
		return library.FoundGroup{}
	}
	if b.unread != "" {
		b.out.Notes = append(b.out.Notes, "The release has no group in its name, and its NFO can't be read: "+b.unread)
	}
	if len(b.nfos) == 0 {
		return library.FoundGroup{}
	}
	q := library.GroupQuery{Library: b.t.Library, Titles: append([]string{b.t.Name}, d.Release.Titles...), Year: b.t.Year, Name: p.ReleaseName}
	for _, e := range b.c.Title().Episodes {
		if slices.Contains(p.Episodes, e.ID) {
			q.Episodes = append(q.Episodes, e)
		}
	}
	var nfos []library.GroupNFO
	for _, n := range b.nfos {
		stem := strings.TrimSuffix(n.Path, filepath.Ext(n.Path))
		n.Own = stem == strings.TrimSuffix(f.rel, filepath.Ext(f.rel))
		if n.Own || !slices.Contains(b.stems, stem) {
			nfos = append(nfos, n)
		}
	}
	found, note := library.FindReleaseGroup(q, nfos)
	if note != "" {
		b.out.Notes = append(b.out.Notes, note)
	}
	if found.Group != "" {
		p.ReleaseName = library.WithReleaseGroup(p.ReleaseName, found.Group, b.t.Library)
		b.out.Notes = append(b.out.Notes, fmt.Sprintf("The release group %s was read from %s", found.Group, found.NFO))
	}
	return found
}

// parsed is what is stored of the name, as for an adopted file.
func (b *builder) parsed(p planned, d decision.Decision) library.ParsedFile {
	folder := filepath.Base(b.t.Path)
	rel, err := filepath.Rel(b.inside, p.Target)
	if err != nil {
		rel = filepath.Base(p.Target)
	}
	var out library.ParsedFile
	if b.t.Kind == metadata.Movie {
		out = library.ReadMovieFile(folder, filepath.ToSlash(rel), b.t.Library.Anime()).Parsed
	} else {
		out = library.ReadSeriesFile(folder, filepath.ToSlash(rel), b.t.Library.Anime()).Parsed
	}
	// Without a quality in the name, the reader goes by the file extension;
	// what the release says is better.
	if q := d.Release.Quality; q != "" && q != quality.KeyUnknown {
		out.Quality = q
	}
	if out.Group == "" {
		out.Group = d.Release.Group
	}
	out.Evidence = library.PathEvidence(filepath.Join(p.Root, p.Target), p.Root, b.t.Path)
	return out
}

// settle looks at the plan as a whole: one file for each episode, and nothing
// lost that a replaced file has besides.
func (b *builder) settle() string {
	if len(b.out.Files) == 0 {
		return strings.Join(b.notNeeded, "; ")
	}
	b.out.Notes = append(b.out.Notes, b.notNeeded...)
	if b.t.Kind == metadata.Movie {
		if len(b.out.Files) > 1 {
			return "The download has more than one file for the movie: " + b.names(uuid.Nil)
		}
		for _, f := range b.c.Files() {
			if f.Gone == "" {
				b.out.Files[0].Replaces = append(b.out.Files[0].Replaces, f.ID)
			}
		}
		return ""
	}
	in := map[uuid.UUID]bool{}
	for _, f := range b.out.Files {
		for _, e := range f.Episodes {
			if in[e] {
				return "The download has more than one file for " + b.codes(e) + ": " + b.names(e)
			}
			in[e] = true
		}
	}
	for _, old := range b.c.Files() {
		if old.Gone != "" || !slices.ContainsFunc(old.Episodes, func(e uuid.UUID) bool { return in[e] }) {
			continue
		}
		var more []uuid.UUID
		for _, e := range old.Episodes {
			if !in[e] {
				more = append(more, e)
			}
		}
		if len(more) > 0 {
			return fmt.Sprintf("%s also has %s, which would be lost", filepath.Base(old.Path), b.codes(more...))
		}
		i := slices.IndexFunc(b.out.Files, func(f planned) bool { return overlaps(f.Episodes, old.Episodes) })
		b.out.Files[i].Replaces = append(b.out.Files[i].Replaces, old.ID)
	}
	var missing []uuid.UUID
	for _, e := range b.d.Episodes {
		if !in[e] {
			missing = append(missing, e)
		}
	}
	if len(missing) > 0 && len(b.notNeeded) == 0 {
		b.out.Notes = append(b.out.Notes, "The download doesn't have "+b.codes(missing...))
	}
	return ""
}

func overlaps(a, b []uuid.UUID) bool {
	return slices.ContainsFunc(a, func(id uuid.UUID) bool { return slices.Contains(b, id) })
}

// names lists the planned files that have an episode, or all.
func (b *builder) names(ep uuid.UUID) string {
	var out []string
	for _, f := range b.out.Files {
		if ep == uuid.Nil || slices.Contains(f.Episodes, ep) {
			out = append(out, filepath.Base(f.Source))
		}
	}
	return strings.Join(out, ", ")
}

func (b *builder) codes(ids ...uuid.UUID) string {
	var out []string
	for _, e := range b.c.Title().Episodes {
		if slices.Contains(ids, e.ID) {
			out = append(out, e.Code())
		}
	}
	return strings.Join(out, ", ")
}

// season is the folder inside the title's for a file: where the season's
// files are now, else the one named after its number, else a new one.
func (b *builder) season(eps []uuid.UUID) string {
	if b.t.Kind == metadata.Movie || len(eps) == 0 {
		return ""
	}
	number := -1
	of := map[uuid.UUID]int{}
	for _, e := range b.c.Title().Episodes {
		of[e.ID] = e.Season
		if e.ID == eps[0] {
			number = e.Season
		}
	}
	count := map[string]int{}
	best := ""
	for _, f := range b.c.Files() {
		rel, err := filepath.Rel(b.t.Path, filepath.Dir(f.Path))
		if f.Gone != "" || err != nil || !filepath.IsLocal(rel) || len(f.Episodes) == 0 || of[f.Episodes[0]] != number {
			continue
		}
		if count[rel]++; count[rel] > count[best] || count[rel] == count[best] && rel < best {
			best = rel
		}
	}
	if len(count) > 0 {
		return best
	}
	want := b.named(number)
	named := seasonFolders(b.t.Path, number)
	if len(named) == 0 || slices.Contains(named, want) {
		return want
	}
	return named[0]
}

// seasonFolder is what a season's folder is called by the library's format.
func (s *Service) seasonFolder(ctx context.Context, t library.Title, number int) string {
	if s.season != nil {
		name, err := s.season(ctx, t, number)
		if err == nil && name != "." && filepath.IsLocal(name) && filepath.Base(name) == name {
			return name
		}
		s.log.Warn("the naming format can't name a season's folder, so it gets a plain name", "title", t.Name, "season", number, "error", err)
	}
	return fmt.Sprintf("Season %02d", number)
}

// seasonFolders are the folders in a title's that are named after a season and
// say nothing more; none if the title has no folder yet.
func seasonFolders(title string, number int) (named []string) {
	entries, _ := os.ReadDir(title)
	for _, e := range entries {
		m := plainSeason.FindStringSubmatch(e.Name())
		if e.IsDir() && (m != nil && fmt.Sprint(number) == strings.TrimLeft(m[1], "0") || number == 0 && (m != nil && strings.Trim(m[1], "0") == "" || strings.EqualFold(e.Name(), "Specials"))) {
			named = append(named, e.Name())
		}
	}
	return named
}

// subtitles adds those that go with a planned video: named like it, or any in
// the download of a single video.
func (b *builder) subtitles(files, videos []source) {
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f.rel))
		if !slices.Contains(subtitles, ext) {
			continue
		}
		for _, v := range b.out.Files {
			i := slices.IndexFunc(videos, func(s source) bool { return s.path == v.Source })
			if i < 0 {
				continue // subtitles that were added
			}
			rest, ok := strings.CutPrefix(f.base(), videos[i].base())
			if !ok || rest != "" && !strings.ContainsAny(rest[:1], "._- ") {
				if !b.only {
					continue
				}
				rest = "." + f.base()
			}
			target := strings.TrimSuffix(v.Target, filepath.Ext(v.Target)) + safe(rest) + ext
			if !slices.ContainsFunc(b.out.Files, func(p planned) bool { return p.Target == target }) {
				b.out.Files = append(b.out.Files, planned{Source: f.path, Size: f.size, Modified: f.modified, Root: b.root, Target: target, Kind: kindSubtitle, With: v.Source})
			}
			break
		}
	}
}

// free makes sure that no target is taken, except by a file that makes way.
func (b *builder) free() string {
	going := map[string]bool{}
	for _, old := range b.c.Files() {
		for _, f := range b.out.Files {
			if slices.Contains(f.Replaces, old.ID) {
				going[old.Path] = true
			}
		}
	}
	seen := map[string]bool{}
	for i := range b.out.Files { // the videos come first
		f := b.out.Files[i]
		p := filepath.Join(f.Root, f.Target)
		if going[p] {
			// The old file only leaves once the new one is there.
			ext := filepath.Ext(f.Target)
			was := strings.TrimSuffix(f.Target, ext)
			f.Target = was + " (2)" + ext
			b.out.Files[i], p = f, filepath.Join(f.Root, f.Target)
			for j, sub := range b.out.Files {
				if sub.With == f.Source {
					b.out.Files[j].Target = was + " (2)" + strings.TrimPrefix(sub.Target, was)
				}
			}
		}
		if seen[p] {
			return "Two files of the download would get the same name, " + filepath.Base(p)
		}
		seen[p] = true
		if _, err := os.Lstat(p); err == nil && !going[p] {
			if f.Kind == kindVideo {
				return fmt.Sprintf("There's already a file %s that isn't recorded for this; rescan %s and look at it", f.Target, b.t.Name)
			}
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Sprintf("Curator can't look into the library folder: %s", plain(err))
		}
	}
	b.out.Files = slices.DeleteFunc(b.out.Files, func(f planned) bool {
		_, err := os.Lstat(filepath.Join(f.Root, f.Target))
		return f.Kind == kindSubtitle && err == nil // the one there stays
	})
	return ""
}

// safe makes a file name of a release name, also for Windows and for shares.
func safe(name string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r < ' ' || r == 0x7f || r == 0xfffd:
			return -1
		case strings.ContainsRune(`/\:*?"<>|`, r):
			return ' '
		}
		return r
	}, name)
	if len(name) > 200 { // of the 255 bytes a name can have
		name = strings.ToValidUTF8(name[:200], "")
	}
	return strings.TrimRight(name, " .")
}

func idsJSON(ids []uuid.UUID) string {
	if ids == nil {
		return "[]"
	}
	b, _ := json.Marshal(ids) // UUIDs always encode
	return string(b)
}
