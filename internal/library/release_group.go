package library

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/parser/quality"
)

// A file may have lost its release group, because another app renamed it or
// because the release's name never had it. The NFO that came with the release
// often still says it: in the release name a scene NFO prints, in a field that
// a media manager wrote, or in the NFO's own name. Curator asks it only when
// the group is missing, and never replaces one that is there.

const (
	maxGroupNFO    = 1 << 20 // bytes read of one NFO
	maxGroupNFOs   = 25      // NFOs tried for one file
	maxNFOReleases = 100     // names in one NFO that are parsed
)

// GroupQuery says which file the release group is wanted of.
type GroupQuery struct {
	Library  metadata.Library
	Titles   []string // names the title goes by
	Year     int
	Name     string    // the file's or release's name, without an extension
	Episodes []Episode // what the file holds; none for a movie
}

// GroupNFO is an NFO that may say it. Own is set for the one that is the
// file's alone: named like it. Any other has to name the same title and
// episodes.
type GroupNFO struct {
	Root *os.Root
	Path string // inside Root
	Own  bool
}

// FoundGroup is a release group and the NFO it was read from.
type FoundGroup struct {
	Group string
	NFO   string // its file name
}

// notGroup is what the release rules, as in Sonarr and Radarr, take for a group
// at the end of a name that has none: "Title [1080p]", "Title [x265]". Words
// that a group might go by, such as DUAL or BD, aren't in it: one that is there
// is never replaced.
var notGroup = regexp.MustCompile(`(?i)^(?:\d{3,4}[pi]|[xh]26[456]|hevc|avc|av1|vp9|xvid|divx|(?:8|10|12)bits?|webrip|webdl|hdtv|sdtv|bluray|bdrip|brrip|dvdrip|remux|` +
	`hdr|hdr10|aac|ac3|eac3|ddp|dts|truehd|atmos|flac|opus|mp3|lpcm)$`)

// NoReleaseGroup reports whether a parsed release group is none: empty, or a
// quality or codec in the place of one.
func NoReleaseGroup(group string) bool { return group == "" || notGroup.MatchString(group) }

// releaseGroup is the group in a release's name, by the library's rules.
func releaseGroup(name string, lib metadata.Library) string {
	g := ""
	if lib.Kind() == metadata.Movie {
		g = parser.ParseMovieReleaseGroup(name)
	} else {
		g = parser.ParseReleaseGroup(name)
	}
	if NoReleaseGroup(g) {
		return ""
	}
	return g
}

// WithReleaseGroup adds a group to a release name that has none, as
// "-GROUP". The name stays as it is if the group wouldn't be read back from it.
func WithReleaseGroup(name, group string, lib metadata.Library) string {
	if name == "" || group == "" || releaseGroup(name, lib) != "" {
		return name
	}
	if with := name + "-" + group; releaseGroup(with, lib) == group {
		return with
	}
	return name
}

// FindReleaseGroup reads a missing release group from NFOs. Those of the file
// itself come first. It finds nothing when they disagree; note then says so.
func FindReleaseGroup(q GroupQuery, nfos []GroupNFO) (found FoundGroup, note string) {
	if releaseGroup(q.Name, q.Library) != "" {
		return FoundGroup{}, ""
	}
	nfos = slices.Clone(nfos)
	slices.SortFunc(nfos, func(a, b GroupNFO) int { return cmp.Compare(a.Path, b.Path) })
	w := q.wanted()
	var all []FoundGroup
	for _, own := range []bool{true, false} {
		if len(all) > 0 {
			break // its own NFO has said it
		}
		tried := 0
		for _, n := range nfos {
			if n.Own != own {
				continue
			}
			if tried++; tried > maxGroupNFOs {
				break
			}
			base := filepath.Base(n.Path)
			groups := w.fromName(strings.TrimSuffix(base, filepath.Ext(base)), own)
			if len(groups) == 0 {
				// One that can't be read is as good as none here; indexing
				// reports it if it's metadata.
				if data, err := readGroupNFO(n.Root, n.Path); err == nil {
					groups = w.fromText(data, own)
				}
			}
			for _, g := range groups {
				if !slices.ContainsFunc(all, func(f FoundGroup) bool { return strings.EqualFold(f.Group, g) }) {
					all = append(all, FoundGroup{g, base})
				}
			}
		}
	}
	switch len(all) {
	case 0:
		return FoundGroup{}, ""
	case 1:
		return all[0], ""
	}
	var names []string
	for _, f := range all {
		names = append(names, fmt.Sprintf("%s (%s)", f.Group, f.NFO))
	}
	return FoundGroup{}, fmt.Sprintf("%s has no release group in its name, and the NFOs name several: %s", q.Name, strings.Join(names, ", "))
}

