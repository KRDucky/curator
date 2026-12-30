// Package browse lists container paths under an operator-controlled allowlist.
// No library or client form can expand the allowlist.
package browse

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const PageSize = 80

var ErrOutside = errors.New("outside browse roots")

func configPath() string {
	cfg := os.Getenv("CURATOR_CONFIG_DIR")
	if cfg == "" {
		cfg = "/config"
	}
	p, err := filepath.Abs(cfg)
	if err != nil {
		return "/"
	}
	return p
}

func protected(path, cfg string) bool {
	for _, p := range []string{cfg, "/config", "/proc", "/dev", "/sys", "/run", "/etc", "/root", "/var/lib/postgresql"} {
		if p == "/" || path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func Roots() []string {
	raw, ok := os.LookupEnv("CURATOR_BROWSE_ROOTS")
	if !ok {
		raw = "/data"
	}
	roots := []string{}
	for _, p := range filepath.SplitList(raw) {
		p = strings.TrimRight(p, "/")
		if filepath.IsAbs(p) && p != "/" && p == filepath.Clean(p) && utf8.ValidString(p) && !protected(p, configPath()) {
			roots = append(roots, p)
		}
	}
	return roots
}

type Entry struct {
	Name   string
	Folder bool
}
type Page struct {
	Root, Path      string
	Entries         []Entry
	More, Writable  bool
	Device, MountID uint64
	Truncated       bool
}

// Open every component relative to a pinned directory descriptor, including
// the configured mount itself. Refuse links even when swapped during a request.
func sameDirectory(a, b *unix.Stat_t) bool {
	return b.Ino != 0 && a.Dev == b.Dev && a.Ino == b.Ino
}

func directory(path string, config *unix.Stat_t) (*os.File, error) {
	const flags = unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open("/", flags|unix.O_PATH, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(path[1:], "/")
	for i, part := range parts {
		mode := unix.O_PATH
		if i == len(parts)-1 {
			mode = unix.O_RDONLY
		}
		next, e := unix.Openat(fd, part, flags|mode, 0)
		unix.Close(fd)
		if e != nil {
			return nil, e
		}
		var st unix.Stat_t
		if err := unix.Fstat(next, &st); err != nil {
			unix.Close(next)
			return nil, err
		}
		if sameDirectory(&st, config) {
			unix.Close(next)
			return nil, ErrOutside
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), path), nil
}

func List(ctx context.Context, path, filter string, offset int, files bool) (Page, error) {
	p := Page{Path: path, Entries: []Entry{}}
	for _, r := range Roots() {
		if (path == r || strings.HasPrefix(path, r+"/")) && len(r) > len(p.Root) {
			p.Root = r
		}
	}
	cfg := configPath()
	if protected(path, cfg) || p.Root == "" || filepath.Clean(path) != path || strings.ContainsRune(path, 0) || offset < 0 {
		return Page{}, ErrOutside
	}
	var config unix.Stat_t
	if err := unix.Stat(cfg, &config); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Page{}, err
	}
	d, err := directory(path, &config)
	if err != nil {
		return Page{}, err
	}
	defer d.Close()
	var info unix.Stat_t
	if err := unix.Fstat(int(d.Fd()), &info); err != nil {
		return Page{}, err
	}
	p.Device = uint64(info.Dev)
	var sx unix.Statx_t
	if unix.Statx(int(d.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &sx) == nil && sx.Mask&unix.STATX_MNT_ID != 0 {
		p.MountID = sx.Mnt_id
	}
	p.Writable = unix.Faccessat(int(d.Fd()), ".", unix.W_OK|unix.X_OK, unix.AT_EACCESS) == nil
	filter = strings.ToLower(filter)
	// Bound sorting cost even on a mount with millions of entries. The filter
	// runs before the cap so users can always narrow the listing.
	const limit = 10000
	compare := func(a, b Entry) int {
		if a.Folder != b.Folder {
			if a.Folder {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	}

	for {
		if err := ctx.Err(); err != nil {
			return Page{}, err
		}
		names, err := d.Readdirnames(128)
		if err == io.EOF {
			break
		}
		if err != nil {
			return Page{}, err
		}
		for _, name := range names {
			if protected(filepath.Join(path, name), cfg) || name == "secret.key" || name == ".env" || !utf8.ValidString(name) || !strings.Contains(strings.ToLower(name), filter) {
				continue
			}
			var stat unix.Stat_t
			err := unix.Fstatat(int(d.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return Page{}, err
			}
			typ := stat.Mode & unix.S_IFMT
			if typ != unix.S_IFDIR && (!files || typ != unix.S_IFREG) {
				continue
			}
			if sameDirectory(&stat, &config) {
				continue
			}
			if len(p.Entries) == 2*limit {
				p.Truncated = true
				slices.SortFunc(p.Entries, compare)
				p.Entries = p.Entries[:limit]
			}
			p.Entries = append(p.Entries, Entry{name, typ == unix.S_IFDIR})
		}
	}
	slices.SortFunc(p.Entries, compare)
	if len(p.Entries) > limit {
		p.Truncated = true
		p.Entries = p.Entries[:limit]
	}
	p.Entries = p.Entries[min(offset, len(p.Entries)):]
	p.More = len(p.Entries) > PageSize
	p.Entries = p.Entries[:min(PageSize, len(p.Entries))]
	return p, nil
}
