package indexer

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/secrets"
)

// SourceKind is an indexer manager Curator lists indexers from.
type SourceKind string

const (
	Jackett   SourceKind = "jackett"
	NZBHydra2 SourceKind = "nzbhydra2"
)

// Name is what the manager is called.
func (k SourceKind) Name() string {
	if k == Jackett {
		return "Jackett"
	}
	return "NZBHydra2"
}

const defaultEvery = 6 * time.Hour

// Source is one indexer manager.
type Source struct {
	bun.BaseModel `bun:"table:indexer_sources,alias:s"`

	ID           uuid.UUID  `bun:"id,pk,type:uuid"`
	Kind         SourceKind `bun:"kind"`
	URL          string     `bun:"url"` // of the manager itself, no slash at the end
	EveryMinutes int        `bun:"every_minutes"`
	CheckedAt    *time.Time `bun:"checked_at"`
	CheckError   string     `bun:"check_error"` // of the last check; "" when it worked
	CreatedAt    time.Time  `bun:"created_at"`
}

// NewSource is an indexer manager the user adds.
type NewSource struct {
	Kind  SourceKind
	URL   string
	Key   string
	Every time.Duration // between checks; 0 is six hours
}

// CreateSource adds an indexer manager. Its indexers come with the first sync.
func (s *Store) CreateSource(ctx context.Context, n NewSource) (Source, error) {
	if n.Kind != Jackett && n.Kind != NZBHydra2 {
		return Source{}, fmt.Errorf("unknown indexer manager %q", n.Kind)
	}
	u, err := endpoint(n.URL)
	if err != nil {
		return Source{}, err
	}
	if strings.Contains(u, "?") {
		return Source{}, fmt.Errorf("enter only the address of %s itself, without a ? and what follows", n.Kind.Name())
	}
	if n.Every == 0 {
		n.Every = defaultEvery
	}
	if n.Every < time.Hour || n.Every > 7*24*time.Hour {
		return Source{}, errors.New("check for changes between every hour and every week")
	}
	src := Source{ID: db.NewID(), Kind: n.Kind, URL: strings.TrimRight(u, "/"), EveryMinutes: int(n.Every / time.Minute), CreatedAt: s.now()}
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().Model(&src).Exec(ctx); err != nil {
			return err
		}
		if n.Key == "" {
			return nil
		}
		return s.keys.With(tx).Set(ctx, secrets.IndexerSourceKey(src.ID), n.Key)
	})
	if db.IsUniqueViolation(err) {
		return Source{}, errors.New("there is an indexer manager with this URL already")
	}
	if err != nil {
		return Source{}, fmt.Errorf("add indexer manager: %w", err)
	}
	return src, nil
}

// SetSourceKey replaces a manager's API key.
func (s *Store) SetSourceKey(ctx context.Context, id uuid.UUID, key string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var src Source
		if err := tx.NewSelect().Model(&src).Where("id = ?", id).For("UPDATE").Scan(ctx); err != nil {
			return notFound(err)
		}
		if err := setKey(ctx, s.keys.With(tx), secrets.IndexerSourceKey(id), &key); err != nil {
			return err
		}
		// Its indexers use the key too, and are tried again with the new one.
		_, err := tx.ExecContext(ctx, `UPDATE indexers SET failures = 0, fail_kind = '', fail_reason = '', retry_at = NULL
			WHERE source_id = ? AND fail_kind = ?`, id, KeyRefused)
		return err
	})
}

// DeleteSource removes a manager with its indexers and key.
func (s *Store) DeleteSource(ctx context.Context, id uuid.UUID) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		res, err := tx.NewDelete().Model((*Source)(nil)).Where("id = ?", id).Exec(ctx)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return cmpErr(err, ErrNotFound)
		}
		return s.keys.With(tx).Delete(ctx, secrets.IndexerSourceKey(id))
	})
}

func cmpErr(err, other error) error {
	if err != nil {
		return err
	}
	return other
}

// Sources lists the indexer managers.
func (s *Store) Sources(ctx context.Context) ([]Source, error) {
	var out []Source
	if err := s.db.NewSelect().Model(&out).Order("id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list indexer managers: %w", err)
	}
	return out, nil
}

func (s *Store) dueSources(ctx context.Context) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := s.db.NewSelect().Model((*Source)(nil)).Column("id").
		Where("checked_at IS NULL OR checked_at + every_minutes * interval '1 minute' <= ?", s.now()).Order("id").Scan(ctx, &ids)
	return ids, err
}

