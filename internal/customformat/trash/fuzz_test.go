package trash

import (
	"testing"
	"testing/fstest"

	"github.com/KRDucky/curator/internal/customformat"
)

// Exercise whole-guide decoding, not just the Arr condition JSON codec.
// Seeds cover each guide document kind while other fixture files stay valid.
func FuzzTRaSHGuideDocuments(f *testing.F) {
	paths := []string{
		"metadata.json", "sonarr/custom/formats/a.json",
		"sonarr/custom/profiles.json", "sonarr/custom/categories.json",
		"sonarr/custom/groups.json", "sonarr/custom/sizes.json",
		"sonarr/custom/conflicts.json", "radarr/custom/formats/a.json",
		"radarr/custom/profiles.json", "radarr/custom/categories.json",
		"radarr/custom/groups.json", "radarr/custom/sizes.json",
		"radarr/custom/conflicts.json",
	}
	// fixture uses only the standard JSON encoder. Use its generated valid
	// documents as seeds via a test helper shared with ordinary tests.
	src := fixture(f)
	for i, path := range paths {
		f.Add(uint8(i), src[path].Data)
	}
	f.Fuzz(func(t *testing.T, choice uint8, raw []byte) {
		if len(raw) > 64<<10 {
			t.Skip("bounded fuzz document")
		}
		files := fixture(t)
		files[paths[int(choice)%len(paths)]] = &fstest.MapFile{Data: raw}
		s, err := Read(files, "fuzz")
		if err != nil {
			if s.Revision != "" {
				t.Fatal("failed read returned a partial revision")
			}
			return
		}
		if s.Guide != customformat.TRaSH || s.Revision != "fuzz" {
			t.Fatal("incorrect snapshot provenance")
		}
		if err := s.Validate(); err != nil {
			t.Fatalf("accepted invalid snapshot: %v", err)
		}
	})
}
