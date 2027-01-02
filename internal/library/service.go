package library

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/metadata"
	al "github.com/KRDucky/curator/internal/metadata/anilist"
	"github.com/KRDucky/curator/internal/naming"
	"github.com/KRDucky/curator/internal/probe"
)

// Metadata is what the library needs from *metadata.Service.
type Metadata interface {
	Get(ctx context.Context, kind metadata.Kind, id metadata.ID) (metadata.Item, metadata.Title, error)
	Episodes(ctx context.Context, id metadata.ID, ordering string) (seasons []metadata.Season, stale string, err error)
	Search(ctx context.Context, lib metadata.Library, query string, year int) (metadata.SearchOutcome, error)
}

// Service adds titles and keeps their episodes in step with the metadata.
type Service struct {
	store  *Store
	meta   Metadata
	items  Items
	anime  AnimeLists
	anidb  AniDB
	files  AniDBFiles
	now    func() time.Time
	log    *slog.Logger
	prober Prober
	format func(context.Context, metadata.Library) (string, error)
	assign func(ctx context.Context, title, profile uuid.UUID) error

	probing sync.Mutex // held while files are read

	airingLock sync.Mutex
	airings    func(context.Context, []string) (map[string][]al.Airing, error)
}

// ServiceConfig builds a Service.
type ServiceConfig struct {
	Airings  func(context.Context, []string) (map[string][]al.Airing, error)
	Store    *Store   // required
	Metadata Metadata // required
	// Items resolves film IDs for linked films; nil: specials aren't
	// linked to films automatically.
	Items Items
	// Anime gives the anime mapping lists; nil: they aren't used.
	Anime AnimeLists
	// AniDB gives episodes for AniList titles and names for folders no
	// provider's search finds; nil: it isn't used.
	AniDB AniDB
	// Files checks files at AniDB; nil: none are.
	Files AniDBFiles
	Now   func() time.Time
	Log   *slog.Logger
	// Prober reads files; nil: ffprobe does.
	Prober Prober
	// FolderFormat gives the naming format of a library's title folders;
	// nil: they have the default one.
	FolderFormat func(context.Context, metadata.Library) (string, error)
	// AssignProfile gives a title a quality profile of its own; nil: a folder
	// import can't.
	AssignProfile func(ctx context.Context, title, profile uuid.UUID) error
}

// NewService returns a Service.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Store == nil || cfg.Metadata == nil {
		return nil, errors.New("library: Store and Metadata are required")
	}
	s := &Service{store: cfg.Store, meta: cfg.Metadata, items: cfg.Items, anime: cfg.Anime, anidb: cfg.AniDB, files: cfg.Files, now: cfg.Now, log: cfg.Log, assign: cfg.AssignProfile}
	if s.now == nil {
		s.now = time.Now
	}
	s.airings = cfg.Airings
	if s.prober = cfg.Prober; s.prober == nil {
		s.prober = probe.Prober{}
	}
	if s.format = cfg.FolderFormat; s.format == nil {
		s.format = func(_ context.Context, lib metadata.Library) (string, error) {
			return naming.Presets(lib)[0].Folder, nil
		}
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	return s, nil
}

// Store returns the service's store.
func (s *Service) Store() *Store { return s.store }

// AddRequest is a title to add.
type AddRequest struct {
	Library metadata.Library
	ID      metadata.ID // the provider ID to add it by; becomes its metadata source
	// Folder is the title's folder. Empty: a folder named after the title
	// inside RootFolder.
	Folder     string
	RootFolder uuid.UUID
	Ordering   string // series only
	Track      TrackMode
	TrackNew   *bool
	// Choose lets Curator take the metadata from another provider of the same
	// title when that serves it better (source.go). It always does when ID's
	// provider can't list a series' episodes, unless the library takes those
	// from another provider: then the title keeps ID.
	Choose bool
	// same are IDs elsewhere that a folder's name and year fit just as well.
	same   []metadata.ID
	review *Unmatched
	// with is done in the transaction that adds the title.
	with func(context.Context, bun.Tx, Title) error
}

// Added is the outcome of Add.
type Added struct {
	Title    Title
	Episodes SyncResult
	// Notes are things worth showing: a stale metadata copy, IDs the
	// mappings disagreed on.
	Notes []string
}

