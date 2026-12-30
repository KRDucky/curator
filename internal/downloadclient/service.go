package downloadclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

// Service talks to the user's clients.
type Service struct {
	store     *Store
	userAgent string
	log       *slog.Logger

	// A client is signed in to once, not at every call. Losing this costs a
	// sign-in, nothing more.
	mu   sync.Mutex
	open map[uuid.UUID]session
}

type session struct {
	api
	updated time.Time // the client's UpdatedAt it is good for
}

// NewService returns a Service on store that names itself userAgent.
func NewService(store *Store, userAgent string, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{store: store, userAgent: userAgent, log: log, open: map[uuid.UUID]session{}}
}

// Store is where the clients are kept.
func (s *Service) Store() *Store { return s.store }

// Report is what a test found.
type Report struct {
	Version    string
	Categories int
	// Missing are categories the user has to add in the client. Curator adds
	// them to qBittorrent itself.
	Missing []string
	Folder  string // where finished downloads go, as the client sees it; "" is unknown
	Took    time.Duration
}

// Test tries a connection, saved or not. It changes nothing.
func (s *Service) Test(ctx context.Context, c Connection, settings Settings) (Report, error) {
	a, err := connect(c, s.userAgent)
	if err != nil {
		return Report{}, err
	}
	start := time.Now()
	// The categories first: they need the password, a version may not.
	have, err := a.categories(ctx)
	if err != nil {
		return Report{}, err
	}
	r := Report{Categories: len(have)}
	if r.Version, err = a.version(ctx); err != nil {
		return Report{}, err
	}
	r.Took = time.Since(start)
	if c.Kind == SABnzbd {
		for _, l := range metadata.Libraries {
			want := settings.Categories[l]
			if want != "" && !containsFold(have, want) && !containsFold(r.Missing, want) {
				r.Missing = append(r.Missing, want)
			}
		}
	}
	if folder, err := a.folder(ctx); err == nil { // only for advice
		r.Folder = clean(folder)
	}
	return r, nil
}

// TestSaved tries a saved client and notes how it went.
func (s *Service) TestSaved(ctx context.Context, id uuid.UUID) (Report, error) {
	c, conn, err := s.store.connection(ctx, id)
	if err != nil {
		return Report{}, err
	}
	r, err := s.Test(ctx, conn, c.Settings)
	return r, s.note(ctx, c, err)
}

// Sent says which client got a release.
type Sent struct {
	Client uuid.UUID
	Name   string // the client's
	Added
	Skipped []string // clients tried or passed over before it, and why
}

// NoClient means that no client can take a release now.
type NoClient struct {
	Protocol profile.Protocol
	Reasons  []string // one for each client of the protocol
}

func (e *NoClient) Error() string {
	what := "Usenet"
	if e.Protocol == profile.Torrent {
		what = "torrent"
	}
	if len(e.Reasons) == 0 {
		return "there is no " + what + " client yet; add one in Settings › Download clients"
	}
	return "no " + what + " client can take it now: " + strings.Join(e.Reasons, "; ")
}

// sending is the key that is held while a client is sent a release: the look
// whether it's there and the sending have to be one step.
func sending(client uuid.UUID, r Release) string {
	sum := sha256.Sum256(append([]byte(r.Magnet+"\n"), r.Data...))
	return "curator send " + client.String() + " " + hex.EncodeToString(sum[:])
}

// Add gives a release to the first client of its protocol that is up. Once a
// client was sent the release no other one is, whatever it answers, so that
// nothing is downloaded twice.
func (s *Service) Add(ctx context.Context, lib metadata.Library, p profile.Protocol, r Release) (Sent, error) {
	if err := r.check(p); err != nil {
		return Sent{}, &Error{Client: "Curator", Kind: Rejected, Reason: err.Error()}
	}
	var out Sent
	skipped, err := s.first(ctx, lib, p, func(c Client, a api, category string) error {
		var added Added
		err := s.store.hold(ctx, sending(c.ID, r), true, func(ctx context.Context) (err error) {
			added, err = a.add(ctx, r, category, c.Settings.Import != Copy)
			return err
		})
		if err != nil {
			return s.note(ctx, c, err)
		}
		// It's on its way, whether or not that can be recorded.
		if err := s.note(ctx, c, nil); err != nil {
			s.log.Error("could not record that the download client is up", "client", c.Name, "error", err)
		}
		s.log.Info("release sent to download client", "client", c.Name, "release", clean(r.Name), "id", added.ID, "existed", added.Existed)
		out = Sent{Client: c.ID, Name: c.Name, Added: added}
		return nil
	})
	if err != nil {
		return Sent{}, err
	}
	out.Skipped = skipped
	return out, nil
}

