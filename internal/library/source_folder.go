package library

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser"
)

// The ID in a title folder's name says which provider the title gets its
// metadata from: [tvdbid-…] is TVDB, [tmdbid-…] TMDB (Ian, 2026-12-28). So the
// tag chooses the source on adoption, and changing the source changes the tag.
// Either happens only once the title is identified for certain.

// canBeSource reports whether a tag of provider p names a title's source.
// AniDB, IMDb and, for series, AniList only say which title it is.
func canBeSource(p metadata.Provider, kind metadata.Kind) bool {
	return listsEpisodes(p) || kind == metadata.Movie && p == metadata.AniList
}

// taggedSource is the source a title folder's own name asks for, among the
// IDs that identified it. With tags for several, the library's order decides.
func (l *lookup) taggedSource(base string, ev []Evidence) (metadata.ID, bool) {
	var out metadata.ID
	for _, e := range ev {
		if e.Origin != OriginPath || e.Scope != ScopeTitle || e.Component != base ||
			!canBeSource(e.ID.Provider, l.lib.Kind()) || l.rank(e.ID.Provider) < 0 {
			continue
		}
		if out.Value == "" || l.rank(e.ID.Provider) < l.rank(out.Provider) {
			out = e.ID
		}
	}
	return out, out.Value != ""
}

// folderForSource is a title folder's name once its source is to: the tag of
// another source becomes to's, written the same way. A name without such a
// tag stays as it is; adding tags is up to the naming format.
func folderForSource(base string, kind metadata.Kind, to metadata.ID) string {
	ids, err := parser.ExtractIDs(base)
	if err != nil {
		return base
	}
	type tag struct {
		start, end int
		id         metadata.ID
	}
	var tags []tag
	has := false
	for _, c := range ids {
		id := metaID(c.ProviderID)
		if !canBeSource(id.Provider, kind) {
			continue
		}
		if id == to {
			has = true
			continue
		}
		for _, src := range c.Sources {
			tags = append(tags, tag{src.Start, src.End, id})
		}
	}
	slices.SortFunc(tags, func(a, b tag) int { return b.start - a.start }) // from the end, so offsets hold
	out := base
	for i, t := range tags {
		if !has && i == len(tags)-1 {
			out = out[:t.start] + retag(out[t.start:t.end], t.id.Provider, to) + out[t.end:]
			continue
		}
		start, end := t.start, t.end
		if start > 0 && end < len(out) && strings.Contains("[] {} ()", out[start-1:start]+out[end:end+1]) {
			start, end = start-1, end+1
		}
		out = strings.TrimSpace(strings.TrimRight(out[:start], " ") + out[end:])
	}
	return out
}

// retag writes to the way an old tag is written: "TVDBID-1" to "TMDBID-2".
func retag(old string, from metadata.Provider, to metadata.ID) string {
	word := old
	if i := strings.IndexFunc(old, func(r rune) bool { return r < 'A' || r > 'z' || r > 'Z' && r < 'a' }); i > 0 {
		word = old[:i]
	}
	sep := "-"
	if rest := old[len(word):]; rest != "" && strings.ContainsAny(rest[:1], "=:-") {
		sep = rest[:1]
	}
	name := string(to.Provider)
	if len(word) > len(from) {
		name += "id"
	}
	if word == strings.ToUpper(word) {
		name = strings.ToUpper(name)
	}
	return name + sep + to.Value
}

// newFolder is where a title's folder goes when its source becomes to.
func newFolder(t Title, to metadata.ID) string {
	base := filepath.Base(t.Path)
	return filepath.Join(filepath.Dir(t.Path), folderForSource(base, t.Kind, to))
}

// moveFolder renames a title's folder on disk. It never replaces anything.
// done is false when an earlier attempt had already renamed it and was cut
// short before the database was saved.
func moveFolder(conf *Confiner, from, to string, files []MediaFile) (done bool, err error) {
	if len(filepath.Base(to)) > 255 {
		return false, refuse(fmt.Sprintf("the folder can't be renamed: %q is too long a name", filepath.Base(to)))
	}
	for _, p := range []string{filepath.Dir(from), filepath.Dir(to)} {
		if _, err := conf.Check(p); err != nil {
			return false, err
		}
	}
	for _, r := range conf.Folders() {
		if within(r, from) {
			return false, refuse(fmt.Sprintf("%s holds the root folder %s, so it can't be renamed", from, r))
		}
	}
	_, ferr := os.Lstat(from)
	_, terr := os.Lstat(to)
	switch {
	case ferr == nil && errors.Is(terr, fs.ErrNotExist):
		if err := os.Rename(from, to); err != nil {
			return false, refuse(fmt.Sprintf("%s couldn't be renamed to %s: %v", from, filepath.Base(to), err))
		}
		return true, nil
	case errors.Is(ferr, fs.ErrNotExist) && terr == nil && sameFiles(from, to, files):
		return false, nil
	case terr == nil:
		return false, refuse(fmt.Sprintf("%s already exists, so the folder can't be renamed to it", to))
	case ferr != nil:
		return false, refuse(fmt.Sprintf("%s can't be read: %v", from, ferr))
	}
	return false, refuse(fmt.Sprintf("%s can't be read: %v", to, terr))
}

// sameFiles reports whether to holds the files recorded in from.
func sameFiles(from, to string, files []MediaFile) bool {
	n := 0
	for _, f := range files {
		rel, ok := strings.CutPrefix(f.Path, from+"/")
		if !ok || !f.MissingSince.IsZero() {
			continue
		}
		st, err := os.Stat(filepath.Join(to, rel))
		if err != nil || st.Size() != f.Size {
			return false
		}
		n++
	}
	return n > 0
}

// recordMove follows a renamed title folder in everything that stores paths.
// Files of other titles in it, such as linked films, move along.
func recordMove(ctx context.Context, tx bun.Tx, from, to string) error {
	// Anything a scan recorded at the new name before is about this title.
	if err := clearUnmatched(ctx, tx, to); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM library_nfo_sidecars WHERE path = ?0 OR starts_with(path, ?0 || '/')", to); err != nil {
		return err
	}
	for _, c := range [][2]string{
		{"titles", "path"}, {"media_files", "path"}, {"unmatched", "path"},
		{"library_nfo_sidecars", "path"}, {"library_nfo_sidecars", "title_path"},
	} {
		if _, err := tx.ExecContext(ctx, "UPDATE ?0 SET ?1 = ?3 || substr(?1, length(?2) + 1) WHERE ?1 = ?2 OR starts_with(?1, ?2 || '/')",
			bun.Ident(c[0]), bun.Ident(c[1]), from, to); err != nil {
			return fmt.Errorf("move the recorded %s: %w", c[0], err)
		}
	}
	return nil
}