// wanted is a query, with what the file's own name adds to it.
type wanted struct {
	GroupQuery
	keys    []string
	quality quality.Model
}

func (q GroupQuery) wanted() wanted {
	w := wanted{GroupQuery: q}
	add := func(title string) {
		if k := MatchKey(title); k != "" && !slices.Contains(w.keys, k) {
			w.keys = append(w.keys, k)
		}
	}
	for _, t := range q.Titles {
		add(t)
	}
	if q.Library.Kind() == metadata.Movie {
		w.quality = quality.ParseMovieName(q.Name)
	} else {
		w.quality = quality.ParseSeriesName(q.Name)
	}
	return w
}

// fromName is the group of a release name, if it is that of the wanted file.
func (w wanted) fromName(name string, own bool) []string {
	if name == "" || len(name) > parser.MaxNameLength {
		return nil
	}
	g := releaseGroup(name, w.Library)
	if !plausibleGroup(g) {
		return nil
	}
	kind := parserKind(w.Library.Anime())
	if w.Library.Kind() == metadata.Movie {
		kind = parser.Movies
		if w.Library.Anime() {
			kind = parser.AnimeMovies
		}
	}
	r, err := parser.Parse(name, kind)
	if err != nil {
		return nil
	}
	if r.Movie != nil {
		if !w.sameQuality(r.Movie.Quality) || w.Year != 0 && r.Movie.Year != 0 && abs(w.Year-r.Movie.Year) > 1 {
			return nil
		}
		if !own && (r.Movie.Year == 0 || !slices.ContainsFunc(r.Movie.MovieTitles, w.called)) {
			return nil
		}
		return []string{g}
	}
	if !w.sameQuality(r.Episode.Quality) {
		return nil
	}
	same, known := w.sameEpisodes(r.Episode, name)
	if known && !same || !own && (!known || !w.called(r.Episode.SeriesTitleInfo.Title) && !w.called(r.Episode.SeriesTitleInfo.TitleWithoutYear)) {
		return nil
	}
	return []string{g}
}

func (w wanted) called(title string) bool { return slices.Contains(w.keys, MatchKey(title)) }

// sameQuality asks for a quality, which tells a release name from any other
// text with a dash in it. One that differs from the file's is another release:
// the NFO of a file that has been replaced since.
// Only what both names really say counts: the parser takes a plain "1080p" for
// HDTV.
func (w wanted) sameQuality(q quality.Model) bool {
	if q.Quality.Key == quality.KeyUnknown {
		return false
	}
	both := func(a, b quality.DetectionSource) bool {
		return a == quality.DetectedName && b == quality.DetectedName
	}
	a, b := w.quality, q
	return (!both(a.ResolutionDetectionSource, b.ResolutionDetectionSource) || a.Quality.Resolution == b.Quality.Resolution) &&
		(!both(a.SourceDetectionSource, b.SourceDetectionSource) || a.Quality.Source == b.Quality.Source)
}

// sameEpisodes reports whether a release holds all of the file's episodes, if
// its numbers can be compared with theirs.
func (w wanted) sameEpisodes(e *parser.EpisodeInfo, name string) (same, known bool) {
	if len(w.Episodes) == 0 {
		return false, false
	}
	p := readNumbers(e, name, w.Library.Anime())
	for _, ep := range w.Episodes {
		switch {
		case p.Season != nil && e.FullSeason:
			same = ep.Season == *p.Season
		case p.Season != nil && len(p.Episodes) > 0:
			same = ep.Season == *p.Season && slices.Contains(p.Episodes, ep.Number)
		case len(p.Absolute) > 0 && ep.Absolute != 0:
			same = slices.Contains(p.Absolute, ep.Absolute)
		case p.AirDate != "" && !ep.Aired.IsZero():
			same = ep.Aired.UTC().Format("2006-01-02") == p.AirDate
		default:
			return false, false
		}
		if !same {
			return false, true
		}
	}
	return true, true
}

