package anidb

import (
	"context"
	"encoding/hex"
	"errors"
	"io"

	//lint:ignore SA1019 AniDB knows files by their ED2K hash, which is MD4. It protects nothing.
	"golang.org/x/crypto/md4"
)

// ed2kChunk is how much of a file goes into each part of its ED2K hash.
const ed2kChunk = 9728000

// ErrSize means a file's size is a whole number of chunks. Programs disagree on
// the hash of such a file, so it can't be looked up.
var ErrSize = errors.New("files of exactly this size have no agreed hash")

// ed2k reads all of r and returns its ED2K hash and size.
func ed2k(ctx context.Context, r io.Reader) (string, int64, error) {
	var parts []byte
	var size int64
	buf := make([]byte, 1<<20)
	for {
		h := md4.New()
		n, err := io.CopyBuffer(h, io.LimitReader(ctxReader{ctx, r}, ed2kChunk), buf)
		if err != nil {
			return "", 0, err
		}
		if n > 0 {
			parts = h.Sum(parts)
			size += n
		}
		if n < ed2kChunk {
			break
		}
	}
	switch {
	case size == 0 || size%ed2kChunk == 0:
		return "", size, ErrSize
	case size < ed2kChunk:
		return hex.EncodeToString(parts), size, nil
	}
	h := md4.New()
	h.Write(parts)
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
