package migrate

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

// revisionPrefix names the way a revision is made. A preview or a queued
// import from a Curator that made it differently can't be compared.
const revisionPrefix = "v2:"

const previewAgain = " Preview again before importing."

// snapshot is what the user agrees to by importing a preview. Two previews
// with the same snapshot import the same things. Inventory has put the titles
// and their IDs in an order that doesn't depend on the source's replies.
type snapshot struct {
	Source   Source
	Titles   []snapshotTitle
	Formats  map[string]snapshotPart `json:",omitempty"`
	Profiles map[string]snapshotPart `json:",omitempty"`
}

// snapshotTitle leaves the number of files out: Sonarr counts another one
// each time it imports an episode, and the import reads the number again.
// Whether there are any files at all is kept.
type snapshotTitle struct {
	Key         string
	Name        string
	Year        int      `json:",omitempty"`
	IDs         []string `json:",omitempty"`
	Library     metadata.Library
	RootLibrary metadata.Library `json:",omitempty"`
	Monitored   bool             `json:",omitempty"`
	TrackNew    *bool            `json:",omitempty"`
	Profile     string           `json:",omitempty"`
	SourcePath  string
	Root        string `json:",omitempty"`
	Folder      string `json:",omitempty"`
	NoFiles     bool   `json:",omitempty"`
	Wanted      bool   `json:",omitempty"`
	Problem     string `json:",omitempty"`
}

type snapshotPart struct{ Name, Hash string }

// key identifies a title within its source.
func (e Entry) key() string {
	if e.sourceKey != "" {
		return e.sourceKey
	}
	return strconv.Itoa(e.SourceID)
}

func byKey(a, b Entry) int {
	return cmp.Or(cmp.Compare(a.SourceID, b.SourceID), strings.Compare(a.sourceKey, b.sourceKey), strings.Compare(a.SourcePath, b.SourcePath))
}

func byProvider(a, b metadata.ID) int {
	return cmp.Or(cmp.Compare(a.Provider, b.Provider), strings.Compare(a.Value, b.Value))
}

// canonical writes the same mapping the same way, however it was typed.
func (s Source) canonical() Source {
	s.URL = strings.TrimRight(s.URL, "/")
	roots := map[string]string{}
	for from, to := range s.Roots {
		if clean, err := library.CleanFolder(to); err == nil {
			to = clean
		}
		roots[normalizeRoot(from)] = to
	}
	libraries := map[string]metadata.Library{}
	for from, lib := range s.RootLibraries {
		libraries[normalizeRoot(from)] = lib
	}
	s.Roots, s.RootLibraries = roots, libraries
	return s
}

func (b Batch) snapshot() snapshot {
	// PostgreSQL can't store a NUL in jsonb.
	text := func(s string) string { return strings.ReplaceAll(s, "\x00", "\uFFFD") }
	s := snapshot{Source: b.Source.canonical(), Formats: b.Catalog.formatParts, Profiles: b.Catalog.profileParts, Titles: []snapshotTitle{}}
	for _, e := range b.Entries {
		t := snapshotTitle{
			Key: text(e.key()), Name: text(e.Name), Year: e.Year, Library: e.Library, RootLibrary: e.RootLibrary,
			Monitored: e.Monitored, TrackNew: e.TrackNew, SourcePath: text(e.SourcePath), Root: e.Root, Folder: text(e.Folder),
			NoFiles: e.NoFiles, Wanted: e.Wanted, Problem: text(e.Problem),
		}
		if b.Source.ImportProfiles {
			t.Profile = text(e.Profile)
		}
		for _, id := range e.IDs {
			t.IDs = append(t.IDs, text(id.String()))
		}
		s.Titles = append(s.Titles, t)
	}
	return s
}

// Revision is the same for two previews that would import the same things.
func (b Batch) Revision() (string, error) {
	rev, _, err := b.revision()
	return rev, err
}

func (b Batch) revision() (rev string, raw []byte, err error) {
	raw, err = json.Marshal(b.snapshot())
	return fmt.Sprintf("%s%x", revisionPrefix, sha256.Sum256(raw)), raw, err
}

const keptPreviews = 10

func savePreview(ctx context.Context, d bun.IDB, rev string, raw []byte) error {
	_, err := d.ExecContext(ctx, `INSERT INTO library_previews(revision,snapshot) VALUES (?,?::jsonb)
 ON CONFLICT (revision) DO UPDATE SET created_at=now()`, rev, string(raw))
	return err
}