var (
	structured = regexp.MustCompile(`(?i)<(?:movie|tvshow|season|episodedetails)[\s/>]`)
	// The fields in which media managers keep a file's first name.
	nfoName  = regexp.MustCompile(`(?i)<(?:original_?filename|filenameandpath|release_?name|scene_?name)>([^<]+)</`)
	nfoGroup = regexp.MustCompile(`(?i)<release_?group>([^<]+)</`)
	// "Release Group....: GRP"
	groupLine = regexp.MustCompile(`(?i)^release[ ._-]?group[ ._]*[:=][ ._]*(\S+)$`)
	groupText = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._&!+'@-]*$`)
)

func plausibleGroup(g string) bool {
	switch strings.ToLower(g) {
	case "", "none", "n/a", "na", "unknown", "nogroup", "nogrp":
		return false
	}
	return len(g) <= 50 && groupText.MatchString(g)
}

// fromText reads what is in an NFO.
func (w wanted) fromText(data []byte, own bool) (out []string) {
	add := func(groups ...string) {
		for _, g := range groups {
			if !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, g) }) {
				out = append(out, g)
			}
		}
	}
	direct := func(g string) { // it names a group, and not of which release
		if g = strings.TrimSpace(g); own && plausibleGroup(g) {
			add(g)
		}
	}
	// Scene NFOs draw with code page 437; the names in them are ASCII.
	text := strings.Map(func(r rune) rune {
		if r == '\n' || r >= ' ' && r < 0x7f {
			return r
		}
		return ' '
	}, string(data))
	if structured.MatchString(text) {
		// Only these fields: a plot may mention anything.
		for _, m := range nfoGroup.FindAllStringSubmatch(string(data), 10) {
			direct(html.UnescapeString(m[1]))
		}
		if len(out) > 0 {
			return out
		}
		for _, m := range nfoName.FindAllStringSubmatch(string(data), maxNFOReleases) {
			name := strings.ReplaceAll(strings.TrimSpace(html.UnescapeString(m[1])), `\`, "/")
			name = name[strings.LastIndexByte(name, '/')+1:]
			if IsVideo(name) {
				name = strings.TrimSuffix(name, filepath.Ext(name))
			}
			add(w.fromName(name, own)...)
		}
		return out
	}
	tried := map[string]bool{}
	try := func(name string) {
		// Most words aren't names, and parsing is slow.
		if len(name) < 10 || !strings.ContainsAny(name, "-]") || !strings.ContainsAny(name, "0123456789") || strings.Contains(name, "://") ||
			tried[name] || len(tried) >= maxNFOReleases {
			return
		}
		tried[name] = true
		add(w.fromName(name, own)...)
	}
	var labelled []string
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.Trim(line, " |*#:=-_.~<>")
		if m := groupLine.FindStringSubmatch(line); m != nil {
			labelled = append(labelled, m[1])
			continue
		}
		if i := strings.IndexByte(line, '['); i >= 0 && strings.Contains(line, " ") && (i == 0 || strings.HasSuffix(strings.TrimSpace(line[:i]), ":")) {
			try(line[i:]) // "[Group] Title - 01 [1080p]", which has spaces
			continue
		}
		for _, word := range strings.Fields(line) {
			try(strings.Trim(word, `"',;:|*<>`))
		}
	}
	if len(out) == 0 {
		for _, g := range labelled {
			direct(g)
		}
	}
	return out
}

