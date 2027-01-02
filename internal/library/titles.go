package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"golang.org/x/text/unicode/norm"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

// Title is a series or movie in a library.
type Title struct {
	bun.BaseModel `bun:"table:titles"`

	ID             uuid.UUID         `bun:"id,pk,type:uuid"`
	ItemID         uuid.UUID         `bun:"item_id,type:uuid"`
	Kind           metadata.Kind     `bun:"kind"`
	Library        metadata.Library  `bun:"library"`
	SourceProvider metadata.Provider `bun:"source_provider"`
	SourceID       string            `bun:"source_id"`
	// EpisodeProvider and EpisodeID are set when the episodes come from
	// another provider than the details: see EpisodeSource.
	EpisodeProvider metadata.Provider `bun:"episode_provider"`
	EpisodeID       string            `bun:"episode_id"`
	Ordering        string            `bun:"ordering"` // in the episode source
	// SourceIssue and SourceWarning say what the last refresh found wrong
	// with the title's source or episode source (refresh.go).
	SourceIssue   SourceIssue `bun:"source_issue"`
	SourceWarning string      `bun:"source_warning"`
	Name          string      `bun:"name"`
	SortName      string      `bun:"sort_name"`
	Year          int         `bun:"year,nullzero"`
	Path          string      `bun:"path"`
	RootFolderID  uuid.UUID   `bun:"root_folder_id,type:uuid"`
	Tracked       bool        `bun:"tracked"`
	TrackNew      bool        `bun:"track_new"`
	Staged        bool        `bun:"staged"` // see Live
	AddedAt       time.Time   `bun:"added_at,nullzero,default:current_timestamp"`
	UpdatedAt     time.Time   `bun:"updated_at,nullzero,default:current_timestamp"`
}

// Source is the provider ID the title's metadata comes from.
func (t Title) Source() metadata.ID {
	return metadata.ID{Provider: t.SourceProvider, Value: t.SourceID}
}

// EpisodeSource is the provider ID a series' seasons, episode numbers and
// episode IDs come from. It's the title's source unless the user chose another.
func (t Title) EpisodeSource() metadata.ID {
	if t.EpisodeProvider == "" {
		return t.Source()
	}
	return metadata.ID{Provider: t.EpisodeProvider, Value: t.EpisodeID}
}

// numberAt makes id the provider that numbers the episodes.
func (t *Title) numberAt(id metadata.ID) {
	if t.EpisodeProvider, t.EpisodeID = id.Provider, id.Value; id == t.Source() {
		t.EpisodeProvider, t.EpisodeID = "", ""
	}
}

// TrackMode is the Track choice when a title is added.
type TrackMode string

const (
	TrackAll         TrackMode = "all"          // every episode, except specials
	TrackFuture      TrackMode = "future"       // episodes that haven't aired yet
	TrackFirstSeason TrackMode = "first_season" // season 1 only
	TrackNone        TrackMode = "none"         // nothing yet
)

func (m TrackMode) valid() bool {
	switch m {
	case TrackAll, TrackFuture, TrackFirstSeason, TrackNone:
		return true
	}
	return false
}

// NewTitle is what AddTitle needs.
type NewTitle struct {
	review   *Unmatched
	Library  metadata.Library
	Item     metadata.Item
	Source   metadata.ID // the provider the metadata comes from
	Episodes metadata.ID // series only; where the episodes come from, if elsewhere
	Ordering string      // series only; "" for the provider's aired order
	Name     string
	Year     int
	Path     string // the title's folder, under a root folder
	Track    TrackMode
	TrackNew *bool // Optional override for episodes discovered after initial import.
	// Existing: the folder is there already, or an import names it. Then the
	// title may join a staged root folder, and is staged itself.
	Existing bool
}

// AddTitle stores a title. Its folder must sit inside a root folder (any
// library's, since migrated titles may live elsewhere) but needn't exist
// yet. It refuses a second title for the same metadata item or folder.
func (s *Store) AddTitle(ctx context.Context, n NewTitle) (Title, error) {
	return s.addTitle(ctx, n, nil)
}

