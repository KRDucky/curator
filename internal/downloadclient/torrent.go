package downloadclient

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/profile"
)

// check finds an answer that isn't a release, such as a sign-in page, before
// a client is bothered with it.
func (r Release) check(p profile.Protocol) error {
	if p == profile.Torrent {
		_, err := r.hashes()
		return err
	}
	if b := bytes.ToLower(r.Data); r.Magnet != "" || !bytes.Contains(b, []byte("<nzb")) || !bytes.Contains(b, []byte("<segment ")) {
		return errors.New("what the indexer sent isn't an NZB, or it lists no files")
	}
	return nil
}

func (r Release) hashes() ([]string, error) {
	if r.Magnet != "" {
		return magnetHashes(r.Magnet)
	}
	return torrentHashes(r.Data)
}

var errTorrent = errors.New("what the indexer sent isn't a torrent, or it's damaged")

// torrentHashes are the IDs clients may know a torrent by: the version 1 info
// hash, and the version 2 one cut to the same length. A hybrid has both.
func torrentHashes(b []byte) ([]string, error) {
	info, err := dictValue(b, "info", true)
	if err != nil || info == nil {
		return nil, errTorrent
	}
	var out []string
	if v, err := dictValue(info, "pieces", true); err != nil {
		return nil, errTorrent
	} else if v != nil {
		sum := sha1.Sum(info)
		out = append(out, hex.EncodeToString(sum[:]))
	}
	if v, _ := dictValue(info, "meta version", true); string(v) == "i2e" {
		sum := sha256.Sum256(info)
		out = append(out, hex.EncodeToString(sum[:20]))
	}
	if len(out) == 0 {
		return nil, errTorrent
	}
	return out, nil
}

// dictValue is the raw value of a key in a bencoded dictionary, nil if there
// is none. whole refuses anything after the dictionary.
func dictValue(b []byte, key string, whole bool) ([]byte, error) {
	if len(b) == 0 || b[0] != 'd' {
		return nil, errTorrent
	}
	var found []byte
	i := 1
	for i < len(b) && b[i] != 'e' {
		start, end, err := bencodedString(b, i)
		if err != nil {
			return nil, err
		}
		next, err := skipValue(b, end, 0)
		if err != nil {
			return nil, err
		}
		if found == nil && string(b[start:end]) == key {
			found = b[end:next]
		}
		i = next
	}
	if i >= len(b) || whole && i != len(b)-1 {
		return nil, errTorrent
	}
	return found, nil
}

func bencodedString(b []byte, i int) (start, end int, err error) {
	colon := bytes.IndexByte(b[i:min(len(b), i+12)], ':')
	if colon < 1 || b[i] < '0' || b[i] > '9' {
		return 0, 0, errTorrent
	}
	n, err := strconv.Atoi(string(b[i : i+colon]))
	start = i + colon + 1
	if err != nil || n < 0 || n > len(b)-start {
		return 0, 0, errTorrent
	}
	return start, start + n, nil
}

const maxDepth = 100

// skipValue is where the value at i ends.
func skipValue(b []byte, i, depth int) (int, error) {
	if i >= len(b) || depth > maxDepth {
		return 0, errTorrent
	}
	switch b[i] {
	case 'i':
		end := bytes.IndexByte(b[i:min(len(b), i+24)], 'e')
		if end < 2 {
			return 0, errTorrent
		}
		if _, err := strconv.ParseInt(string(b[i+1:i+end]), 10, 64); err != nil {
			return 0, errTorrent
		}
		return i + end + 1, nil
	case 'l', 'd':
		dict := b[i] == 'd'
		i++
		for i < len(b) && b[i] != 'e' {
			var err error
			if dict {
				if _, i, err = bencodedString(b, i); err != nil {
					return 0, err
				}
			}
			if i, err = skipValue(b, i, depth+1); err != nil {
				return 0, err
			}
		}
		if i >= len(b) {
			return 0, errTorrent
		}
		return i + 1, nil
	}
	_, end, err := bencodedString(b, i)
	return end, err
}

func magnetHashes(s string) ([]string, error) {
	bad := errors.New("the magnet link has no torrent hash Curator can read")
	u, err := url.Parse(s)
	if err != nil || !strings.EqualFold(u.Scheme, "magnet") {
		return nil, bad
	}
	var out []string
	for _, xt := range u.Query()["xt"] {
		var raw []byte
		if h, ok := cutPrefixFold(xt, "urn:btih:"); ok && len(h) == 32 {
			raw, _ = base32.StdEncoding.DecodeString(strings.ToUpper(h))
		} else if ok {
			raw, _ = hex.DecodeString(h)
		} else if h, ok := cutPrefixFold(xt, "urn:btmh:1220"); ok {
			if raw, _ = hex.DecodeString(h); len(raw) == sha256.Size {
				raw = raw[:sha1.Size]
			}
		}
		if id := hex.EncodeToString(raw); len(raw) == sha1.Size && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil, bad
	}
	return out, nil
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}
	return s[len(prefix):], true
}
