package library

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// maxPath is the longest container path Curator accepts (PATH_MAX).
const maxPath = 4096

// CleanFolder checks a folder path a user entered and returns it cleaned:
// absolute, without "..", "." or a trailing slash, and not "/" itself.
func CleanFolder(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", refuse("enter a folder path inside the container, such as /data/tv")
	}
	if strings.ContainsFunc(p, func(r rune) bool { return r == 0 || unicode.IsControl(r) }) {
		return "", refuse("the folder path contains control characters")
	}
	if !strings.HasPrefix(p, "/") {
		return "", refuse(fmt.Sprintf("%q is not an absolute path; paths are inside the container and start with /, such as /data/tv", p))
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", refuse(fmt.Sprintf("%q contains \"..\"; enter the folder's full path", p))
		}
	}
	c := filepath.Clean(p)
	if c == "/" {
		return "", refuse("the container's root (/) can't be a root folder; use a folder you mounted, such as /data/tv")
	}
	if len(c) > maxPath {
		return "", refuse("the folder path is too long")
	}
	return c, nil
}

// within reports whether p is base or a path under it. Both must be clean.
func within(p, base string) bool {
	return p == base || strings.HasPrefix(p, base+"/")
}

// resolve returns p with every symlink and ".." resolved. When p doesn't
// exist yet, its deepest existing parent is resolved and the rest appended,
// so a file about to be created is checked against where it would really go.
func resolve(p string) (string, error) {
	p = filepath.Clean(p)
	if !filepath.IsAbs(p) {
		return "", refuse(fmt.Sprintf("%q is not an absolute path", p))
	}
	var rest []string
	cur := p
	for {
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(append([]string{r}, rest...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("resolve %s: %w", cur, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("resolve %s: %w", p, err)
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}

// Confiner checks that paths sit under the folders Curator may touch: the
// root folders, plus any extra folders it was given (such as a download
// client's mapped folder).
type Confiner struct {
	roots []confineRoot
}

type confineRoot struct {
	path     string // as configured
	resolved string // with symlinks resolved; "" if it doesn't exist now
}

// NewConfiner returns a Confiner for the given folders. They are resolved
// once, now; a folder that doesn't exist confines nothing until it does and
// a new Confiner is made.
func NewConfiner(folders ...string) *Confiner {
	c := &Confiner{}
	for _, f := range folders {
		f = filepath.Clean(f)
		r := confineRoot{path: f}
		if res, err := filepath.EvalSymlinks(f); err == nil {
			r.resolved = res
		}
		c.roots = append(c.roots, r)
	}
	return c
}

// Check resolves p (symlinks and "..") and returns the resolved path if it
// is a root folder or under one. Otherwise it refuses with the reason. Use
// the returned path for the operation, so a symlink can't be swapped in
// between the check and the use of the original name.
func (c *Confiner) Check(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) {
		return "", refuse("the path is empty or contains a NUL character")
	}
	res, err := resolve(p)
	if err != nil {
		return "", err
	}
	for _, r := range c.roots {
		if r.resolved != "" && within(res, r.resolved) {
			return res, nil
		}
	}
	if len(c.roots) == 0 {
		return "", refuse(fmt.Sprintf("%s is outside every root folder; there are no root folders yet, add one in Settings › Files", p))
	}
	names := make([]string, len(c.roots))
	for i, r := range c.roots {
		names[i] = r.path
	}
	if res != filepath.Clean(p) {
		return "", refuse(fmt.Sprintf("%s leads to %s, which is outside every root folder (%s)", p, res, strings.Join(names, ", ")))
	}
	return "", refuse(fmt.Sprintf("%s is outside every root folder (%s)", p, strings.Join(names, ", ")))
}

// Folders returns the folders c confines to, as configured.
func (c *Confiner) Folders() []string {
	out := make([]string, len(c.roots))
	for i, r := range c.roots {
		out[i] = r.path
	}
	return out
}

// statDir reports whether p exists and is a directory, following symlinks.
func statDir(p string) (exists, dir bool, err error) {
	fi, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, fi.IsDir(), nil
}
