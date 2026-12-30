package library

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/KRDucky/curator/internal/transfer"
)

// renameNoReplace renames within one folder, and fails with fs.ErrExist if the
// new name is taken. The kernel does both in one step, so nothing made in the
// meantime is replaced, not even an empty folder. A filesystem that can't do
// that gives errors.ErrUnsupported or EINVAL.
func renameNoReplace(from, to string) error {
	dir, err := os.OpenFile(filepath.Dir(from), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	fd := int(dir.Fd())
	err = unix.Renameat2(fd, filepath.Base(from), fd, filepath.Base(to), unix.RENAME_NOREPLACE)
	if err == unix.EEXIST && transfer.OnlyCase(filepath.Dir(from), filepath.Base(from), filepath.Base(to)) {
		err = unix.Renameat(fd, filepath.Base(from), fd, filepath.Base(to)) // it's in its own way
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// inode is the number a file or folder keeps when it's renamed.
func inode(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ino
	}
	return 0
}