// SavePreview keeps what a preview shows, so that a later import can say what
// changed. It returns the revision to import with.
func (q Queue) SavePreview(ctx context.Context, b Batch) (string, error) {
	rev, raw, err := b.revision()
	if err != nil {
		return "", err
	}
	err = q.DB.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := savePreview(ctx, tx, rev, raw); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM library_previews
 WHERE revision NOT IN (SELECT revision FROM library_previews ORDER BY created_at DESC, revision LIMIT ?)
 AND revision NOT IN (SELECT revision FROM library_imports WHERE finished_at IS NULL)`, keptPreviews)
		return err
	})
	return rev, err
}

// Changed says why b isn't what the preview with this revision showed. It is
// empty if nothing changed.
func (q Queue) Changed(ctx context.Context, previewed string, b Batch) (string, error) {
	rev, err := b.Revision()
	if err != nil || rev == previewed {
		return "", err
	}
	if !strings.HasPrefix(previewed, revisionPrefix) {
		return "This preview was made by an earlier version of Curator." + previewAgain, nil
	}
	var raw string
	err = q.DB.Bun.NewRaw("SELECT snapshot FROM library_previews WHERE revision=?", previewed).Scan(ctx, &raw)
	if db.IsNoRows(err) {
		return "The inventory changed. Curator no longer has the earlier preview, so it can't say how." + previewAgain, nil
	}
	if err != nil {
		return "", err
	}
	var old snapshot
	if err := json.Unmarshal([]byte(raw), &old); err != nil {
		return "", err
	}
	return "The inventory changed since your preview: " + strings.Join(changes(old, b.snapshot()), "; ") + "." + previewAgain, nil
}

// changes describes how two snapshots differ.
func changes(old, now snapshot) []string {
	if out := sourceChanges(old.Source, now.Source); len(out) > 0 {
		// Every title may differ because of this. Listing them would hide it.
		return out
	}
	var out []string
	before := map[string]snapshotTitle{}
	for _, t := range old.Titles {
		before[t.Key] = t
	}
	names := map[string][]string{}
	note := func(what string, t snapshotTitle, detail string) {
		name := shorten(t.Name)
		if name == "" {
			name = "title " + shorten(t.Key)
		}
		names[what] = append(names[what], name+detail)
	}
	const (
		added      = "added"
		removed    = "removed"
		identity   = "provider IDs changed"
		renamed    = "name or year changed"
		moved      = "source folder changed"
		folder     = "Curator folder changed"
		libraries  = "library changed"
		monitoring = "monitoring changed"
		profile    = "quality profile changed"
		files      = "files appeared or disappeared"
		review     = "review status changed"
	)
	for _, t := range now.Titles {
		was, ok := before[t.Key]
		if !ok {
			note(added, t, "")
			continue
		}
		delete(before, t.Key)
		if !slices.Equal(was.IDs, t.IDs) {
			note(identity, t, " ("+idList(was.IDs)+" → "+idList(t.IDs)+")")
		}
		if was.Name != t.Name || was.Year != t.Year {
			note(renamed, t, "")
		}
		if was.SourcePath != t.SourcePath {
			note(moved, t, "")
		} else if was.Folder != t.Folder || was.Root != t.Root {
			note(folder, t, "")
		}
		if was.Library != t.Library || was.RootLibrary != t.RootLibrary {
			note(libraries, t, "")
		}
		if was.Monitored != t.Monitored || !sameChoice(was.TrackNew, t.TrackNew) {
			note(monitoring, t, "")
		}
		if was.Profile != t.Profile {
			note(profile, t, "")
		}
		if was.NoFiles != t.NoFiles || was.Wanted != t.Wanted {
			note(files, t, "")
		}
		if was.Problem != t.Problem {
			detail := " (ready now)"
			if t.Problem != "" {
				detail = " (" + shorten(t.Problem) + ")"
			}
			note(review, t, detail)
		}
	}
	for _, t := range old.Titles {
		if _, gone := before[t.Key]; gone {
			note(removed, t, "")
		}
	}
	for _, what := range []string{added, removed, identity, moved, folder, libraries, monitoring, profile, files, renamed, review} {
		if n := names[what]; len(n) > 0 {
			out = append(out, what+": "+few(n, len(n)))
		}
	}
	if n := partChanges(old.Formats, now.Formats); len(n) > 0 {
		out = append(out, "custom formats changed: "+few(n, len(n)))
	}
	if n := partChanges(old.Profiles, now.Profiles); len(n) > 0 {
		out = append(out, "quality profiles changed: "+few(n, len(n)))
	}
	return out
}

func sourceChanges(old, now Source) []string {
	var out []string
	for _, c := range []struct {
		changed bool
		what    string
	}{
		{old.App != now.App || old.URL != now.URL, "another source server"},
		{!maps.Equal(old.Roots, now.Roots), "folder mapping changed"},
		{!maps.Equal(old.RootLibraries, now.RootLibraries) || old.Library != now.Library, "destination library changed"},
		{old.OnlyPath != now.OnlyPath, "another selection of titles"},
		{old.IncludeWanted != now.IncludeWanted, "the option to include titles without files changed"},
		{old.ImportProfiles != now.ImportProfiles, "the option to copy profiles changed"},
		{old.ImportHistory != now.ImportHistory, "the option to copy history changed"},
	} {
		if c.changed {
			out = append(out, c.what)
		}
	}
	return out
}

func partChanges(old, now map[string]snapshotPart) []string {
	var out []string
	keys := maps.Clone(old)
	if keys == nil {
		keys = map[string]snapshotPart{}
	}
	maps.Copy(keys, now)
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if old[k] != now[k] {
			out = append(out, shorten(keys[k].Name))
		}
	}
	return out
}

func sameChoice(a, b *bool) bool { return a == b || a != nil && b != nil && *a == *b }

func idList(ids []string) string {
	if len(ids) == 0 {
		return "none"
	}
	return shorten(strings.Join(ids, ", "))
}

const fewNames = 3

// few names the first of total titles, formats or profiles.
func few(names []string, total int) string {
	names = names[:min(len(names), fewNames)]
	list := strings.Join(names, ", ")
	if total > len(names) {
		list += fmt.Sprintf(" and %d more", total-len(names))
	}
	return list
}

func shorten(s string) string {
	const most = 100
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "…"
	}
	return s
}

// hashJSON hashes a JSON value apart from the order of the keys in its
// objects. unordered names the lists whose own order means nothing.
func hashJSON(v any, unordered ...string) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var object map[string]any
	if err := dec.Decode(&object); err != nil {
		return "", err
	}
	for _, name := range unordered {
		items, _ := object[name].([]any)
		sorted := make([]string, 0, len(items))
		for _, item := range items {
			b, err := json.Marshal(item)
			if err != nil {
				return "", err
			}
			sorted = append(sorted, string(b))
		}
		slices.Sort(sorted)
		object[name] = sorted
	}
	if raw, err = json.Marshal(object); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}
