package browse

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowseConfined(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "media")
	t.Setenv("CURATOR_BROWSE_ROOTS", root+"/")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(root, 0700))
	must(os.Symlink(base, root+"/escape"))
	must(os.WriteFile(root+"/film.mkv", nil, 0600))
	for _, p := range []string{"/", base, root + "2", root + "/..", root + "/../media", root + "/escape", root + "/escape/media", root + "//", root + "/film.mkv"} {
		if _, err := List(t.Context(), p, "", 0, true); err == nil {
			t.Errorf("allowed %s", p)
		}
	}
	p, err := List(t.Context(), root, "", 0, false)
	must(err)
	if len(p.Entries) != 0 {
		t.Fatal(p)
	}
	p, err = List(t.Context(), root, "MKV", 0, true)
	must(err)
	if len(p.Entries) != 1 || p.Entries[0].Folder {
		t.Fatal(p)
	}
	for i := 0; i <= PageSize; i++ {
		must(os.Mkdir(fmt.Sprintf("%s/dir%d", root, i), 0700))
	}
	p, err = List(t.Context(), root, "dir", 0, false)
	must(err)
	if !p.More || len(p.Entries) != PageSize {
		t.Fatal(p)
	}
	p, err = List(t.Context(), root, "dir", PageSize, false)
	must(err)
	if p.More || len(p.Entries) != 1 {
		t.Fatal(p)
	}
	t.Setenv("CURATOR_BROWSE_ROOTS", root+"/escape")
	if _, err := List(t.Context(), root+"/escape", "", 0, true); err == nil {
		t.Fatal("accepted symlink mount")
	}
}

func TestBrowseNeverListsConfig(t *testing.T) {
	base := t.TempDir()
	t.Setenv("CURATOR_BROWSE_ROOTS", base+":/config:/proc:/")
	cfg := base + "/private"
	t.Setenv("CURATOR_CONFIG_DIR", cfg)
	if err := os.Mkdir(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := List(t.Context(), cfg, "", 0, true); err != ErrOutside {
		t.Fatal(err)
	}
	page, err := List(t.Context(), base, "", 0, true)
	if err != nil || len(page.Entries) != 0 || len(Roots()) != 1 {
		t.Fatal(page, err)
	}
}

func TestBrowseConfigAliasAndExecuteOnlyParent(t *testing.T) {
	base := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	root := base + "/parent/movies"
	must(os.MkdirAll(root+"/private/nested", 0700))
	must(os.Symlink(root+"/private", base+"/config"))
	must(os.Chmod(base+"/parent", 0711))
	t.Cleanup(func() { os.Chmod(base+"/parent", 0700) })
	t.Setenv("CURATOR_CONFIG_DIR", base+"/config")
	t.Setenv("CURATOR_BROWSE_ROOTS", root)
	p, err := List(t.Context(), root, "", 0, true)
	must(err)
	if len(p.Entries) != 0 {
		t.Fatal(p.Entries)
	}
	if _, err := List(t.Context(), root+"/private/nested", "", 0, true); err != ErrOutside {
		t.Fatal(err)
	}
}

func TestBrowseBindMounts(t *testing.T) {
	if os.Getenv("CURATOR_TEST_BINDS") != "1" {
		t.Skip("run web/tests/mounts.sh")
	}
	t.Setenv("CURATOR_BROWSE_ROOTS", "/one:/two:/private-copy")
	t.Setenv("CURATOR_CONFIG_DIR", "/config")
	a, err := List(t.Context(), "/one", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := List(t.Context(), "/two", "", 0, false)
	if err != nil || a.Device != b.Device || a.MountID == 0 || a.MountID == b.MountID {
		t.Fatal(a, b, err)
	}
	if _, err := List(t.Context(), "/private-copy", "", 0, false); err != ErrOutside {
		t.Fatal(err)
	}
}
