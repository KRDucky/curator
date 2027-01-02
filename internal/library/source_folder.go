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
	"syscall"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/transfer"
)

// The ID in a title folder's name says which provider the title gets its
// metadata from: [tvdbid-…] is TVDB, [tmdbid-…] TMDB (Ian, 2026-12-28). So the
// tag chooses the source on adoption, and changing the source changes the tag,
// also to [anilist-…] and [anidb-…] (Ian, 2027-01-01).
// Either happens only once the title is identified for certain.

// canBeSource reports whether a tag of provider p chooses a title's source on
// adoption. AniDB, IMDb and, for series, AniList only say which title it is.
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

// folderForSource is a title folder's name once its source is to instead of
// from: the tag of another source becomes to's, written the same way. A name
// without such a tag stays as it is; adding tags is up to the naming format.
func folderForSource(base string, kind metadata.Kind, from, to metadata.ID) string {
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
		if !canBeSource(id.Provider, kind) && id != from && id.Provider != to.Provider {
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
		if start > 0 && end < len(out) {
			switch out[start-1:start] + out[end:end+1] {
			case "[]", "{}", "()":
				start, end = start-1, end+1
			}
		}
		out = strings.TrimSpace(strings.TrimRight(out[:start], " ") + out[end:])
	}
	return out
}

// retag writes to the way an old tag is written: "TVDBID-1" to "TMDBID-2".
// Media servers know anilist-… and anidb-… without "id", and tvdbid-… with it.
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
	if !entrySource(to.Provider) && (len(word) > len(from) || entrySource(from)) {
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
	return filepath.Join(filepath.Dir(t.Path), folderForSource(base, t.Kind, t.Source(), to))
}

// moveFolder renames a title's folder on disk. It never replaces anything.
// was is what folderIdentity said of the folder when the change was previewed.
// renamed is false when an earlier attempt had already renamed that very
// folder and was cut short before the database was saved.
func moveFolder(conf *Confiner, from, to string, files []MediaFile, was string) (renamed bool, err error) {
	if len(filepath.Base(to)) > 255 {
		return false, refuse(fmt.Sprintf("the folder can't be renamed: %q is too long a name", filepath.Base(to)))
	}
	parent, err := conf.Check(filepath.Dir(from))
	if err != nil {
		return false, err
	}
	for _, r := range conf.Folders() {
		if within(r, from) {
			return false, refuse(fmt.Sprintf("%s holds the root folder %s, so it can't be renamed", from, r))
		}
	}
	if err := transfer.Settle(parent, filepath.Base(from)); err != nil {
		return false, err
	}
	at := from
	if _, err := os.Lstat(from); errors.Is(err, fs.ErrNotExist) || transfer.OnlyCase(parent, filepath.Base(to), filepath.Base(from)) {
		at = to
	}
	is, known, err := folderIdentity(at, from, files)
	if err != nil {
		return false, err
	}
	if is != was || at == to && known == 0 {
		return false, notThatFolder(at, from)
	}
	if at == to {
		return false, nil
	}
	// The parent as checked, so that no link put there since is followed.
	err = renameNoReplace(filepath.Join(parent, filepath.Base(from)), filepath.Join(parent, filepath.Base(to)))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrExist):
		return false, refuse(fmt.Sprintf("%s already exists, so the folder can't be renamed to it", to))
	}
	return false, refuse(fmt.Sprintf("%s couldn't be renamed to %s: %s", from, filepath.Base(to), renameReason(err)))
}

// renameReason explains a filesystem that can't rename safely.
func renameReason(err error) string {
	if errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EINVAL) {
		return "its filesystem can't rename without the risk of replacing another folder (" + err.Error() + ")"
	}
	return err.Error()
}

func notThatFolder(at, from string) error {
	if at == from {
		return refuse(fmt.Sprintf("%s or its files changed since the preview; look at the preview again", from))
	}
	return refuse(fmt.Sprintf("%s isn't there, and it isn't certain that %s is the same folder; if it is, rename it back and preview the change again", from, at))
}

// folderIdentity sums up which folder dir is, by what stays the same when it's
// renamed: its own inode, and the inode, kind, size and time of the files
// recorded in it under the name from. known is how many of those are there.
// Links aren't followed, neither dir itself nor anything that leads out of it.
func folderIdentity(dir, from string, files []MediaFile) (id string, known int, err error) {
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", 0, refuse(fmt.Sprintf("%s isn't there; check that its disk is mounted", dir))
	case err != nil:
		return "", 0, refuse(fmt.Sprintf("%s can't be read: %v", dir, err))
	case !fi.IsDir():
		return "", 0, refuse(fmt.Sprintf("%s isn't a folder but a file or a link, so it can't be renamed", dir))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", 0, refuse(fmt.Sprintf("%s can't be read: %v", dir, err))
	}
	defer func() { _ = root.Close() }()
	if now, err := root.Stat("."); err != nil || !os.SameFile(fi, now) {
		return "", 0, refuse(fmt.Sprintf("%s was replaced just now; try again", dir))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d", inode(fi))
	for _, f := range files {
		rel, ok := strings.CutPrefix(f.Path, from+"/")
		if !ok || !f.MissingSince.IsZero() {
			continue
		}
		st, err := root.Lstat(rel)
		if err != nil {
			fmt.Fprintf(&b, "\n%q gone", rel)
			continue
		}
		known++
		fmt.Fprintf(&b, "\n%q %d %s %d %d", rel, inode(st), st.Mode().Type(), st.Size(), st.ModTime().UnixNano())
	}
	return b.String(), known, nil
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
	// A torrent that still seeds is looked for at its import's target.
	_, err := tx.ExecContext(ctx, `UPDATE import_files SET target = substr(?1 || substr(root || '/' || target, length(?0) + 1), length(root) + 2)
		WHERE starts_with(root || '/' || target, ?0 || '/') AND starts_with(?1, root || '/')`, from, to)
	return err
}
