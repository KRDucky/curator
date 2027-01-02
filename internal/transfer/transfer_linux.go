package transfer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/text/unicode/norm"
)

const prefix = ".curator-transfer-"

var temporary = regexp.MustCompile(`^\.curator-transfer-[a-f0-9]{32}\.part$`)

func valid(name string) bool {
	return filepath.IsLocal(name) && name != "." && filepath.Clean(name) == name && !temporary.MatchString(filepath.Base(name))
}

// Open directory descriptors before publication so changing a parent symlink
// cannot redirect an operation through a previously validated path.
func directory(root, rel string, create bool) (*os.File, error) {
	if !filepath.IsAbs(root) || !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return nil, fs.ErrInvalid
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if create {
		if err := r.MkdirAll(rel, 0777); err != nil {
			return nil, err
		}
	}
	return r.OpenFile(rel, unix.O_RDONLY|unix.O_DIRECTORY, 0)
}

func fd(f *os.File) int      { return int(f.Fd()) }
func proc(f *os.File) string { return "/proc/self/fd/" + strconv.Itoa(fd(f)) }

// O_PATH lets us examine the actual inode without opening a device or
// waiting for a writer on a FIFO. Only a verified regular file is reopened.
func regular(dir *os.File, name string) (*os.File, fs.FileInfo, error) {
	n, err := unix.Openat(fd(dir), name, unix.O_PATH|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	runtime.KeepAlive(dir)
	if err != nil {
		return nil, nil, err
	}
	f := os.NewFile(uintptr(n), name)
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		if err == nil {
			err = ErrNotRegular
		}
		return nil, nil, err
	}
	return f, st, nil
}

