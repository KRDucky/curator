// Package compatcheck implements offline, development-only compatibility gates.
// It never opens Curator's production database.
package compatcheck

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/customformat/dictionarry"
	"github.com/KRDucky/curator/internal/customformat/trash"
	"github.com/KRDucky/curator/internal/guide"
)

type Fixture struct {
	Repository string `json:"repository"`
	Revision   string `json:"revision"`
	SHA256     string `json:"sha256"`
	Files      int    `json:"files"`
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Load verifies the exact archived source bytes before replaying the importers.
func Load(root string) ([]guide.Snapshot, error) {
	dir := filepath.Join(root, "guides")
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var manifest map[string]Fixture
	if err := json.Unmarshal(b, &manifest); err != nil {
		return nil, err
	}
	if len(manifest) != 3 {
		return nil, fmt.Errorf("expected three guide fixtures")
	}
	read := func(name string) (*zip.Reader, error) {
		m, ok := manifest[name]
		if !ok || len(m.Revision) != 40 || m.Files < 1 {
			return nil, fmt.Errorf("invalid fixture manifest for %s", name)
		}
		b, err := os.ReadFile(filepath.Join(dir, name+".zip"))
		if err != nil {
			return nil, err
		}
		if digest(b) != m.SHA256 {
			return nil, fmt.Errorf("%s archive checksum mismatch", name)
		}
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return nil, err
		}
		if len(z.File) != m.Files {
			return nil, fmt.Errorf("%s archive count mismatch", name)
		}
		seen := map[string]bool{}
		for _, f := range z.File {
			if !f.Mode().IsRegular() || seen[f.Name] {
				return nil, fmt.Errorf("%s invalid or duplicate entry %q", name, f.Name)
			}
			seen[f.Name] = true
		}
		return z, nil
	}
	t, err := read("trash")
	if err != nil {
		return nil, err
	}
	s, err := read("schema")
	if err != nil {
		return nil, err
	}
	d, err := read("dictionarry")
	if err != nil {
		return nil, err
	}
	ts, err := trash.Read(t, manifest["trash"].Revision)
	if err != nil {
		return nil, err
	}
	ds, err := dictionarry.Read(s, d, manifest["dictionarry"].Revision)
	if err != nil {
		return nil, err
	}
	return []guide.Snapshot{ts, ds}, nil
}

// Fingerprints is intentionally a Curator regression baseline, not an upstream
// compatibility oracle. Each imported item is individually named and hashed,
// so changes to score sets, conditions, profiles, lineage and omissions are
// visible even when the number of formats remains constant.
func Fingerprints(snapshots []guide.Snapshot) (map[string]string, error) {
	result := map[string]string{}
	for _, s := range snapshots {
		items, err := s.Items()
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			key := strings.Join([]string{string(s.Guide), string(item.App), string(item.Kind), item.ID}, "/")
			if _, ok := result[key]; ok {
				return nil, fmt.Errorf("duplicate item %s", key)
			}
			result[key] = digest(item.Content)
		}
		problems := make([]string, 0, len(s.Problems))
		for _, problem := range s.Problems {
			b, err := json.Marshal(problem)
			if err != nil {
				return nil, err
			}
			problems = append(problems, string(b))
		}
		slices.Sort(problems)
		b, err := json.Marshal(problems)
		if err != nil {
			return nil, err
		}
		result[string(s.Guide)+"/problems"] = digest(b)
		result[string(s.Guide)+"/revision"] = s.Revision
	}
	return result, nil
}
