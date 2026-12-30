package downloadclient

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/secrets"
)

// ErrNotFound means there is no such client, or not any more.
var ErrNotFound = errors.New("no such download client")

// Client is a download client the user added.
type Client struct {
	bun.BaseModel `bun:"table:download_clients,alias:c"`

	ID       uuid.UUID `bun:"id,pk,type:uuid"`
	Kind     Kind      `bun:"kind"`
	Name     string    `bun:"name"`
	URL      string    `bun:"url"`
	Username string    `bun:"username"`
	Settings Settings  `bun:"settings,type:jsonb"`
	Paused   bool      `bun:"paused"`

	Failures   int        `bun:"failures"` // of one kind in a row
	FailKind   ErrorKind  `bun:"fail_kind"`
	FailReason string     `bun:"fail_reason"`
	RetryAt    *time.Time `bun:"retry_at"`
	CreatedAt  time.Time  `bun:"created_at"`
	UpdatedAt  time.Time  `bun:"updated_at"` // by the user
}

// Status is what a client is doing.
type Status string

const (
	Healthy    Status = "healthy"
	OnHold     Status = "paused"      // by the user: no new downloads
	BadLogin   Status = "bad_login"   // the user has to act
	BackingOff Status = "backing_off" // after failures
)

// Listed is a client with its state now.
type Listed struct {
	Client
	Status Status
	Reason string // why it gets no downloads, or what went wrong last
}

func (c Client) listed() Listed {
	l := Listed{Client: c, Status: Healthy, Reason: c.FailReason}
	switch {
	case c.Paused:
		l.Status, l.Reason = OnHold, "you paused it"
	case c.FailKind == LoginRefused:
		l.Status = BadLogin
	case c.Failures > 0:
		l.Status = BackingOff
	}
	return l
}

// wait is how long a client is left alone after failures. A refused sign-in
// waits longest: qBittorrent blocks an address after five of them in an hour.
func (c Client) wait() time.Duration {
	if c.FailKind == LoginRefused {
		return time.Hour
	}
	steps := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
	return steps[min(max(c.Failures, 1), len(steps))-1]
}

// Store keeps the clients.
type Store struct {
	db   *bun.DB
	keys *secrets.Store
	now  func() time.Time
	hold func(ctx context.Context, key string, wait bool, do func(context.Context) error) error // db.Hold
}

// NewStore returns a Store on d. Passwords go to keys.
func NewStore(d *db.DB, keys *secrets.Store) *Store {
	return &Store{db: d.Bun, keys: keys, now: time.Now, hold: d.Hold}
}

// List returns every client, those tried first at the front.
func (s *Store) List(ctx context.Context) ([]Listed, error) {
	var all []Client
	if err := s.db.NewSelect().Model(&all).Scan(ctx); err != nil {
		return nil, fmt.Errorf("list download clients: %w", err)
	}
	slices.SortFunc(all, func(a, b Client) int {
		return cmp.Or(cmp.Compare(a.Settings.Priority, b.Settings.Priority), a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID.String(), b.ID.String()))
	})
	out := make([]Listed, len(all))
	for i, c := range all {
		out[i] = c.listed()
	}
	return out, nil
}

// New is a client to add.
type New struct {
	Kind     Kind
	Name     string
	URL      string
	Username string
	Password string // or the API key; "" for none
	Settings Settings
}

// Create adds a client.
func (s *Store) Create(ctx context.Context, n New) (Client, error) {
	c := Client{ID: db.NewID(), Kind: n.Kind, CreatedAt: s.now(), UpdatedAt: s.now()}
	if n.Kind.Protocol() == "" {
		return Client{}, refuse("unknown download client %q", clean(string(n.Kind)))
	}
	if err := c.set(n.Name, n.URL, n.Username, n.Settings); err != nil {
		return Client{}, err
	}
	if err := checkPassword(n.Password); err != nil {
		return Client{}, err
	}
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().Model(&c).Exec(ctx); err != nil {
			return err
		}
		return setPassword(ctx, s.keys.With(tx), c.ID, n.Password)
	})
	if err != nil {
		return Client{}, fmt.Errorf("add download client: %w", err)
	}
	return c, nil
}

func (c *Client) set(name, address_, username string, settings Settings) error {
	var err error
	if c.Name = clean(name); c.Name == "" {
		return refuse("give the client a name")
	}
	if c.URL, err = address(address_); err != nil {
		return err
	}
	if c.Username = strings.TrimSpace(username); c.Username != clean(c.Username) {
		return refuse("the username is too long or has control characters")
	}
	c.Settings, err = settings.check(c.Kind)
	return err
}

func checkPassword(p string) error {
	if len(p) > secrets.MaxValueLength || strings.IndexFunc(p, unicode.IsControl) >= 0 || strings.TrimSpace(p) != p {
		return refuse("the password or API key is too long, has control characters, or starts or ends with a space")
	}
	return nil
}