// readGroupNFO reads a small regular file below root. It doesn't follow links.
func readGroupNFO(root *os.Root, name string) ([]byte, error) {
	st, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxGroupNFO {
		return nil, errors.New("not a small regular file")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if now, err := f.Stat(); err != nil || !os.SameFile(st, now) {
		return nil, errors.New("it changed while it was read")
	}
	return io.ReadAll(io.LimitReader(f, maxGroupNFO))
}

// RecoverReleaseGroups fills in the release group of a title's recorded files
// that have none, from the NFOs beside them, and adds it to their release
// names. A group that is recorded stays. Only the database changes; the files
// get the group in their names when they're renamed. notes say where NFOs
// disagree.
func (s *Store) RecoverReleaseGroups(ctx context.Context, t Title) (notes []string, err error) {
	files, err := s.Files(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	parsed := map[uuid.UUID]ParsedFile{}
	files = slices.DeleteFunc(files, func(f MediaFile) bool {
		var p ParsedFile
		if !f.MissingSince.IsZero() || !within(f.Path, t.Path) || len(f.Parsed) > 0 && json.Unmarshal(f.Parsed, &p) != nil {
			return true
		}
		parsed[f.ID] = p
		return !NoReleaseGroup(p.Group)
	})
	if len(files) == 0 {
		return nil, nil
	}
	cfg, err := s.NFOSettings(ctx, t.Library)
	if err != nil || !cfg.Read {
		return nil, err
	}
	conf, err := s.Confiner(ctx)
	if err != nil {
		return nil, err
	}
	dir, err := conf.Check(t.Path)
	if err != nil {
		if r, ok := IsRefused(err); ok {
			return []string{r.Reason}, nil
		}
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return []string{fmt.Sprintf("the NFOs in %s can't be read: %v", t.Path, err)}, nil
	}
	defer root.Close()
	eps := map[uuid.UUID]Episode{}
	if t.Kind == metadata.Series {
		all, err := s.Episodes(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		for _, e := range all {
			eps[e.ID] = e
		}
	}
	folders := map[string][]string{} // names in a folder
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return notes, err
		}
		rel, err := filepath.Rel(t.Path, f.Path)
		if err != nil {
			continue
		}
		in := filepath.Dir(rel)
		names, ok := folders[in]
		if !ok {
			if d, err := root.Open(in); err == nil {
				names, _ = d.Readdirnames(-1)
				d.Close()
			}
			folders[in] = names
		}
		p := parsed[f.ID]
		stem := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
		q := GroupQuery{Library: t.Library, Titles: []string{t.Name, p.Title}, Year: t.Year, Name: stem}
		for _, id := range f.EpisodeIDs {
			if e, ok := eps[id]; ok {
				q.Episodes = append(q.Episodes, e)
			}
		}
		found, note := FindReleaseGroup(q, groupNFOs(root, in, stem, names))
		if note != "" {
			notes = append(notes, note)
		}
		if found.Group == "" {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE media_files SET release_name = ?,
			parsed = parsed || jsonb_build_object('group', ?::text, 'groupFrom', ?::text)
			WHERE id = ? AND release_name = ? AND coalesce(parsed->>'group', '') = ?`,
			WithReleaseGroup(f.ReleaseName, found.Group, t.Library), found.Group, found.NFO, f.ID, f.ReleaseName, p.Group); err != nil {
			return notes, fmt.Errorf("record the release group of %s: %w", f.Path, err)
		}
	}
	return notes, nil
}

// groupNFOs are the NFOs in a folder that may say the group of the video named
// stem: its own, and those that aren't another video's. A movie.nfo belongs to
// the only video beside it.
func groupNFOs(root *os.Root, dir, stem string, names []string) (out []GroupNFO) {
	videos, only := map[string]bool{}, true
	for _, n := range names {
		if IsVideo(n) {
			base := strings.TrimSuffix(n, filepath.Ext(n))
			videos[base] = true
			only = only && (base == stem || extraReason(n) != "")
		}
	}
	for _, n := range names {
		base := strings.TrimSuffix(n, filepath.Ext(n))
		if own := base == stem || only && n == "movie.nfo"; strings.EqualFold(filepath.Ext(n), ".nfo") && (own || !videos[base]) {
			out = append(out, GroupNFO{Root: root, Path: filepath.Join(dir, n), Own: own})
		}
	}
	return out
}

func abs(n int) int { return max(n, -n) }
