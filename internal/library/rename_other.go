//go:build !linux

package library

import (
	"errors"
	"io/fs"
)

func renameNoReplace(_, _ string) error { return errors.ErrUnsupported }

func inode(fs.FileInfo) uint64 { return 0 }