// SyncResult counts what a sync changed.
type SyncResult struct {
	Added, Gone, Back int
	Total             int // the manager lists now
}

// Sync brings the indexers of a manager up to date. New ones are added, ones
// it doesn't list any more stop being used but keep the user's settings for
// when they come back. A failed check changes no indexer.
func (s *Service) Sync(ctx context.Context, id uuid.UUID) (SyncResult, error) {
	var src Source
	if err := s.store.db.NewSelect().Model(&src).Where("id = ?", id).Scan(ctx); err != nil {
		return SyncResult{}, notFound(err)
	}
	key, _, err := s.store.keys.Get(ctx, secrets.IndexerSourceKey(id))
	if err != nil && !errors.Is(err, secrets.ErrNotSet) {
		return SyncResult{}, err
	}
	var found []Indexer
	if src.Kind == Jackett {
		found, err = s.client.jackett(ctx, src.URL, key)
	} else {
		found, err = s.client.hydra(ctx, src.URL, key)
	}
	if ctx.Err() != nil {
		return SyncResult{}, ctx.Err()
	}
	if err != nil {
		_, saveErr := s.store.db.ExecContext(ctx, "UPDATE indexer_sources SET checked_at = ?, check_error = ? WHERE id = ?", s.store.now(), err.Error(), id)
		return SyncResult{}, errors.Join(err, saveErr)
	}
	return s.store.applySync(ctx, id, found)
}

func (s *Store) applySync(ctx context.Context, source uuid.UUID, found []Indexer) (SyncResult, error) {
	r := SyncResult{Total: len(found)}
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		now := s.now()
		res, err := tx.ExecContext(ctx, "UPDATE indexer_sources SET checked_at = ?, check_error = '' WHERE id = ?", now, source)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return cmpErr(err, ErrNotFound)
		}
		var have []Indexer
		if err := tx.NewSelect().Model(&have).Where("source_id = ?", source).Order("id").For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		for _, f := range found {
			i := slices.IndexFunc(have, func(h Indexer) bool { return h.RemoteID == f.RemoteID })
			if i < 0 {
				f.ID, f.SourceID, f.CreatedAt, f.UpdatedAt = db.NewID(), &source, now, now
				if _, err := tx.NewInsert().Model(&f).Exec(ctx); err != nil {
					return err
				}
				r.Added++
				continue
			}
			h := &have[i]
			if h.GoneSince != nil {
				r.Back++
			}
			h.Name, h.Protocol, h.URL, h.Site, h.Caps, h.GoneSince, h.UpdatedAt = f.Name, f.Protocol, f.URL, f.Site, f.Caps, nil, now
			if _, err := tx.NewUpdate().Model(h).WherePK().Column("name", "protocol", "url", "site", "caps", "gone_since", "updated_at").Exec(ctx); err != nil {
				return err
			}
		}
		for _, h := range have {
			if h.GoneSince != nil || slices.ContainsFunc(found, func(f Indexer) bool { return f.RemoteID == h.RemoteID }) {
				continue
			}
			if _, err := tx.ExecContext(ctx, "UPDATE indexers SET gone_since = ?, updated_at = ? WHERE id = ?", now, now, h.ID); err != nil {
				return err
			}
			r.Gone++
		}
		return nil
	})
	if err != nil {
		return SyncResult{}, fmt.Errorf("save synced indexers: %w", err)
	}
	return r, nil
}

var jackettID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)

// jackett lists the indexers set up in Jackett.
func (c *Client) jackett(ctx context.Context, base, key string) ([]Indexer, error) {
	f := Feed{Name: Jackett.Name(), URL: base + "/api/v2.0/indexers/all/results/torznab/api", Key: key}
	b, err := c.get(ctx, f, url.Values{"t": {"indexers"}, "configured": {"true"}})
	if err != nil {
		return nil, err
	}
	if err := f.feedError(b); err != nil {
		return nil, f.hide(err)
	}
	var x struct {
		XMLName  xml.Name `xml:"indexers"`
		Indexers []struct {
			ID    string   `xml:"id,attr"`
			Title string   `xml:"title"`
			Link  string   `xml:"link"`
			Caps  *xmlCaps `xml:"caps"`
		} `xml:"indexer"`
	}
	if err := decode(b, &x); err != nil {
		return nil, f.notAFeed(b)
	}
	var out []Indexer
	for _, i := range x.Indexers {
		if !jackettID.MatchString(i.ID) || slices.ContainsFunc(out, func(o Indexer) bool { return o.RemoteID == i.ID }) {
			return nil, f.fail(BadAnswer, "the list of indexers has an ID Curator can't use, or one twice")
		}
		ix := Indexer{RemoteID: i.ID, Name: clean(i.Title), Protocol: profile.Torrent, URL: base + "/api/v2.0/indexers/" + i.ID + "/results/torznab/api", Settings: DefaultSettings()}
		if ix.Name == "" {
			ix.Name = i.ID
		}
		if u, err := url.Parse(strings.TrimSpace(i.Link)); err == nil {
			ix.Site = strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		}
		if i.Caps != nil {
			caps := i.Caps.caps()
			ix.Caps, ix.Settings.Libraries = &caps, caps.libraries()
		}
		out = append(out, ix)
	}
	return out, nil
}