func same(a, b fs.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func verify(dir *os.File, name string, expected fs.FileInfo) error {
	f, st, err := regular(dir, name)
	if err != nil {
		return err
	}
	defer f.Close()
	if !same(expected, st) {
		return ErrChanged
	}
	return nil
}

func classify(err error) error {
	if errors.Is(err, unix.EXDEV) {
		return errors.Join(ErrCrossDevice, err)
	}
	return err
}

// Put installs source at root/target. Move uses a hardlink when possible,
// otherwise copies when linking is unavailable. It unlinks only after verifying the
// published file and syncing its directory. Copy never changes the source.
func Put(ctx context.Context, source, root, target string, method Method) (Result, error) {
	var result Result
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !filepath.IsAbs(source) || source != filepath.Clean(source) || !valid(target) || (method != Copy && method != Move && method != Hardlink) {
		return result, fs.ErrInvalid
	}
	src, err := os.OpenFile(filepath.Dir(source), unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		return result, err
	}
	defer src.Close()
	name := filepath.Base(source)
	file, info, err := regular(src, name)
	if err != nil {
		return result, err
	}
	defer file.Close()
	dst, err := directory(root, filepath.Dir(target), true)
	if err != nil {
		return result, err
	}
	defer dst.Close()
	leaf := filepath.Base(target)
	if err := ctx.Err(); err != nil {
		return result, err
	}
	installed := info
	if method != Copy {
		err = publish(file, dst, leaf)
		if err != nil && (method != Move || !errors.Is(err, ErrHardlinkUnavailable)) {
			return result, err
		}
	}
	if method == Copy || err != nil {
		installed, err = copyInto(ctx, file, info, dst, leaf)
		if err != nil {
			return result, err
		}
	}
	result = Result{Size: installed.Size(), ModifiedAt: installed.ModTime(), Method: method}
	err = verify(dst, leaf, installed)
	if err == nil {
		err = dst.Sync()
	}
	if method != Move {
		return result, err
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = verify(src, name, info)
	}
	if err == nil {
		err = unix.Unlinkat(fd(src), name, 0)
	}
	if err != nil {
		return result, errors.Join(ErrSourceLeft, err)
	}
	return result, nil
}

// Link the pinned descriptor rather than following the source path again.
// linkat fails atomically with EEXIST even for a dangling symlink.
func publish(file, dst *os.File, name string) error {
	err := unix.Linkat(unix.AT_FDCWD, proc(file), fd(dst), name, unix.AT_SYMLINK_FOLLOW)
	runtime.KeepAlive(file)
	runtime.KeepAlive(dst)
	return linkError(err)
}

func linkError(err error) error {
	switch err {
	case unix.EXDEV, unix.EPERM, unix.EOPNOTSUPP, unix.ENOSYS, unix.EMLINK:
		return errors.Join(ErrHardlinkUnavailable, classify(err))
	}
	return err
}

type reader struct {
	ctx  context.Context
	file *os.File
}

func (r reader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(p)
}

func copyInto(ctx context.Context, src *os.File, info fs.FileInfo, dst *os.File, name string) (fs.FileInfo, error) {
	input, err := os.Open(proc(src))
	runtime.KeepAlive(src)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	tmp := prefix + hex.EncodeToString(nonce[:]) + ".part"
	n, err := unix.Openat(fd(dst), tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, 0666)
	if err != nil {
		return nil, err
	}
	out := os.NewFile(uintptr(n), tmp)
	defer out.Close()
	defer func() {
		if st, err := out.Stat(); err == nil && verify(dst, tmp, st) == nil {
			unix.Unlinkat(fd(dst), tmp, 0)
		}
	}()
	if err := unix.Flock(n, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, err
	}
	written, err := io.CopyN(out, reader{ctx, input}, info.Size())
	if err != nil {
		return nil, err
	}
	after, err := input.Stat()
	if err != nil {
		return nil, err
	}
	if written != info.Size() || !same(info, after) {
		return nil, ErrChanged
	}
	stamp := unix.NsecToTimespec(info.ModTime().UnixNano())
	if err := unix.UtimesNanoAt(n, "", []unix.Timespec{{Nsec: unix.UTIME_OMIT}, stamp}, unix.AT_EMPTY_PATH); err != nil {
		return nil, err
	}
	if err := out.Sync(); err != nil {
		return nil, err
	}
	st, err := out.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() != info.Size() {
		return nil, ErrChanged
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Prefer an atomic rename on filesystems that cannot create links.
	if err := verify(dst, tmp, st); err != nil {
		return nil, err
	}
	err = unix.Renameat2(fd(dst), tmp, fd(dst), name, unix.RENAME_NOREPLACE)
	if err == unix.EINVAL || err == unix.ENOSYS || err == unix.EOPNOTSUPP || err == unix.EPERM {
		err = publish(out, dst, name)
	}
	if err != nil {
		return nil, err
	}
	return st, nil
}

// Rename moves a regular file between two relative names within one root.
// No check-then-overwrite fallback is permitted on older filesystems.
func Rename(ctx context.Context, root, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !valid(from) || !valid(to) {
		return fs.ErrInvalid
	}
	src, err := directory(root, filepath.Dir(from), false)
	if err != nil {
		return err
	}
	defer src.Close()
	f, info, err := regular(src, filepath.Base(from))
	if err != nil {
		return err
	}
	defer f.Close()
	dst, err := directory(root, filepath.Dir(to), true)
	if err != nil {
		return err
	}
	defer dst.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := verify(src, filepath.Base(from), info); err != nil {
		return err
	}
	err = unix.Renameat2(fd(src), filepath.Base(from), fd(dst), filepath.Base(to), unix.RENAME_NOREPLACE)
	if err == unix.EEXIST && filepath.Dir(from) == filepath.Dir(to) && OnlyCase(proc(src), filepath.Base(from), filepath.Base(to)) {
		err = Recase(fd(src), filepath.Base(from), filepath.Base(to))
	}
	return classify(err)
}

// Cleanup removes only unlocked transfer scratch files directly in folder.
// Call during recovery before starting new transfers.
func Cleanup(ctx context.Context, root, folder string) (int, error) {
	dir, err := directory(root, folder, false)
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	count := 0
	for {
		if err := ctx.Err(); err != nil {
			return count, err
		}
		names, err := dir.Readdirnames(128)
		if errors.Is(err, io.EOF) {
			return count, nil
		}
		if err != nil {
			return count, err
		}
		for _, name := range names {
			if !temporary.MatchString(name) {
				continue
			}
			removed, err := cleanupOne(dir, name)
			if err != nil {
				return count, fmt.Errorf("clean %s: %w", name, err)
			}
			if removed {
				count++
			}
		}
	}
}

func cleanupOne(dir *os.File, name string) (bool, error) {
	f, info, err := regular(dir, name)
	if errors.Is(err, ErrNotRegular) || errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	lock, err := os.OpenFile(proc(f), os.O_WRONLY, 0)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if err := unix.Flock(fd(lock), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return false, nil
		}
		return false, err
	}
	if err := verify(dir, name, info); err != nil {
		return false, err
	}
	err = unix.Unlinkat(fd(dir), name, 0)
	return err == nil, err
}

// between is the name that a file or folder has while only its capitals
// change. Both names give the same one, so it's found again after a crash.
func between(name string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(norm.NFC.String(name))))
	return ".curator-rename-" + hex.EncodeToString(sum[:16])
}

// Recase renames within one folder where only capitals differ and the
// filesystem ignores them. Linux takes both names for the same one there: a
// plain rename does nothing and says that it worked. So it goes by way of a
// third name. Settle repairs what a crash in the middle leaves.
func Recase(dir int, from, to string) error {
	tmp := between(from)
	if err := unix.Renameat2(dir, from, dir, tmp, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	err := unix.Renameat2(dir, tmp, dir, to, unix.RENAME_NOREPLACE)
	if err != nil {
		err = errors.Join(err, unix.Renameat2(dir, tmp, dir, from, unix.RENAME_NOREPLACE))
	}
	return err
}

// Settle gives a file or folder its name back if Recase was cut short. It
// does nothing if there is something of that name, or nothing to give it to.
func Settle(root, name string) error {
	if !valid(name) {
		return fs.ErrInvalid
	}
	dir, err := directory(root, filepath.Dir(name), false)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	base := filepath.Base(name)
	err = unix.Renameat2(fd(dir), between(base), fd(dir), base, unix.RENAME_NOREPLACE)
	switch err {
	// Without NOREPLACE there was no Recase either.
	case nil, unix.ENOENT, unix.EEXIST, unix.EINVAL, unix.ENOSYS, unix.EOPNOTSUPP, unix.EROFS:
		return nil
	}
	return err
}
