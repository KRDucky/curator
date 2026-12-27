package trash

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
)

const upstreamCommit = "https://api.github.com/repos/TRaSH-Guides/Guides/git/ref/heads/master"
const upstreamZIP = "https://codeload.github.com/TRaSH-Guides/Guides/zip/"

// Fetcher downloads a specific immutable revision, not a moving branch ZIP.
// The existing complete copy is reused when the upstream SHA has not changed.
// Incomplete copies are re-read even at the same revision so parser fixes
// can recover omitted items without waiting for an upstream commit.
// The optional client enables transport injection in tests.
type Fetcher struct {
	client    *http.Client
	userAgent string
}

func NewFetcher(userAgent string, client *http.Client) *Fetcher {
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	copy := *client
	originalRedirect := copy.CheckRedirect
	copy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || (req.URL.Host != "api.github.com" && req.URL.Host != "codeload.github.com") || len(via) >= 5 {
			return fmt.Errorf("unexpected guide redirect")
		}
		if originalRedirect != nil {
			return originalRedirect(req, via)
		}
		return nil
	}
	return &Fetcher{client: &copy, userAgent: userAgent}
}
func (f *Fetcher) get(ctx context.Context, url string) (*http.Response, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("User-Agent", f.userAgent)
	resp, e := f.client.Do(req)
	if e != nil {
		return nil, e
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("TRaSH download returned HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (f *Fetcher) Fetch(ctx context.Context, previous guide.Source) (guide.Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	resp, e := f.get(ctx, upstreamCommit)
	if e != nil {
		return guide.Snapshot{}, e
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	resp.Body.Close()
	if e != nil {
		return guide.Snapshot{}, e
	}
	if len(b) > 1<<20 {
		return guide.Snapshot{}, fmt.Errorf("oversized commit response")
	}
	var commit struct {
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	if e = json.Unmarshal(b, &commit); e != nil {
		return guide.Snapshot{}, e
	}
	if commit.Object.Type != "commit" || len(commit.Object.SHA) != 40 || strings.Trim(commit.Object.SHA, "0123456789abcdef") != "" {
		return guide.Snapshot{}, fmt.Errorf("invalid upstream commit SHA")
	}
	if previous.Guide == customformat.TRaSH && previous.Revision == commit.Object.SHA && previous.Snapshot != nil && len(previous.Snapshot.Problems) == 0 {
		return *previous.Snapshot, nil
	}
	resp, e = f.get(ctx, upstreamZIP+commit.Object.SHA)
	if e != nil {
		return guide.Snapshot{}, e
	}
	defer resp.Body.Close()
	if resp.ContentLength > MaxArchiveBytes {
		return guide.Snapshot{}, fmt.Errorf("TRaSH ZIP exceeds size limit")
	}
	tmp, e := os.CreateTemp("", "curator-trash-*.zip")
	if e != nil {
		return guide.Snapshot{}, e
	}
	defer func() { tmp.Close(); os.Remove(tmp.Name()) }()
	n, e := io.Copy(tmp, io.LimitReader(resp.Body, MaxArchiveBytes+1))
	if e != nil {
		return guide.Snapshot{}, e
	}
	if n > MaxArchiveBytes {
		return guide.Snapshot{}, fmt.Errorf("TRaSH ZIP exceeds size limit")
	}
	return ReadZIP(tmp, n, commit.Object.SHA)
}
