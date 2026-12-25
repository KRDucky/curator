package nfo

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Snapshot identifies the exact observed sidecar version. Persist the
// returned snapshot after an export; a fresh scan is not proof that Curator
// owns a file. Missing sidecars have Exists=false.
type Snapshot struct {
	Exists   bool
	SHA256   [32]byte
	Size     int64
	Modified time.Time
	Mode     fs.FileMode
}

// Equal reports whether two snapshots represent the same observed
// sidecar content and filesystem version.
func (s Snapshot) Equal(other Snapshot) bool {
	return s.equal(other)
}

func (s Snapshot) equal(other Snapshot) bool {
	return s.Exists == other.Exists && (!s.Exists ||
		(s.SHA256 == other.SHA256 && s.Size == other.Size &&
			s.Modified.Equal(other.Modified) && s.Mode == other.Mode))
}

func fingerprint(data []byte, info fs.FileInfo) Snapshot {
	return Snapshot{true, sha256.Sum256(data), info.Size(), info.ModTime(), info.Mode()}
}

// Policy defaults to never modifying an existing sidecar.
type Policy int

const (
	ProtectExisting Policy = iota
	FillMissing
	ReplaceGenerated
)

type WriteOptions struct {
	Detail Detail
	Policy Policy
	// Expected is mandatory for changes to an existing file. For
	// ReplaceGenerated, it must be the last successfully exported snapshot,
	// not one obtained by merely reading the current sidecar.
	Expected *Snapshot
}

// All names are relative to an already-open, configured media root. Pin the
// parent for the entire operation and reject symlink sidecars (even internal
// ones). os.Root confines all subsequent filesystem operations.
func sidecarParent(root *os.Root, rel string) (*os.Root, string, error) {
	if root == nil || !filepath.IsLocal(rel) ||
		!fs.ValidPath(filepath.ToSlash(rel)) ||
		strings.ContainsAny(rel, "\\\x00") ||
		!strings.EqualFold(filepath.Ext(rel), ".nfo") {
		return nil, "", fmt.Errorf("%w: invalid relative sidecar path", ErrInvalid)
	}
	parent, err := root.OpenRoot(filepath.Dir(rel))
	if err != nil {
		return nil, "", err
	}
	return parent, filepath.Base(rel), nil
}

func readSidecar(parent *os.Root, name string) ([]byte, Snapshot, error) {
	initial, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Snapshot{}, nil
	}
	if err != nil {
		return nil, Snapshot{}, err
	}
	if !initial.Mode().IsRegular() {
		return nil, Snapshot{}, fmt.Errorf("%w: sidecar is not a regular file", ErrProtected)
	}
	if initial.Size() > MaxBytes {
		return nil, Snapshot{}, ErrTooLarge
	}
	f, err := openForRead(parent, name)
	if err != nil {
		return nil, Snapshot{}, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, Snapshot{}, err
	}
	if !opened.Mode().IsRegular() || !sameVersion(initial, opened) {
		return nil, Snapshot{}, ErrChanged
	}
	data, err := readBounded(f)
	if err != nil {
		return nil, Snapshot{}, err
	}
	after, err := f.Stat()
	if err != nil {
		return nil, Snapshot{}, err
	}
	final, err := parent.Lstat(name)
	if err != nil || !sameVersion(opened, after) || !sameVersion(after, final) ||
		int64(len(data)) != after.Size() {
		return nil, Snapshot{}, ErrChanged
	}
	return data, fingerprint(data, after), nil
}

