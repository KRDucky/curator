//go:build !linux

package transfer

import (
	"context"
	"errors"
)

func Put(context.Context, string, string, string, Method) (Result, error) {
	return Result{}, errors.ErrUnsupported
}
func Rename(context.Context, string, string, string) error { return errors.ErrUnsupported }
func Cleanup(context.Context, string, string) (int, error) { return 0, errors.ErrUnsupported }

// Settle has nothing to do here, since Rename isn't supported.
func Settle(root, name string) error { return nil }