func (s *Store) addTitle(ctx context.Context, n NewTitle, finish func(context.Context, bun.Tx, Title) error) (Title, error) {
	if !validLibrary(n.Library) {
		return Title{}, fmt.Errorf("unknown library %q", n.Library)
	}
	if n.Item.ID == uuid.Nil {
		return Title{}, errors.New("add title: no metadata item")
	}
	if n.Item.Kind != n.Library.Kind() {
		return Title{}, refuse(fmt.Sprintf("%s is a %s; %s holds %s", n.Name, n.Item.Kind, libraryName(n.Library), kindPlural(n.Library.Kind())))
	}
	if n.Source.Provider == "" || n.Source.Value == "" {
		return Title{}, errors.New("add title: no metadata source")
	}
	if n.Ordering != "" && n.Library.Kind() != metadata.Series {
		return Title{}, errors.New("add title: only series have an episode order")
	}
	if strings.TrimSpace(n.Name) == "" {
		return Title{}, errors.New("add title: no name")
	}
	if n.Track == "" {
		n.Track = TrackAll
	}
	if !n.Track.valid() {
		return Title{}, fmt.Errorf("add title: unknown track choice %q", n.Track)
	}
	p, err := CleanFolder(n.Path)
	if err != nil {
		return Title{}, err
	}

	t := Title{
		ID:             db.NewID(),
		ItemID:         n.Item.ID,
		Kind:           n.Item.Kind,
		Library:        n.Library,
		SourceProvider: n.Source.Provider,
		SourceID:       n.Source.Value,
		Ordering:       n.Ordering,
		Name:           strings.TrimSpace(n.Name),
		SortName:       SortName(n.Name),
		Year:           n.Year,
		Path:           p,
		Tracked:        n.Track != TrackNone,
		TrackNew:       n.Track == TrackAll || n.Track == TrackFuture,
	}
	if n.Episodes.Value != "" {
		if t.Kind != metadata.Series || !listsEpisodes(n.Episodes.Provider) {
			return Title{}, errors.New("add title: episodes can't come from there")
		}
		t.numberAt(n.Episodes)
	}
	if n.TrackNew != nil && t.Kind == metadata.Series {
		t.TrackNew = *n.TrackNew
	}
	err = s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		rf, err := rootFolderFor(ctx, tx, p)
		if err != nil {
			return err
		}
		t.RootFolderID = rf.ID
		// Locked, so that it doesn't go live before the title is in.
		if err := tx.NewSelect().Model(&rf).Column("staged").WherePK().For("SHARE").Scan(ctx); err != nil {
			return err
		}
		if t.Staged = rf.Staged; rf.Staged && !n.Existing {
			return &Staged{What: rf.Path}
		}
		if u := n.review; u != nil {
			res, err := tx.NewDelete().Model((*Unmatched)(nil)).Where("id=? AND updated_at=? AND kind=? AND path=? AND root_folder_id=? AND library=?", u.ID, u.UpdatedAt, UnmatchedFolder, p, rf.ID, n.Library).Exec(ctx)
			if err != nil {
				return err
			}
			if count, err := res.RowsAffected(); err != nil {
				return err
			} else if count != 1 {
				return refuse("the folder changed while matching. Refresh the list")
			}
		}
		var clash Title
		err = tx.NewSelect().Model(&clash).Where("item_id = ? OR path = ?", t.ItemID, t.Path).Limit(1).Scan(ctx)
		switch {
		case err == nil && clash.ItemID == t.ItemID:
			return refuse(fmt.Sprintf("%s is already in %s", clash.Name, libraryName(clash.Library)))
		case err == nil:
			return refuse(fmt.Sprintf("%s is already the folder of %s", p, clash.Name))
		case !db.IsNoRows(err):
			return err
		}
		_, err = tx.NewInsert().Model(&t).Returning("added_at, updated_at").Exec(ctx)
		if db.IsUniqueViolation(err) {
			// Added by someone else between the check and the insert.
			return refuse(fmt.Sprintf("%s or its folder was added to the library meanwhile", t.Name))
		}
		// Publish the folder wait together with the title. A worker can pick
		// it up immediately, even if adoption is interrupted before the scan.
		if err == nil && n.Existing && t.Kind == metadata.Series && entrySource(t.EpisodeSource().Provider) {
			_, err = tx.NewRaw("INSERT INTO late_episodes (title_id, track) VALUES (?, ?)", t.ID, waitingForFiles+string(n.Track)).Exec(ctx)
		}
		if err == nil && finish != nil {
			return finish(ctx, tx, t)
		}
		return err
	})
	if err != nil {
		return Title{}, err
	}
	return t, nil
}

