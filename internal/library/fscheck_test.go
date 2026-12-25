package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckFolder(t *testing.T) {
	dir := t.TempDir()
	c := CheckFolder(dir)
	if !c.Exists || !c.IsDir || !c.Writable || len(c.Problems) != 0 {
		t.Errorf("CheckFolder(temp dir) = %+v; want an existing, writable folder with no problems", c)
	}
	if c.TotalBytes == 0 {
		t.Errorf("CheckFolder(temp dir) reported no disk size: %+v", c)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("CheckFolder left files behind: %v", entries)
	}

	missing := CheckFolder(filepath.Join(dir, "nope"))
	if missing.Exists || len(missing.Problems) != 1 || !strings.Contains(missing.Problems[0], "doesn't exist") {
		t.Errorf("CheckFolder(missing) = %+v", missing)
	}

	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if c := CheckFolder(file); c.IsDir || len(c.Problems) != 1 || !strings.Contains(c.Problems[0], "is a file") {
		t.Errorf("CheckFolder(file) = %+v", c)
	}

	if os.Geteuid() != 0 { // root writes anywhere
		ro := filepath.Join(dir, "ro")
		if err := os.Mkdir(ro, 0o555); err != nil {
			t.Fatal(err)
		}
		if c := CheckFolder(ro); c.Writable || len(c.Problems) != 1 || !strings.Contains(c.Problems[0], "can't write") {
			t.Errorf("CheckFolder(read-only) = %+v", c)
		}
	}
}

func TestHardlinksWork(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, d := range []string{a, b} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if ok, why := HardlinksWork(a, b); !ok {
		t.Errorf("HardlinksWork in one temp dir = false, %q", why)
	}
	for _, d := range []string{a, b} {
		if entries, _ := os.ReadDir(d); len(entries) != 0 {
			t.Errorf("HardlinksWork left files in %s: %v", d, entries)
		}
	}
	if ok, why := HardlinksWork(filepath.Join(dir, "missing"), b); ok || why == "" {
		t.Errorf("HardlinksWork from a missing folder = %v, %q", ok, why)
	}
	// /proc is a different filesystem from any temp dir.
	if ok, why := HardlinksWork(a, "/proc"); ok || why == "" {
		t.Errorf("HardlinksWork into /proc = %v, %q", ok, why)
	}
}

func TestVolumeOf(t *testing.T) {
	f := filepath.Join(t.TempDir(), "mountinfo")
	data := `22 1 0:21 / / rw - overlay overlay rw
30 22 0:40 /tank/media /data rw - zfs tank/media rw
31 22 0:41 /tank/media/tv /data/tv rw - zfs tank/media/tv rw
32 22 0:42 /x /data/my\040shows rw - zfs tank/x rw
33 22 0:43 /y /database rw - zfs tank/y rw
`
	if err := os.WriteFile(f, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	old := mountinfo
	mountinfo = f
	t.Cleanup(func() { mountinfo = old })

	cases := map[string]string{
		"/data/tv/Show":      "/data/tv",
		"/data/tv":           "/data/tv",
		"/data/movies":       "/data",
		"/data/my shows/x":   "/data/my shows",
		"/database/x":        "/database",
		"/datax":             "/",
		"/config/secret.key": "/",
	}
	for in, want := range cases {
		if got := volumeOf(in); got != want {
			t.Errorf("volumeOf(%q) = %q; want %q", in, got, want)
		}
	}
	mountinfo = filepath.Join(t.TempDir(), "missing")
	if got := volumeOf("/data"); got != "" {
		t.Errorf("volumeOf without mountinfo = %q; want \"\"", got)
	}
}

func TestUnescapeMount(t *testing.T) {
	cases := map[string]string{
		`/data/my\040shows`: "/data/my shows",
		`/a\134b`:           `/a\b`,
		`/tail\04`:          `/tail\04`,
		`/plain`:            "/plain",
	}
	for in, want := range cases {
		if got := unescapeMount(in); got != want {
			t.Errorf("unescapeMount(%q) = %q; want %q", in, got, want)
		}
	}
}
