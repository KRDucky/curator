package compatcheck

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const fixtureRoot = "../../testdata/compat"

func TestPinnedGuideFingerprints(t *testing.T) {
	snapshots, err := Load(fixtureRoot)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Fingerprints(snapshots)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(fixtureRoot, "importer-fingerprints.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]string
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("changed/missing %s: got %s want %s", key, got[key], value)
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("unexpected item %s", key)
		}
	}
	t.Logf("verified %d individually pinned items/metadata in both guides", len(want))
}