// rootFolderFor finds the root folder a title folder sits in. The folder
// must be inside it, not the root folder itself.
func rootFolderFor(ctx context.Context, idb bun.IDB, p string) (RootFolder, error) {
	var rfs []RootFolder
	if err := idb.NewSelect().Model(&rfs).Scan(ctx); err != nil {
		return RootFolder{}, err
	}
	resolved, rerr := resolve(p)
	for _, rf := range rfs {
		if p == rf.Path {
			return RootFolder{}, refuse(fmt.Sprintf("%s is a root folder; a title needs a folder of its own inside it", p))
		}
		if within(p, rf.Path) {
			return rf, nil
		}
	}
	// Reached through a symlink: compare where both really are.
	if rerr == nil {
		for _, rf := range rfs {
			if r, err := filepath.EvalSymlinks(rf.Path); err == nil && within(resolved, r) && resolved != r {
				return rf, nil
			}
		}
	}
	if len(rfs) == 0 {
		return RootFolder{}, refuse("there are no root folders yet; add one in Settings › Files first")
	}
	return RootFolder{}, refuse(fmt.Sprintf("%s is outside every root folder; pick a folder inside one, or add a root folder in Settings › Files", p))
}

// Title returns the title with id.
func (s *Store) Title(ctx context.Context, id uuid.UUID) (Title, error) {
	var t Title
	err := s.db.NewSelect().Model(&t).Where("id = ?", id).Scan(ctx)
	if db.IsNoRows(err) {
		return Title{}, ErrNoTitle
	}
	return t, err
}

// TitleByItem returns the title for a metadata item.
func (s *Store) TitleByItem(ctx context.Context, item uuid.UUID) (Title, error) {
	var t Title
	err := s.db.NewSelect().Model(&t).Where("item_id = ?", item).Scan(ctx)
	if db.IsNoRows(err) {
		return Title{}, ErrNoTitle
	}
	return t, err
}

// TitleByPath returns the title whose folder is p.
func (s *Store) TitleByPath(ctx context.Context, p string) (Title, error) {
	var t Title
	err := s.db.NewSelect().Model(&t).Where("path = ?", filepath.Clean(p)).Scan(ctx)
	if db.IsNoRows(err) {
		return Title{}, ErrNoTitle
	}
	return t, err
}

// ErrNoTitle means there's no such title.
var ErrNoTitle = errors.New("no such title in the library")

// Titles lists a library's titles by sort name.
func (s *Store) Titles(ctx context.Context, lib metadata.Library) ([]Title, error) {
	var out []Title
	if err := s.db.NewSelect().Model(&out).Where("library = ?", lib).Order("sort_name", "year", "id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list titles: %w", err)
	}
	return out, nil
}

// SetTrackNew controls monitoring on subsequent series refreshes.
func (s *Store) SetTrackNew(ctx context.Context, id uuid.UUID, tracked bool) error {
	res, err := s.db.ExecContext(ctx, `WITH cleared AS (DELETE FROM requested_seasons WHERE title_id=?)
 UPDATE titles SET track_new=?,updated_at=now() WHERE id=? AND kind=?`, id, tracked, id, metadata.Series)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoTitle
	}
	return nil
}

// SetTracked sets a title's Tracked toggle.
func (s *Store) SetTracked(ctx context.Context, id uuid.UUID, tracked bool) error {
	res, err := s.db.NewUpdate().Model((*Title)(nil)).Set("tracked = ?, updated_at = now()", tracked).Where("id = ?", id).Exec(ctx)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoTitle
	}
	return nil
}