// hydra gives NZBHydra2's two feeds: it searches its own indexers in one go.
func (c *Client) hydra(ctx context.Context, base, key string) ([]Indexer, error) {
	out := []Indexer{
		{RemoteID: "newznab", Name: "NZBHydra2 usenet", Protocol: profile.Usenet, URL: base + "/api"},
		{RemoteID: "torznab", Name: "NZBHydra2 torrents", Protocol: profile.Torrent, URL: base + "/torznab/api"},
	}
	for i := range out {
		caps, err := c.Caps(ctx, Feed{Name: NZBHydra2.Name(), Protocol: out[i].Protocol, URL: out[i].URL, Key: key})
		if err != nil {
			return nil, err
		}
		out[i].Caps, out[i].Settings = &caps, DefaultSettings()
		out[i].Settings.Libraries = caps.libraries()
	}
	return out, nil
}

// Newznab's categories: movies from 2000, TV from 5000, and anime in TV.
const (
	catMovies = 2000
	catTV     = 5000
	catAnime  = 5070
)

// libraries are those an indexer's categories have something for. All, when
// that can't be told: the user can narrow it.
func (c Caps) libraries() []metadata.Library {
	has := map[metadata.Library]bool{}
	for _, cat := range c.Categories {
		switch {
		case cat.ID == catAnime:
			has[metadata.LibraryAnime], has[metadata.LibraryAnimeMovies] = true, true
		case cat.ID > catTV && cat.ID < catTV+1000:
			has[metadata.LibraryTV], has[metadata.LibraryAnime] = true, true
		case cat.ID >= catMovies && cat.ID < catMovies+1000:
			has[metadata.LibraryMovies], has[metadata.LibraryAnimeMovies] = true, true
		}
	}
	// The head category alone says TV when nothing below it does.
	if !has[metadata.LibraryAnime] && slices.ContainsFunc(c.Categories, func(x Category) bool { return x.ID == catTV }) {
		has[metadata.LibraryTV], has[metadata.LibraryAnime] = true, true
	}
	var out []metadata.Library
	for _, l := range metadata.Libraries {
		if has[l] || len(has) == 0 {
			out = append(out, l)
		}
	}
	return out
}

// JobSync checks the indexer managers that are due, every hour.
const JobSync = "indexer.sync"

// usageKept is longer than any limit looks back.
const usageKept = 48 * time.Hour

func (s *Service) syncDue(ctx context.Context) error {
	if _, err := s.store.db.ExecContext(ctx, "DELETE FROM indexer_usage WHERE hour < ?", s.store.now().Add(-usageKept)); err != nil {
		return fmt.Errorf("clean up indexer usage: %w", err)
	}
	ids, err := s.store.dueSources(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		r, err := s.Sync(ctx, id)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// It's on the source for the user, and is tried again when due.
			s.log.Warn("indexer manager not synced", "source", id, "error", err)
			continue
		}
		s.log.Info("indexer manager synced", "source", id, "listed", r.Total, "added", r.Added, "gone", r.Gone, "back", r.Back)
	}
	return nil
}

// RegisterJobs registers the sync with r.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	r.Register(JobSync, func(ctx context.Context, job *jobs.Job) error {
		// The next run comes first, so that a failing one doesn't end them.
		if err := jobs.ScheduleNext(ctx, s.store.db, job, time.Now().Add(55*time.Minute+time.Duration(rand.IntN(10))*time.Minute)); err != nil {
			return err
		}
		return s.syncDue(ctx)
	})
}

// ScheduleJobs queues the sync, unless it is already.
func (s *Service) ScheduleJobs(ctx context.Context) error {
	return jobs.EnsureScheduled(ctx, s.store.db, JobSync, time.Now())
}