func setPassword(ctx context.Context, keys *secrets.Store, id uuid.UUID, p string) error {
	if p == "" {
		return keys.Delete(ctx, secrets.DownloadClientKey(id))
	}
	return keys.Set(ctx, secrets.DownloadClientKey(id), p)
}

// Change is an edit of a client. All but the password is written as given.
type Change struct {
	Name, URL, Username string
	Password            *string // nil keeps it, "" removes it
	Settings            Settings
}

// Update applies the user's edit. The client is asked again at once.
func (s *Store) Update(ctx context.Context, id uuid.UUID, ch Change) error {
	return s.locked(ctx, id, func(tx bun.Tx, c *Client) error {
		was := c.URL
		if err := c.set(ch.Name, ch.URL, ch.Username, ch.Settings); err != nil {
			return err
		}
		c.clearFailure()
		c.UpdatedAt = s.now()
		keys := s.keys.With(tx)
		if ch.Password != nil {
			if err := checkPassword(*ch.Password); err != nil {
				return err
			}
			return setPassword(ctx, keys, id, *ch.Password)
		}
		if sameServer(was, c.URL) {
			return nil
		}
		if had, err := keys.Status(ctx, secrets.DownloadClientKey(id)); err != nil || had == secrets.NotSet {
			return err
		}
		return refuse("the URL is another server: enter the password again, so the saved one isn't sent there")
	})
}

func sameServer(a, b string) bool {
	x, err1 := url.Parse(a)
	y, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && x.Scheme == y.Scheme && strings.EqualFold(x.Host, y.Host)
}

// SetPaused stops or resumes giving a client new downloads. Those it has are
// still followed.
func (s *Store) SetPaused(ctx context.Context, id uuid.UUID, paused bool) error {
	return s.locked(ctx, id, func(_ bun.Tx, c *Client) error { c.Paused = paused; return nil })
}

// RetryNow ends the wait after failures.
func (s *Store) RetryNow(ctx context.Context, id uuid.UUID) error {
	return s.locked(ctx, id, func(_ bun.Tx, c *Client) error { c.clearFailure(); return nil })
}

// Delete removes a client's settings and password. What it's downloading goes on.
func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		res, err := tx.NewDelete().Model((*Client)(nil)).Where("id = ?", id).Exec(ctx)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrNotFound
		}
		return s.keys.With(tx).Delete(ctx, secrets.DownloadClientKey(id))
	})
}

// locked reads a client, lets change edit it and saves it, with nobody else
// changing it meanwhile.
func (s *Store) locked(ctx context.Context, id uuid.UUID, change func(bun.Tx, *Client) error) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var c Client
		if err := tx.NewSelect().Model(&c).Where("id = ?", id).For("UPDATE").Scan(ctx); err != nil {
			return notFound(err)
		}
		if err := change(tx, &c); err != nil {
			return err
		}
		_, err := tx.NewUpdate().Model(&c).WherePK().ExcludeColumn("created_at").Exec(ctx)
		return err
	})
}

func notFound(err error) error {
	if db.IsNoRows(err) {
		return ErrNotFound
	}
	return err
}

func (c *Client) clearFailure() { c.Failures, c.FailKind, c.FailReason, c.RetryAt = 0, "", "", nil }

// connection is how to reach a client, with its password.
func (s *Store) connection(ctx context.Context, id uuid.UUID) (Client, Connection, error) {
	var c Client
	if err := s.db.NewSelect().Model(&c).Where("id = ?", id).Scan(ctx); err != nil {
		return Client{}, Connection{}, notFound(err)
	}
	password, _, err := s.keys.Get(ctx, secrets.DownloadClientKey(id))
	if err != nil && !errors.Is(err, secrets.ErrNotSet) {
		return Client{}, Connection{}, fmt.Errorf("%s: %w", c.Name, err)
	}
	return c, Connection{Kind: c.Kind, Name: c.Name, URL: c.URL, Username: c.Username, Password: password}, nil
}

// record notes how a call to the client as it was in used went: nil is well.
func (s *Store) record(ctx context.Context, used Client, e *Error) error {
	if e == nil && used.Failures == 0 {
		return nil
	}
	err := s.locked(ctx, used.ID, func(_ bun.Tx, c *Client) error {
		switch {
		case !c.UpdatedAt.Equal(used.UpdatedAt):
			// The user changed it meanwhile: this says nothing about it now.
		case e == nil:
			c.clearFailure()
		default:
			if c.FailKind != e.Kind {
				c.Failures = 0
			}
			c.Failures++
			c.FailKind, c.FailReason = e.Kind, e.Reason
			at := s.now().Add(c.wait())
			c.RetryAt = &at
		}
		return nil
	})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