// TrackSelection changes only the selected title toggles. Roll back if any
// title has disappeared since the selection was made.
func (s *Store) TrackSelection(ctx context.Context, ids []uuid.UUID, tracked bool) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if len(ids) == 0 {
			return ErrNoTitle
		}
		res, err := tx.NewUpdate().Model((*Title)(nil)).Set("tracked = ?, updated_at = now()", tracked).Where("id IN (?)", bun.List(ids)).Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != int64(len(ids)) {
			return ErrNoTitle
		}
		return nil
	})
}

// DeleteTitle removes a title, its episodes and its file records. Files on
// disk aren't touched; the folder can be adopted again later.
func (s *Store) DeleteTitle(ctx context.Context, id uuid.UUID) error {
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		// A rename that begins now waits for this row, and then finds it gone.
		var renames []string
		if err := tx.NewRaw("SELECT state FROM rename_titles WHERE title_id = ? FOR UPDATE", id).Scan(ctx, &renames); err != nil {
			return err
		}
		if slices.Contains(renames, "moving") || slices.Contains(renames, "undoing") {
			return refuse("Curator is changing the names of its files; delete the title when that's done")
		}
		// Files first: an episode that a file still holds can't be deleted.
		if _, err := tx.NewDelete().Model((*MediaFile)(nil)).Where("title_id = ?", id).Exec(ctx); err != nil {
			return err
		}
		var t Title
		err := tx.NewDelete().Model(&t).Where("id = ?", id).Returning("root_folder_id, staged").Scan(ctx)
		if db.IsNoRows(err) {
			return ErrNoTitle
		}
		if err != nil || !t.Staged {
			return err
		}
		return SettleRoot(ctx, tx, t.RootFolderID)
	})
}

// FollowMerge is a metadata.MergeHook: when two metadata items turn out to
// be one title, the library title moves to the item that's kept. If both
// are already in the library, the merge stops with the reason.
func (s *Store) FollowMerge(ctx context.Context, tx bun.Tx, kind metadata.Kind, from, into uuid.UUID) error {
	if kind == metadata.Movie {
		if _, err := tx.NewUpdate().Model((*LinkedFilm)(nil)).Set("movie_item_id = ?, updated_at = now()", into).
			Where("movie_item_id = ?", from).Exec(ctx); err != nil {
			return err
		}
	}
	var ts []Title
	if err := tx.NewSelect().Model(&ts).Where("item_id IN (?)", bun.List([]uuid.UUID{from, into})).Order("added_at").Scan(ctx); err != nil {
		return err
	}
	switch len(ts) {
	case 0:
		return nil
	case 2:
		return &metadata.ConflictError{Kind: kind, Reason: fmt.Sprintf(
			"%s (%s) and %s (%s) in your library are the same title; delete one of them, then refresh the other",
			ts[0].Name, libraryName(ts[0].Library), ts[1].Name, libraryName(ts[1].Library))}
	}
	if ts[0].ItemID == into {
		return nil
	}
	_, err := tx.NewUpdate().Model((*Title)(nil)).Set("item_id = ?, updated_at = now()", into).Where("id = ?", ts[0].ID).Exec(ctx)
	return err
}

// SortName is the name titles sort by: case and accents folded, and a
// leading English article moved out of the way ("The Office" sorts as
// "office").
func SortName(name string) string {
	s := strings.ToLower(strings.TrimSpace(foldAccents(name)))
	for _, a := range []string{"the ", "a ", "an "} {
		if rest, ok := strings.CutPrefix(s, a); ok && rest != "" {
			return rest
		}
	}
	return s
}