// Add fetches a title's metadata, stores it in a library and, for a
// series, fills in its episodes.
func (s *Service) Add(ctx context.Context, r AddRequest) (Added, error) {
	var out Added
	if !validLibrary(r.Library) {
		return out, fmt.Errorf("unknown library %q", r.Library)
	}
	var episodes metadata.ID
	if r.Ordering == "" && r.Library.Kind() == metadata.Series && !listsEpisodes(r.ID.Provider) {
		// With a separate source for its episodes, the title can keep this one.
		item, m, err := s.meta.Get(ctx, metadata.Series, r.ID)
		if err != nil {
			return out, err // going on could move it to another provider
		}
		if episodes, _, err = s.preferredEpisodes(ctx, r.Library, item, r.ID, m); err != nil {
			return out, err
		}
	}
	if episodes.Value == "" && r.Ordering == "" && (r.Choose || r.Library.Kind() == metadata.Series && !listsEpisodes(r.ID.Provider)) {
		id, notes, err := s.chooseSource(ctx, r.Library, r.ID, r.same, metadata.ID{})
		if err != nil {
			return out, err
		}
		r.ID, out.Notes = id, notes
	}
	item, m, err := s.meta.Get(ctx, r.Library.Kind(), r.ID)
	if err != nil {
		return out, err
	}
	out.Notes = append(out.Notes, item.Notes...)
	folder := r.Folder
	if folder == "" {
		rfs, err := s.store.RootFolders(ctx)
		if err != nil {
			return out, err
		}
		var root string
		for _, rf := range rfs {
			if rf.ID == r.RootFolder {
				root = rf.Path
			}
		}
		if root == "" {
			return out, refuse("pick a root folder for the title")
		}
		if folder, err = s.newTitleFolder(ctx, root, r, item, m); err != nil {
			return out, err
		}
	}
	if episodes.Value == "" && r.Ordering == "" && r.Library.Kind() == metadata.Series {
		var notes []string
		if episodes, notes, err = s.preferredEpisodes(ctx, r.Library, item, r.ID, m); err != nil {
			return out, err
		}
		out.Notes = append(out.Notes, notes...)
	}
	t, err := s.store.addTitle(ctx, NewTitle{
		Library: r.Library, Item: item, Source: r.ID, Episodes: episodes, Ordering: r.Ordering,
		Name: m.Name, Year: m.Year, Path: folder, Track: r.Track, TrackNew: r.TrackNew, review: r.review,
		Existing: r.Folder != "",
	}, r.with)
	if err != nil {
		return out, err
	}
	out.Title = t
	if t.Kind == metadata.Series {
		mode := r.Track
		if mode == "" {
			mode = TrackAll
		}
		if entrySource(t.EpisodeSource().Provider) {
			if mode != TrackAll && mode != TrackNone {
				if err := s.store.trackLate(ctx, t.ID, mode); err != nil {
					return out, err
				}
			}
			if r.Folder != "" {
				// The files in it say how the episodes are numbered, so they're
				// read first (adopt, RescanTitle).
				return out, nil
			}
			n, note, err := s.syncAniListOrLater(ctx, t, true)
			if err != nil {
				return out, err
			}
			out.Episodes.Added = n
			out.Notes = append(out.Notes, note)
			return out, nil
		}
		if !listsEpisodes(t.EpisodeSource().Provider) {
			s.log.Warn("episode listing unavailable for new title", "title", t.Name, "provider", t.SourceProvider)
			out.Notes = append(out.Notes, t.SourceProvider.Name()+" does not provide an episode list. Open Episodes to check linked TVDB or TMDB listings.")
			return out, nil
		}
		res, notes, err := s.syncEpisodes(ctx, t, mode)
		out.Episodes, out.Notes = res, append(out.Notes, notes...)
		if err != nil {
			// The title is in; its episodes come with the next refresh.
			out.Notes = append(out.Notes, "Episodes couldn't be fetched yet: "+err.Error())
			s.log.Warn("episodes not fetched for new title", "title", t.Name, "error", err)
		}
	}
	return out, nil
}

// Refresh brings a title's name, year and (for a series) episodes up to
// date with its metadata source.
func (s *Service) Refresh(ctx context.Context, id uuid.UUID) (SyncResult, []string, error) {
	t, err := s.store.Title(ctx, id)
	if err != nil {
		return SyncResult{}, nil, err
	}
	_, m, err := s.details(ctx, t, t.Source())
	if err != nil {
		return SyncResult{}, nil, err
	}
	if err := s.store.UpdateTitleInfo(ctx, t, m); err != nil {
		return SyncResult{}, nil, err
	}
	if t.Kind != metadata.Series {
		var notes []string
		s.queueAutomaticNFO(ctx, t, &notes)
		return SyncResult{}, notes, nil
	}
	if entrySource(t.EpisodeSource().Provider) {
		n, note, err := s.syncAniList(ctx, t)
		return SyncResult{Added: n}, s.noteBetterSource(ctx, t, []string{note}), err
	}
	res, notes, err := s.syncEpisodes(ctx, t, "")
	notes = s.noteBetterSource(ctx, t, notes)
	if err == nil {
		s.queueAutomaticNFO(ctx, t, &notes)
	}
	return res, notes, err
}