// Ready checks that a client can take the library's releases now, before a
// release is fetched for it. *NoClient if there is none.
func (s *Service) Ready(ctx context.Context, lib metadata.Library, p profile.Protocol) error {
	_, err := s.first(ctx, lib, p, func(Client, api, string) error { return nil })
	return err
}

// first uses the first client of a protocol that is up and has the library's
// category. The next one's turn comes only if use failed before anything was
// sent. It returns the clients that were passed over, and why.
func (s *Service) first(ctx context.Context, lib metadata.Library, p profile.Protocol, use func(c Client, a api, category string) error) ([]string, error) {
	if !slices.Contains(metadata.Libraries, lib) {
		return nil, refuse("unknown library %q", clean(string(lib)))
	}
	all, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	var skipped []string
	for _, l := range all {
		if l.Kind.Protocol() != p {
			continue
		}
		// The list only gives the order: the user may have changed this one
		// while those before it were tried.
		c, a, err := s.session(ctx, l.ID)
		if c.Paused {
			skipped = append(skipped, c.Name+": "+c.listed().Reason)
			continue
		}
		if err == nil && len(c.Settings.Mappings) == 0 {
			skipped = append(skipped, c.Name+": add a download folder mapping before sending releases")
			continue
		}
		category := c.Settings.Categories[lib]
		if err == nil {
			err = s.note(ctx, c, a.ready(ctx, category))
		}
		var e *Error
		if errors.As(err, &e) {
			skipped = append(skipped, e.Error())
			continue
		}
		if errors.Is(err, ErrNotFound) { // deleted meanwhile
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := use(c, a, category); errors.As(err, &e) && e.before {
			skipped = append(skipped, e.Error())
			continue
		} else if err != nil {
			return nil, err
		}
		return skipped, nil
	}
	return nil, &NoClient{Protocol: p, Reasons: skipped}
}

// Items returns those of the downloads that the client has, by ID. One that
// is missing was removed there. A paused client answers too.
func (s *Service) Items(ctx context.Context, client uuid.UUID, ids []string) (map[string]Item, error) {
	c, a, err := s.session(ctx, client)
	if err != nil {
		return nil, err
	}
	items, err := a.items(ctx, ids)
	return items, s.note(ctx, c, err)
}

// Remove drops a download from its client, with the files if asked.
func (s *Service) Remove(ctx context.Context, client uuid.UUID, id string, files bool) error {
	c, a, err := s.session(ctx, client)
	if err != nil {
		return err
	}
	return s.note(ctx, c, a.remove(ctx, id, files))
}

// session returns a client to talk to, unless it's to be left alone after a
// failure: then an *Error says why.
func (s *Service) session(ctx context.Context, id uuid.UUID) (Client, api, error) {
	c, conn, err := s.store.connection(ctx, id)
	if err != nil {
		return Client{}, nil, err
	}
	if c.RetryAt != nil && c.RetryAt.After(s.store.now()) {
		return c, nil, &Error{Client: c.Name, Kind: c.FailKind, Reason: fmt.Sprintf("%s (Curator tries again at %s)", c.FailReason, c.RetryAt.UTC().Format("15:04 UTC"))}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if had, ok := s.open[id]; ok && had.updated.Equal(c.UpdatedAt) {
		return c, had.api, nil
	}
	a, err := connect(conn, s.userAgent)
	if err != nil {
		return c, nil, err
	}
	s.open[id] = session{api: a, updated: c.UpdatedAt}
	return c, a, nil
}

// note records how a call went and returns err. What is wrong with a release
// says nothing about the client.
func (s *Service) note(ctx context.Context, c Client, err error) error {
	var e *Error
	if err != nil && !errors.As(err, &e) {
		return err // Curator was stopped, or its database failed
	}
	if e != nil && (e.Kind == Rejected || e.Kind == Unclear) {
		e = nil
	}
	if e != nil {
		s.log.Warn("download client failed", "client", c.Name, "kind", string(e.Kind), "reason", e.Reason)
	}
	if rerr := s.store.record(ctx, c, e); rerr != nil {
		if e != nil {
			return rerr // or the next client would be tried without a record of this one
		}
		return errors.Join(err, rerr)
	}
	return err
}

func containsFold(all []string, s string) bool {
	for _, x := range all {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}