func sameVersion(a, b fs.FileInfo) bool {
	return b != nil && os.SameFile(a, b) && a.Mode() == b.Mode() &&
		a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// ReadSidecar returns the parsed document and its fingerprint. A missing
// sidecar is not an error; malformed metadata returns the fingerprint too,
// allowing a caller to report why that exact sidecar could not be adopted.
func ReadSidecar(root *os.Root, rel string) (Document, Snapshot, error) {
	return ReadSidecarCached(root, rel, nil, Document{})
}

// ReadSidecarCached reuses a previously parsed successful document only
// if reading and hashing the current file yields the identical snapshot.
// The supplied snapshot and document must refer to the same file version.
func ReadSidecarCached(root *os.Root, rel string, prior *Snapshot, cached Document) (Document, Snapshot, error) {
	parent, name, err := sidecarParent(root, rel)
	if err != nil {
		return Document{}, Snapshot{}, err
	}
	defer parent.Close()
	data, snapshot, err := readSidecar(parent, name)
	if err != nil || !snapshot.Exists {
		return Document{}, snapshot, err
	}
	if prior != nil && prior.equal(snapshot) && len(cached.Records) > 0 && cached.Reader == ReaderVersion {
		return cached, snapshot, nil
	}
	doc, _, err := parseBytes(data)
	return doc, snapshot, err
}

// A global lock serializes Curator's own read/compare/publish operations.
// Other processes do not share it; final fingerprint verification reduces
// that race, but an external write between the check and rename cannot be
// made a strict compare-and-swap by portable filesystem APIs.
var writeMu sync.Mutex

// WriteSidecar creates a sidecar atomically without replacing another
// creator's file. Updating requires explicit policy and an expected
// fingerprint. Existing unknown metadata is never discarded by FillMissing,
// and a full replacement must be recognizably unmodified generated XML.
// No media file or directory is created, moved or renamed.
func WriteSidecar(root *os.Root, rel string, desired Document, opts WriteOptions) (Snapshot, error) {
	if opts.Policy < ProtectExisting || opts.Policy > ReplaceGenerated {
		return Snapshot{}, fmt.Errorf("%w: unknown write policy", ErrInvalid)
	}
	var encoded bytes.Buffer
	if err := Encode(&encoded, desired, opts.Detail); err != nil {
		return Snapshot{}, err
	}
	writeMu.Lock()
	defer writeMu.Unlock()
	parent, name, err := sidecarParent(root, rel)
	if err != nil {
		return Snapshot{}, err
	}
	defer parent.Close()
	current, before, err := readSidecar(parent, name)
	if err != nil {
		return Snapshot{}, err
	}
	if opts.Expected != nil && !opts.Expected.equal(before) {
		return before, ErrChanged
	}
	data := encoded.Bytes()
	if before.Exists {
		if bytes.Equal(current, data) {
			return before, nil
		}
		if opts.Policy == ProtectExisting || opts.Expected == nil || before.Mode.Perm()&0222 == 0 {
			return before, ErrProtected
		}
		switch opts.Policy {
		case FillMissing:
			data, err = MergeMissing(current, desired, opts.Detail)
			if err != nil {
				return before, err
			}
		case ReplaceGenerated:
			if !canonicalGenerated(current) {
				return before, ErrProtected
			}
		}
		if bytes.Equal(data, current) {
			return before, nil
		}
	}
	// Sibling temporary file keeps publication on the same filesystem.
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return before, err
	}
	tmp := fmt.Sprintf(".curator-nfo-%x.tmp", nonce)
	mode := fs.FileMode(0644)
	if before.Exists {
		mode = before.Mode.Perm()
	}
	f, err := parent.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return before, err
	}
	defer parent.Remove(tmp)
	defer f.Close()
	if before.Exists {
		if err := f.Chmod(mode); err != nil {
			return before, err
		}
	}
	if _, err := f.Write(data); err != nil {
		return before, err
	}
	if err := f.Sync(); err != nil {
		return before, err
	}
	info, err := f.Stat()
	if err != nil {
		return before, err
	}
	if err := f.Close(); err != nil {
		return before, err
	}
	_, actual, err := readSidecar(parent, name)
	if err != nil {
		return before, err
	}
	if !actual.equal(before) {
		return actual, ErrChanged
	}
	if before.Exists {
		err = parent.Rename(tmp, name)
	} else {
		// Unlike Rename, Link cannot clobber a newly created destination.
		err = parent.Link(tmp, name)
		if errors.Is(err, fs.ErrExist) {
			err = ErrChanged
		}
	}
	if err != nil {
		return before, err
	}
	published := fingerprint(data, info)
	// Sync the directory after publication. If this fails, the file was
	// already published; return its snapshot with the durability error.
	if err := parent.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return published, fmt.Errorf("sidecar published; temporary cleanup: %w", err)
	}
	dir, err := parent.Open(".")
	if err != nil {
		return published, fmt.Errorf("sidecar published; directory open: %w", err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return published, fmt.Errorf("sidecar published; directory sync: %w", err)
	}
	return published, nil
}

func canonicalGenerated(data []byte) bool {
	if !bytes.HasPrefix(data, []byte(xml.Header+generatedMarker+"\n")) {
		return false
	}
	doc, _, err := parseBytes(data)
	if err != nil {
		return false
	}
	for _, r := range doc.Records {
		if r.Locked || len(r.Notes) != 0 {
			return false
		}
	}
	var encoded bytes.Buffer
	return Encode(&encoded, doc, Full) == nil && bytes.Equal(data, encoded.Bytes())
}
