package nfo

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Candidate is one applicable sidecar, including its path and read error.
// A malformed, inaccessible or otherwise unusable candidate must not be
// silently ignored in favor of a less authoritative filename match.
type Candidate struct {
	Path     string
	Document Document
	Snapshot Snapshot
	Err      error
}

// Discover checks all applicable sidecar names in an already identified
// media directory. Call separately for title, season and video scopes;
// a show or season NFO is not an episode NFO. The caller reconciles all
// returned candidates, verifies untyped references, and reports conflicts
// before resolving IDs. Missing files are omitted; unreadable files aren't.
func Discover(root *os.Root, kind Kind, directory, basename string) ([]Candidate, error) {
	if root == nil || (directory != "." && (!filepath.IsLocal(directory) ||
		!fs.ValidPath(filepath.ToSlash(directory)) ||
		strings.ContainsAny(directory, "\\\x00"))) {
		return nil, fmt.Errorf("%w: invalid sidecar directory", ErrInvalid)
	}
	names, err := Names(kind, basename)
	if err != nil {
		return nil, err
	}
	parent, err := root.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	var candidates []Candidate
	for _, name := range names {
		data, snapshot, err := readSidecar(parent, name)
		if err == nil && !snapshot.Exists {
			continue
		}
		c := Candidate{Path: filepath.Join(directory, name), Snapshot: snapshot, Err: err}
		if err == nil {
			c.Document, _, c.Err = parseBytes(data)
			if c.Err == nil {
				for _, record := range c.Document.Records {
					if record.Kind != Unknown && record.Kind != kind {
						c.Err = fmt.Errorf("%w: expected %s metadata, found %s", ErrConflict, kind, record.Kind)
						break
					}
				}
			}
		}
		candidates = append(candidates, c)
	}
	return candidates, nil
}