func (s *Service) syncEpisodes(ctx context.Context, t Title, mode TrackMode) (SyncResult, []string, error) {
	seasons, stale, err := s.meta.Episodes(ctx, t.EpisodeSource(), t.Ordering)
	if err != nil {
		return SyncResult{}, nil, err
	}
	var notes []string
	if stale != "" {
		notes = append(notes, stale)
	}
	res, err := s.store.SyncEpisodes(ctx, t, seasons, mode, s.now())
	if err != nil {
		return res, notes, err
	}
	more, err := s.findFilms(ctx, t, seasons)
	return res, append(notes, more...), err
}

// newTitleFolder is where a title without a folder goes: what the library's
// format says. If that isn't there, but a folder with its plain name is and
// it's no other title's, it's that one. A title never gets a second folder.
func (s *Service) newTitleFolder(ctx context.Context, root string, r AddRequest, item metadata.Item, m metadata.Title) (string, error) {
	plain := filepath.Join(root, TitleFolder(m.Name, m.Year))
	format, err := s.format(ctx, r.Library)
	if err != nil {
		return "", err
	}
	t := naming.Title{Movie: r.Library.Kind() == metadata.Movie, Anime: r.Library.Anime(), Name: m.Name, Year: m.Year, Original: m.OriginalName, Source: r.ID.Provider, IDs: map[metadata.Provider]string{}}
	for _, id := range item.IDs {
		if t.IDs[id.Provider] == "" {
			t.IDs[id.Provider] = id.Value
		}
	}
	t.IDs[r.ID.Provider] = r.ID.Value
	if m.Collection != nil {
		t.Collection = m.Collection.Name
	}
	if len(m.Networks) > 0 {
		t.Network = m.Networks[0]
	}
	name, err := naming.FolderName(format, t, naming.Options{})
	if err != nil {
		s.log.Warn("the folder format can't name this title, so its folder has the plain name", "title", m.Name, "error", err)
		name = filepath.Base(plain)
	}
	folder := filepath.Join(root, name)
	if there, err := realFolder(folder); err != nil || there {
		return folder, err // AddTitle refuses it if it's another title's
	}
	_, err = s.store.TitleByPath(ctx, plain)
	if err == nil {
		return folder, nil
	}
	if !errors.Is(err, ErrNoTitle) {
		return "", err
	}
	if st, err := os.Lstat(plain); err == nil && !st.Mode().IsRegular() {
		there, err := realFolder(plain)
		if err != nil || there {
			return plain, err
		}
	}
	return folder, nil
}

// realFolder reports whether a folder is there. A file is refused, and so is
// a link: a scan doesn't go into it, and it may lead to another title's folder.
func realFolder(p string) (bool, error) {
	st, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	case st.Mode()&fs.ModeSymlink != 0:
		return false, refuse(fmt.Sprintf("%s is a link, and a title needs a real folder; put the folder itself there", p))
	case !st.IsDir():
		return false, refuse(fmt.Sprintf("%s is there already and isn't a folder", p))
	}
	return true, nil
}

// TitleFolder is a title's plain folder name, "Name (Year)", made safe
// for a file system: no path separators, control characters, or
// characters Windows shares can't hold, and never "." or "..".
func TitleFolder(name string, year int) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '/' || r == '\\':
			b.WriteRune('-')
		case r == ':':
			b.WriteString(" -")
		case strings.ContainsRune(`*?"<>|`, r):
		case unicode.IsControl(r) || r == utf8.RuneError:
		default:
			b.WriteRune(r)
		}
	}
	clean := strings.Join(strings.Fields(b.String()), " ")
	clean = strings.Trim(clean, " .")
	if clean == "" {
		clean = "Untitled"
	}
	if year > 0 {
		clean = fmt.Sprintf("%s (%d)", clean, year)
	}
	// File names are at most 255 bytes; cut on a rune boundary.
	for len(clean) > 255 {
		_, size := utf8.DecodeLastRuneInString(clean)
		clean = clean[:len(clean)-size]
	}
	return clean
}
