package anidb

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

const (
	maxAnime  = 16 << 20
	maxTitles = 64 << 20

	// How long an answer is fresh, and how long it may still be shown.
	airingFor = 7 * day
	endedFor  = 30 * day
	keepFor   = 365 * day
)

func anidbID(aid int) metadata.ID {
	return metadata.ID{Provider: metadata.AniDB, Value: strconv.Itoa(aid)}
}

func cacheKey(aid int) metadata.CacheKey {
	return metadata.CacheKey{Provider: string(metadata.AniDB), Resource: "anime", Key: strconv.Itoa(aid)}
}

// ask sends one request and stores the answer.
func (s *Service) ask(ctx context.Context, r *request) error {
	aid := r.aid
	if aid == titleListID {
		body, err := s.get(ctx, s.list, maxTitles)
		if err != nil {
			return err
		}
		return s.storeTitles(ctx, body)
	}
	q := url.Values{"request": {"anime"}, "client": {r.client}, "clientver": {strconv.Itoa(r.version)}, "protover": {"1"}, "aid": {strconv.Itoa(aid)}}
	body, err := s.get(ctx, s.api+"?"+q.Encode(), maxAnime)
	if err != nil {
		return err
	}
	t, err := parseAnime(body, aid, s.now())
	if err != nil {
		return err
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	fresh := airingFor
	if t.Status == metadata.StatusEnded {
		fresh = endedFor
	}
	return s.store.CachePut(ctx, cacheKey(aid), raw, "", s.now(), fresh, keepFor)
}

// errorRe finds AniDB's error document, which comes with status 200.
var errorRe = regexp.MustCompile(`(?is)^\s*(?:<\?xml[^>]*\?>\s*)?<error\b[^>]*>(.*?)</error>`)

// get reads a whole answer, unpacked, and turns AniDB's own errors into Go's.
func (s *Service) get(ctx context.Context, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "gzip")
	if s.agent != "" {
		req.Header.Set("User-Agent", s.agent)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var ue *url.Error // leaves out the address, which has the client name
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("couldn't reach AniDB: %w", err)
	}
	defer resp.Body.Close()
	body, readErr := unpack(resp.Body, limit)
	// A ban counts whatever the status, even if the rest is broken or Curator
	// stopped while reading it.
	if m := errorRe.FindSubmatch(body); m != nil {
		text := strings.Join(strings.Fields(string(m[1])), " ")
		switch low := strings.ToLower(text); {
		case strings.Contains(low, "banned"):
			return nil, errBanned
		case strings.Contains(low, "anime not found"):
			return nil, errMissing
		}
		return nil, fmt.Errorf("AniDB answered with an error: %q", cut(text, 200))
	}
	if len(body) < 2048 && !bytes.Contains(body, []byte("<anime")) && bytes.Contains(bytes.ToLower(body), []byte("banned")) {
		return nil, errBanned
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("AniDB answered with status %d", resp.StatusCode)
	}
	if readErr != nil {
		return nil, fmt.Errorf("AniDB's answer is broken: %w", readErr)
	}
	return body, nil
}

// unpack reads r, unzipping it if it's gzip whatever its headers say. On an
// error it returns what it could read.
func unpack(r io.Reader, limit int64) ([]byte, error) {
	br := bufio.NewReader(r)
	var in io.Reader = br
	if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		z, err := gzip.NewReader(br)
		if err != nil {
			return nil, err
		}
		in = z
	}
	b, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err == nil && int64(len(b)) > limit {
		return nil, fmt.Errorf("it's larger than %d MB", limit>>20)
	}
	return b, err
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Anime returns the stored details of an anime, or metadata.ErrNotCached. It
// never contacts AniDB.
func (s *Service) Anime(ctx context.Context, id metadata.ID) (metadata.Title, error) {
	t, _, err := s.stored(ctx, id)
	return t, err
}

func (s *Service) stored(ctx context.Context, id metadata.ID) (metadata.Title, metadata.Cached, error) {
	aid, err := parseID(id)
	if err != nil {
		return metadata.Title{}, metadata.Cached{}, err
	}
	c, err := s.store.CacheGet(ctx, cacheKey(aid), s.now())
	if err != nil {
		return metadata.Title{}, metadata.Cached{}, err
	}
	var t metadata.Title
	if err := json.Unmarshal(c.Payload, &t); err != nil {
		return metadata.Title{}, metadata.Cached{}, fmt.Errorf("stored AniDB anime %d: %w", aid, err)
	}
	return t, c, nil
}

func parseID(id metadata.ID) (int, error) {
	n, err := strconv.Atoi(id.Value)
	if id.Provider != metadata.AniDB || err != nil || n < 1 || n > 1<<31-1 {
		return 0, fmt.Errorf("%s isn't an AniDB anime ID", id)
	}
	return n, nil
}

// Want queues anime whose details are missing or due; p says how urgently.
// With refresh they're queued even when they're fresh; the 24 hours between
// two requests for one anime still hold. While AniDB can't be asked nothing is
// queued, and that's no error: Unavailable says why.
func (s *Service) Want(ctx context.Context, ids []metadata.ID, p Priority, refresh bool) error {
	if why, err := s.Unavailable(ctx); err != nil || why != "" {
		return err
	}
	for _, id := range ids {
		aid, err := parseID(id)
		if err != nil {
			return err
		}
		_, c, err := s.stored(ctx, id)
		if err != nil && !errors.Is(err, metadata.ErrNotCached) {
			return err
		}
		if err == nil && !c.Stale(s.now()) && !refresh {
			continue
		}
		if err := s.enqueue(ctx, aid, p); err != nil {
			return err
		}
	}
	return nil
}

func date(s string) (t time.Time, whole bool) {
	if strings.TrimSpace(s) == "1970-01-01" { // what AniDB sends for an unknown date
		return time.Time{}, false
	}
	for _, l := range []string{"2006-01-02", "2006-01", "2006"} {
		if t, err := time.Parse(l, strings.TrimSpace(s)); err == nil {
			return t, l == "2006-01-02"
		}
	}
	return time.Time{}, false
}

// over is when a date AniDB gives has passed: the end of that day, or of the
// month or year if that's all it says. Zero: no date.
func over(s string) time.Time {
	t, whole := date(s)
	switch {
	case t.IsZero():
		return t
	case whole:
		return t.AddDate(0, 0, 1)
	case len(strings.TrimSpace(s)) == len("2006"):
		return t.AddDate(1, 0, 0)
	}
	return t.AddDate(0, 1, 0)
}
