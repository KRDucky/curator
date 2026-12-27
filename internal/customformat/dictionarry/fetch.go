package dictionarry

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/jobs"
)

const (
	databaseRef = "https://api.github.com/repos/Dictionarry-Hub/database/git/ref/heads/v2"
	databaseZIP = "https://codeload.github.com/Dictionarry-Hub/database/zip/"
	schemaZIP   = "https://codeload.github.com/Dictionarry-Hub/schema/zip/"
	// PCD manifests declare the schema version. Only an explicitly supported,
	// tested version resolves to a pinned immutable commit, never a moving tag.
	// Bump when decoding semantics change so an unchanged SHA is reread.
	readerVersion      = 1
	schemaVersion      = "1.1.0"
	schemaCommit       = "e1c2bd73d7003f254ad135eeefbbed7b47f095b1"
	schemaDependency   = "https://github.com/Dictionarry-Hub/schema"
	maxArchive         = 32 << 20
	maxArchiveExpanded = 128 << 20
	maxArchiveEntries  = 10000
)

type Fetcher struct {
	client    *http.Client
	userAgent string
}

func NewFetcher(userAgent string, client *http.Client) *Fetcher {
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	c := *client
	redirect := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" || (req.URL.Host != "api.github.com" && req.URL.Host != "codeload.github.com") {
			return fmt.Errorf("unexpected Dictionarry redirect")
		}
		if redirect != nil {
			return redirect(req, via)
		}
		return nil
	}
	return &Fetcher{&c, userAgent}
}
func (f *Fetcher) get(ctx context.Context, url string, limit int) ([]byte, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("User-Agent", f.userAgent)
	resp, e := f.client.Do(req)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download Dictionarry: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > int64(limit) {
		return nil, fmt.Errorf("download Dictionarry: response exceeds size limit")
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if e != nil {
		return nil, e
	}
	if len(b) > limit {
		return nil, fmt.Errorf("download Dictionarry: response exceeds size limit")
	}
	return b, nil
}
func (f *Fetcher) Fetch(ctx context.Context, previous guide.Source) (guide.Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	b, e := f.get(ctx, databaseRef, 1<<20)
	if e != nil {
		return guide.Snapshot{}, e
	}
	var commit struct {
		Object struct {
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"object"`
	}
	if e = json.Unmarshal(b, &commit); e != nil {
		return guide.Snapshot{}, e
	}
	sha := commit.Object.SHA
	if commit.Object.Type != "commit" || len(sha) != 40 || strings.Trim(sha, "0123456789abcdef") != "" {
		return guide.Snapshot{}, fmt.Errorf("invalid Dictionarry commit reference")
	}
	// Intentional absent halves are not bad downloads. Re-read old reader
	// versions and snapshots containing genuinely unreadable items.
	if previous.Guide == customformat.Dictionarry && previous.Revision == sha && previous.Snapshot != nil && previous.Snapshot.Revision == sha && previous.Snapshot.ReaderVersion == readerVersion && !slices.ContainsFunc(previous.Snapshot.Problems, func(p guide.Problem) bool { return !p.NotApplicable }) {
		return *previous.Snapshot, nil
	}
	b, e = f.get(ctx, databaseZIP+sha, maxArchive)
	if e != nil {
		return guide.Snapshot{}, e
	}
	database, e := archiveFS(b)
	if e != nil {
		return guide.Snapshot{}, e
	}
	var manifest struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if e = readManifest(database, &manifest); e != nil {
		return guide.Snapshot{}, e
	}
	if len(manifest.Dependencies) != 1 || manifest.Dependencies[schemaDependency] != schemaVersion {
		return guide.Snapshot{}, jobs.Permanent(fmt.Errorf("unsupported Dictionarry schema dependency: %v; Curator supports %s", manifest.Dependencies, schemaVersion))
	}
	b, e = f.get(ctx, schemaZIP+schemaCommit, maxArchive)
	if e != nil {
		return guide.Snapshot{}, e
	}
	schema, e := archiveFS(b)
	if e != nil {
		return guide.Snapshot{}, e
	}
	var version struct {
		Version string `json:"version"`
	}
	if e = readManifest(schema, &version); e != nil {
		return guide.Snapshot{}, e
	}
	if version.Version != schemaVersion {
		return guide.Snapshot{}, jobs.Permanent(fmt.Errorf("schema manifest has unexpected version %q", version.Version))
	}
	snap, e := ReadContext(ctx, schema, database, sha)
	// Immutable SQL input that fails replay should not download repeatedly.
	// Cancellation/deadlines remain retryable. A new daily check can still
	// fetch a new revision (or retry after a Curator update).
	if e != nil && ctx.Err() == nil && !errors.Is(e, context.Canceled) && !errors.Is(e, context.DeadlineExceeded) {
		e = jobs.Permanent(e)
	}
	return snap, e
}
func readManifest(fsys fs.FS, v any) error {
	f, e := fsys.Open("pcd.json")
	if e != nil {
		return e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if e != nil {
		return e
	}
	if len(b) > 1<<20 {
		return fmt.Errorf("PCD manifest too large")
	}
	if e = json.Unmarshal(b, v); e != nil {
		return fmt.Errorf("invalid PCD manifest: %w", e)
	}
	return nil
}

// GitHub archives are inspected, never extracted. Only one root is allowed;
// reject traversal, links, duplicate entries and file/directory collisions.
func archiveFS(b []byte) (fs.FS, error) {
	if len(b) == 0 || len(b) > maxArchive {
		return nil, fmt.Errorf("PCD archive size exceeds limit")
	}
	z, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if e != nil {
		return nil, e
	}
	if len(z.File) > maxArchiveEntries {
		return nil, fmt.Errorf("too many PCD archive entries")
	}
	seen := map[string]bool{}
	root := ""
	expanded := uint64(0)
	for _, f := range z.File {
		n := strings.TrimSuffix(f.Name, "/")
		if n == "." || !fs.ValidPath(n) || strings.ContainsAny(n, "\\:\x00") || (!f.FileInfo().IsDir() && !f.Mode().IsRegular()) {
			return nil, fmt.Errorf("unsafe PCD archive path %q", f.Name)
		}
		if _, ok := seen[n]; ok {
			return nil, fmt.Errorf("duplicate PCD archive path %q", n)
		}
		seen[n] = f.FileInfo().IsDir()
		if f.UncompressedSize64 > maxArchiveExpanded-expanded {
			return nil, fmt.Errorf("PCD archive expanded size limit exceeded")
		}
		expanded += f.UncompressedSize64
		if n == "pcd.json" || strings.Count(n, "/") == 1 && strings.HasSuffix(n, "/pcd.json") {
			if root != "" || seen[n] {
				return nil, fmt.Errorf("ambiguous PCD manifest")
			}
			root = path.Dir(n)
		}
	}
	if root == "" {
		return nil, fmt.Errorf("PCD archive missing pcd.json")
	}
	for n := range seen {
		if root != "." && n != root && !strings.HasPrefix(n, root+"/") {
			return nil, fmt.Errorf("multiple PCD archive roots")
		}
		for p := path.Dir(n); p != "."; p = path.Dir(p) {
			if dir, ok := seen[p]; ok && !dir {
				return nil, fmt.Errorf("PCD file shadows directory %q", p)
			}
		}
	}
	return fs.Sub(z, root)
}
