package trash

import (
	"archive/zip"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/KRDucky/curator/internal/guide"
)

const (
	// GitHub's whole repo contains pictures and docs as well as JSON. Do not
	// inflate any of those files; the reader opens only manifest JSON.
	MaxArchiveBytes  int64  = 128 << 20
	maxArchiveFiles         = 20000
	maxExpandedBytes uint64 = 512 << 20
)

// ReadZIP reads a bounded ZIP of a repository, either rooted directly at
// metadata.json or with GitHub's single repository-prefix directory. No
// archive entry is extracted to disk. ZIP headers are checked even for
// entries unrelated to guide data.
func ReadZIP(src io.ReaderAt, size int64, revision string) (guide.Snapshot, error) {
	if size <= 0 || size > MaxArchiveBytes {
		return guide.Snapshot{}, fmt.Errorf("guide archive size %d exceeds limits", size)
	}
	z, err := zip.NewReader(src, size)
	if err != nil {
		return guide.Snapshot{}, err
	}
	if len(z.File) > maxArchiveFiles {
		return guide.Snapshot{}, fmt.Errorf("too many archive entries")
	}
	seen := map[string]bool{}
	dirs := map[string]bool{}
	var expanded uint64
	root := ""
	hasMetadata := false
	for _, f := range z.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !safePath(name) || seen[name] || (!f.FileInfo().IsDir() && !f.Mode().IsRegular()) {
			return guide.Snapshot{}, fmt.Errorf("unsafe or duplicate archive entry %q", f.Name)
		}
		seen[name] = true
		dirs[name] = f.FileInfo().IsDir()
		if f.UncompressedSize64 > maxExpandedBytes-expanded {
			return guide.Snapshot{}, fmt.Errorf("guide archive expanded size exceeds limit")
		}
		expanded += f.UncompressedSize64
		if name == "metadata.json" || strings.Count(name, "/") == 1 && strings.HasSuffix(name, "/metadata.json") {
			if hasMetadata || f.FileInfo().IsDir() {
				return guide.Snapshot{}, fmt.Errorf("ambiguous archive metadata")
			}
			hasMetadata = true
			if name == "metadata.json" {
				root = "."
			} else {
				root = strings.TrimSuffix(name, "/metadata.json")
			}
		}
	}
	if !hasMetadata {
		return guide.Snapshot{}, fmt.Errorf("archive has no metadata.json")
	}
	if root != "." {
		for name := range seen {
			if name != root && !strings.HasPrefix(name, root+"/") {
				return guide.Snapshot{}, fmt.Errorf("archive has multiple roots")
			}
		}
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] && !dirs[parent] {
				return guide.Snapshot{}, fmt.Errorf("archive file shadows a directory %q", parent)
			}
		}
	}
	fsys, err := fs.Sub(z, root)
	if err != nil {
		return guide.Snapshot{}, err
	}
	return Read(fsys, revision)
}
