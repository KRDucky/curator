package nfo

import (
	"os"
	"syscall"
)

// A FIFO raced into place after Lstat must not block a scanner.
func openForRead(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}
