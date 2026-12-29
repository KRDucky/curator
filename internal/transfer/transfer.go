// Package transfer places regular files in a library without replacing any
// destination. The caller maps and authorizes the source, and must exclude
// concurrent writers to the source and the final destination during a move.
package transfer

import (
	"errors"
	"io/fs"
	"time"
)

type Method string

const (
	Hardlink Method = "hardlink"
	Copy     Method = "copy"
	Move     Method = "move"
)

// A nonempty Method means publication succeeded, even if Put returns a later
// verification, sync or source removal error. Inspect before retrying.
type Result struct {
	Size       int64
	ModifiedAt time.Time
	Method     Method
}

var (
	ErrExists              = fs.ErrExist
	ErrCrossDevice         = errors.New("source and destination are on different mounts")
	ErrHardlinkUnavailable = errors.New("cannot hardlink this file here")
	// ErrSourceLeft means the destination was published. Do not retry the
	// transfer or roll it back. Check the source separately.
	ErrSourceLeft = errors.New("destination installed but source not removed")
	ErrChanged    = errors.New("file changed during transfer")
	ErrNotRegular = errors.New("expected a regular file")
)