// foldAccents drops combining marks: "Pokémon" → "Pokemon".
func foldAccents(s string) string {
	d := norm.NFD.String(s)
	var b strings.Builder
	b.Grow(len(d))
	for _, r := range d {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	return norm.NFC.String(b.String())
}

func kindPlural(k metadata.Kind) string {
	if k == metadata.Movie {
		return "movies"
	}
	return "series"
}

// Episode is one episode of a series.
type Episode struct {
	bun.BaseModel `bun:"table:episodes"`

	ID        uuid.UUID `bun:"id,pk,type:uuid"`
	TitleID   uuid.UUID `bun:"title_id,type:uuid"`
	Season    int       `bun:"season"`
	Number    int       `bun:"number"`
	Absolute  int       `bun:"absolute,nullzero"`
	SourceID  string    `bun:"source_id"`
	Name      string    `bun:"name"`
	Aired     time.Time `bun:"aired,nullzero"`
	Runtime   int       `bun:"runtime,nullzero"`
	Tracked   bool      `bun:"tracked"`
	Pending   bool      `bun:"pending"`
	Note      string    `bun:"note"`
	CreatedAt time.Time `bun:"created_at,nullzero,default:current_timestamp"`
	UpdatedAt time.Time `bun:"updated_at,nullzero,default:current_timestamp"`
}

// Code is the episode's SxxEyy code.
func (e Episode) Code() string { return fmt.Sprintf("S%02dE%02d", e.Season, e.Number) }

// Episodes lists a series' episodes in order.
func (s *Store) Episodes(ctx context.Context, title uuid.UUID) ([]Episode, error) {
	var out []Episode
	if err := s.db.NewSelect().Model(&out).Where("title_id = ?", title).Order("season", "number").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list episodes: %w", err)
	}
	return out, nil
}

// SetEpisodesTracked tracks or stops tracking episodes of one title. A
// linked film isn't tracked on the series; its movie is, so it's skipped.
func (s *Store) SetEpisodesTracked(ctx context.Context, title uuid.UUID, episodes []uuid.UUID, tracked bool) error {
	if len(episodes) == 0 {
		return nil
	}
	_, err := s.db.NewUpdate().Model((*Episode)(nil)).
		Set("tracked = ?, updated_at = now()", tracked).
		Where("title_id = ? AND id IN (?)", title, bun.List(episodes)).
		Where("NOT EXISTS (SELECT 1 FROM linked_films AS l WHERE l.episode_id = episode.id AND l.linked)").Exec(ctx)
	return err
}

// ImportMethod says how a file came to be in the library.
type ImportMethod string

const (
	ImportAdopted  ImportMethod = "adopted" // recorded where it was
	ImportHardlink ImportMethod = "hardlink"
	ImportMove     ImportMethod = "move"
	ImportCopy     ImportMethod = "copy"
)

// PresentFileCount counts recorded videos still present after a rescan,
// including those already known before the scan started.
func (s *Store) PresentFileCount(ctx context.Context, title uuid.UUID) (int, error) {
	n, err := s.db.NewSelect().Model((*MediaFile)(nil)).Where("title_id = ? AND missing_since IS NULL", title).Count(ctx)
	return int(n), err
}

// MediaFile is a video file of a title.
type MediaFile struct {
	bun.BaseModel `bun:"table:media_files"`

	ID           uuid.UUID       `bun:"id,pk,type:uuid"`
	TitleID      uuid.UUID       `bun:"title_id,type:uuid"`
	Path         string          `bun:"path"`
	Size         int64           `bun:"size"`
	ModifiedAt   time.Time       `bun:"modified_at"`
	ReleaseName  string          `bun:"release_name"`
	Parsed       json.RawMessage `bun:"parsed,type:jsonb"`
	ImportMethod ImportMethod    `bun:"import_method"`
	AddedAt      time.Time       `bun:"added_at,nullzero,default:current_timestamp"`
	MissingSince time.Time       `bun:"missing_since,nullzero"`
	ProbeNeeded  bool            `bun:"probe_needed"`
	Probe        json.RawMessage `bun:"probe,type:jsonb,nullzero"` // use Probed
	ProbeError   string          `bun:"probe_error"`
	ProbeAfter   time.Time       `bun:"probe_after,nullzero"`

	// Episodes the file holds; filled by Files.
	EpisodeIDs []uuid.UUID `bun:"-"`
}

// NewFile is what AddFile needs. The caller has checked the path with a
// Confiner; the store doesn't touch the disk.
type NewFile struct {
	TitleID     uuid.UUID
	Path        string
	Size        int64
	ModifiedAt  time.Time
	ReleaseName string
	Parsed      any // stored as JSON; nil for none
	Method      ImportMethod
	Episodes    []uuid.UUID
}

// AddFile records a file and the episodes it holds.
func (s *Store) AddFile(ctx context.Context, n NewFile) (MediaFile, error) {
	return s.ImportFile(ctx, n, nil, func(context.Context, bun.Tx) error { return nil })
}

