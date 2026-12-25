//go:build !linux

package nfo

import "os"

func openForRead(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
