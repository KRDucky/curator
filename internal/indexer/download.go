package indexer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/profile"
)

const maxFile = 64 << 20 // an NZB of a large season pack is tens of MiB

// File is what a release's download link leads to: an NZB or a torrent file,
// or a magnet link. Nobody has looked inside yet.
type File struct {
	Data   []byte
	Magnet string
}

// Download fetches what a Result's DownloadURL leads to. The link may hold a
// key, so it's fetched here and never handed to a download client.
func (c *Client) Download(ctx context.Context, f Feed, link string) (File, error) {
	got, err := c.download(ctx, f, link)
	return got, hideLink(link, f.hide(err))
}

func (c *Client) download(ctx context.Context, f Feed, link string) (File, error) {
	torrent := f.Protocol == profile.Torrent
	if !usableLink(link, torrent) {
		return File{}, f.fail(Refused, "the release's download link can't be used")
	}
	if isMagnet(link) {
		return File{Magnet: link}, nil
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return File{}, f.fail(Refused, "the release's download link can't be used")
	}
	if c.userAgent != "" {
		r.Header.Set("User-Agent", c.userAgent)
	}
	client := *c.http
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if torrent && isMagnet(r.URL.String()) {
			return http.ErrUseLastResponse
		}
		return c.http.CheckRedirect(r, via)
	}
	resp, err := client.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return File{}, ctx.Err()
		}
		return File{}, f.fail(Unavailable, "%s", networkReason(r.URL.Host, err))
	}
	defer resp.Body.Close()
	if to := resp.Header.Get("Location"); resp.StatusCode/100 == 3 && torrent && isMagnet(to) {
		if !usableLink(to, true) {
			return File{}, f.fail(Refused, "the release's magnet link has no torrent hash Curator can read")
		}
		return File{Magnet: to}, nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, c.maxFile+1))
	switch {
	case ctx.Err() != nil:
		return File{}, ctx.Err()
	case err != nil:
		return File{}, f.fail(Unavailable, "the download was cut off")
	case int64(len(b)) > c.maxFile:
		return File{}, f.fail(Refused, "the release's file is larger than %d MiB", c.maxFile>>20)
	}
	var said *Error
	switch s := resp.StatusCode; {
	case errors.As(f.feedError(b), &said):
	case s == http.StatusNotFound || s == http.StatusGone:
		said = f.fail(Refused, "the indexer no longer has this release (HTTP %d)", s)
	case s == http.StatusTooManyRequests || s >= 500:
		said = f.statusError(s)
	case s < 200 || s >= 300:
		// The API key works, or the release wouldn't have been found.
		said = f.fail(Refused, "the indexer didn't give the release's file (HTTP %d)", s)
	case len(b) == 0:
		said = f.fail(Refused, "the indexer sent an empty file")
	default:
		return File{Data: b}, nil
	}
	said.RetryAfter = retryAfter(resp.Header.Get("Retry-After"), time.Now())
	return File{}, said
}

func isMagnet(s string) bool { return len(s) >= 7 && strings.EqualFold(s[:7], "magnet:") }

// hideLink takes what may be a key in the link out of an error.
func hideLink(link string, err error) error {
	var e *Error
	u, bad := url.Parse(link)
	if !errors.As(err, &e) || bad != nil {
		return err
	}
	parts := strings.Split(u.Path, "/")
	for _, vs := range u.Query() {
		parts = append(parts, vs...)
	}
	for _, p := range parts {
		if len(p) >= 8 {
			e.Reason = strings.ReplaceAll(e.Reason, p, "•••")
		}
	}
	return err
}

// Download fetches a release's file from its indexer and counts it. It returns
// a *NotNow without asking when no download is allowed, and an *Error when it
// fails.
func (s *Service) Download(ctx context.Context, id uuid.UUID, link string) (File, error) {
	f, err := s.store.Feed(ctx, id)
	if err != nil {
		return File{}, err
	}
	if err := s.store.TakeGrab(ctx, id); err != nil {
		return File{}, err
	}
	got, err := s.client.Download(ctx, f, link)
	var e *Error
	if !errors.As(err, &e) {
		return got, err
	}
	s.log.Info("release download failed", "indexer", f.Name, "kind", e.Kind, "reason", e.Reason)
	if e.Kind == LimitReached {
		return File{}, errors.Join(err, s.store.noGrabs(ctx, id, e.RetryAfter))
	}
	return File{}, errors.Join(err, s.store.failed(ctx, id, e))
}

// noGrabs keeps to what the indexer said: no downloads for a while. It may
// still be searched.
func (s *Store) noGrabs(ctx context.Context, id uuid.UUID, wait time.Duration) error {
	return s.locked(ctx, id, func(_ bun.Tx, ix *Indexer) error {
		if wait <= 0 {
			wait = limitWait
		}
		at := s.now().Add(wait)
		ix.GrabsAt = &at
		return nil
	})
}