// ImportFile records a file, drops the records of the title's files that it
// replaces, and does what else belongs to it, all in one transaction.
func (s *Store) ImportFile(ctx context.Context, n NewFile, replaces []uuid.UUID, also func(context.Context, bun.Tx) error) (MediaFile, error) {
	if !filepath.IsAbs(n.Path) || filepath.Clean(n.Path) != n.Path {
		return MediaFile{}, fmt.Errorf("add file: %q is not a clean absolute path", n.Path)
	}
	parsed := json.RawMessage("{}")
	if n.Parsed != nil {
		b, err := json.Marshal(n.Parsed)
		if err != nil {
			return MediaFile{}, fmt.Errorf("add file: %w", err)
		}
		parsed = b
	}
	f := MediaFile{
		ID: db.NewID(), TitleID: n.TitleID, Path: n.Path, Size: n.Size,
		ModifiedAt: n.ModifiedAt.UTC(), ReleaseName: n.ReleaseName, Parsed: parsed,
		ImportMethod: n.Method, ProbeNeeded: true, EpisodeIDs: n.Episodes,
	}
	err := s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if len(replaces) > 0 {
			if _, err := tx.ExecContext(ctx, "DELETE FROM media_files WHERE title_id = ? AND id IN (?)", f.TitleID, bun.List(replaces)); err != nil {
				return err
			}
		}
		var other MediaFile
		err := tx.NewSelect().Model(&other).Column("title_id").Where("path = ?", f.Path).Scan(ctx)
		if err == nil {
			return refuse(fmt.Sprintf("%s is already recorded as a file", f.Path))
		}
		if !db.IsNoRows(err) {
			return err
		}
		if _, err := tx.NewInsert().Model(&f).Returning("added_at").Exec(ctx); err != nil {
			return err
		}
		if err := linkEpisodes(ctx, tx, f.ID, f.TitleID, n.Episodes); err != nil {
			return err
		}
		return also(ctx, tx)
	})
	if err != nil {
		return MediaFile{}, err
	}
	return f, nil
}

func linkEpisodes(ctx context.Context, tx bun.Tx, file, title uuid.UUID, episodes []uuid.UUID) error {
	for _, e := range episodes {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO episode_files (file_id, episode_id, title_id) VALUES (?, ?, ?) ON CONFLICT DO NOTHING",
			file, e, title); err != nil {
			return fmt.Errorf("link file to episode: %w", err)
		}
	}
	return nil
}

// SetFileEpisodes replaces the episodes a file holds.
func (s *Store) SetFileEpisodes(ctx context.Context, file uuid.UUID, episodes []uuid.UUID) error {
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		var f MediaFile
		if err := tx.NewSelect().Model(&f).Column("id", "title_id").Where("id = ?", file).For("UPDATE").Scan(ctx); err != nil {
			if db.IsNoRows(err) {
				return refuse("that file is no longer recorded")
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM episode_files WHERE file_id = ?", file); err != nil {
			return err
		}
		return linkEpisodes(ctx, tx, f.ID, f.TitleID, episodes)
	})
}

// Files lists a title's files with the episodes each holds.
func (s *Store) Files(ctx context.Context, title uuid.UUID) ([]MediaFile, error) {
	var out []MediaFile
	if err := s.db.NewSelect().Model(&out).Where("title_id = ?", title).Order("path").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	var links []struct {
		FileID    uuid.UUID `bun:"file_id,type:uuid"`
		EpisodeID uuid.UUID `bun:"episode_id,type:uuid"`
	}
	err := s.db.NewSelect().Table("episode_files").Column("file_id", "episode_id").
		Join("JOIN episodes AS e ON e.id = episode_id").
		Where("episode_files.title_id = ?", title).Order("e.season", "e.number").Scan(ctx, &links)
	if err != nil {
		return nil, fmt.Errorf("list file episodes: %w", err)
	}
	idx := make(map[uuid.UUID]int, len(out))
	for i, f := range out {
		idx[f.ID] = i
	}
	for _, l := range links {
		if i, ok := idx[l.FileID]; ok {
			out[i].EpisodeIDs = append(out[i].EpisodeIDs, l.EpisodeID)
		}
	}
	return out, nil
}
