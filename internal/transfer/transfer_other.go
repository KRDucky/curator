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
