package library

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
)

// Metadata is what the library needs from *metadata.Service.
type Metadata interface {
	Get(ctx context.Context, kind metadata.Kind, id metadata.ID) (metadata.Item, metadata.Title, error)
	Episodes(ctx context.Context, id metadata.ID, ordering string) (seasons []metadata.Season, stale string, err error)
	Search(ctx context.Context, lib metadata.Library, query string, year int) (metadata.SearchOutcome, error)
}

// Service adds titles and keeps their episodes in step with the metadata.
type Service struct {
	store *Store
	meta  Metadata
	items Items
	anime AnimeLists
	now   func() time.Time
	log   *slog.Logger
}

// ServiceConfig builds a Service.
type ServiceConfig struct {
	Store    *Store   // required
	Metadata Metadata // required
	// Items resolves film IDs for linked films; nil: specials aren't
	// linked to films automatically.
	Items Items
	// Anime gives the anime mapping lists; nil: they aren't used.
	Anime AnimeLists
	Now   func() time.Time
	Log   *slog.Logger
}

// NewService returns a Service.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Store == nil || cfg.Metadata == nil {
		return nil, errors.New("library: Store and Metadata are required")
	}
	s := &Service{store: cfg.Store, meta: cfg.Metadata, items: cfg.Items, anime: cfg.Anime, now: cfg.Now, log: cfg.Log}
	if s.now == nil {
		s.now = time.Now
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
	// provider can't list a series' episodes.
	Choose bool
	// same are IDs elsewhere that a folder's name and year fit just as well.
	same   []metadata.ID
	review *Unmatched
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
	if r.Ordering == "" && (r.Choose || r.Library.Kind() == metadata.Series && !listsEpisodes(r.ID.Provider)) {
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
		folder = filepath.Join(root, TitleFolder(m.Name, m.Year))
	}
	t, err := s.store.AddTitle(ctx, NewTitle{
		Library: r.Library, Item: item, Source: r.ID, Ordering: r.Ordering,
		Name: m.Name, Year: m.Year, Path: folder, Track: r.Track, TrackNew: r.TrackNew, review: r.review,
	})
	if err != nil {
		return out, err
	}
	out.Title = t
	if t.Kind == metadata.Series {
		mode := r.Track
		if mode == "" {
			mode = TrackAll
		}
		if !listsEpisodes(t.SourceProvider) {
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
	_, m, err := s.meta.Get(ctx, t.Kind, t.Source())
	if err != nil {
		return SyncResult{}, nil, err
	}
	if err := s.store.UpdateTitleInfo(ctx, t.ID, m); err != nil {
		return SyncResult{}, nil, err
	}
	if t.Kind != metadata.Series {
		var notes []string
		s.queueAutomaticNFO(ctx, t, &notes)
		return SyncResult{}, notes, nil
	}
	res, notes, err := s.syncEpisodes(ctx, t, "")
	notes = s.noteBetterSource(ctx, t, notes)
	if err == nil {
		s.queueAutomaticNFO(ctx, t, &notes)
	}
	return res, notes, err
}

func (s *Service) syncEpisodes(ctx context.Context, t Title, mode TrackMode) (SyncResult, []string, error) {
	seasons, stale, err := s.meta.Episodes(ctx, t.Source(), t.Ordering)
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

// TitleFolder is a title's default folder name, "Name (Year)", made safe
// for a file system: no path separators, control characters, or
// characters Windows shares can't hold, and never "." or "..". The naming
// engine (build step 7) replaces this with the library's format.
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
