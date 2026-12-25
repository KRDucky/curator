package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanFolder(t *testing.T) {
	ok := map[string]string{
		"/data/tv":        "/data/tv",
		"/data/tv/":       "/data/tv",
		"/data//tv/./":    "/data/tv",
		"/data/My Shows":  "/data/My Shows",
		"/data/アニメ":       "/data/アニメ",
		"/data/tv (2024)": "/data/tv (2024)",
	}
	for in, want := range ok {
		got, err := CleanFolder(in)
		if err != nil || got != want {
			t.Errorf("CleanFolder(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := map[string]string{
		"":                              "enter a folder path",
		"   ":                           "enter a folder path",
		"data/tv":                       "not an absolute path",
		"/":                             "container's root",
		"//":                            "container's root",
		"/data/../etc":                  `contains ".."`,
		"/data/tv/..":                   `contains ".."`,
		"/data/t\x00v":                  "control characters",
		"/data/tv\n/x":                  "control characters",
		"/" + strings.Repeat("a", 5000): "too long",
	}
	for in, want := range bad {
		_, err := CleanFolder(in)
		r, ok := IsRefused(err)
		if !ok || !strings.Contains(r.Reason, want) {
			t.Errorf("CleanFolder(%q) error = %v; want a refusal containing %q", in, err, want)
		}
	}
}

func TestConfiner(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "tv")
	outside := filepath.Join(base, "etc")
	for _, d := range []string{filepath.Join(root, "Show"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A symlink inside the root folder that leads out of it, and one that
	// leads from outside into it.
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "Show"), filepath.Join(base, "into")); err != nil {
		t.Fatal(err)
	}
	// The root folder itself reached through a symlink.
	if err := os.Symlink(root, filepath.Join(base, "tv-link")); err != nil {
		t.Fatal(err)
	}
	resolvedRoot, _ := filepath.EvalSymlinks(root)

	c := NewConfiner(filepath.Join(base, "tv-link"))
	allowed := map[string]string{
		root:                                      resolvedRoot,
		filepath.Join(root, "Show"):               filepath.Join(resolvedRoot, "Show"),
		filepath.Join(root, "Show", "new.mkv"):    filepath.Join(resolvedRoot, "Show", "new.mkv"), // doesn't exist yet
		filepath.Join(root, "New Show", "S01"):    filepath.Join(resolvedRoot, "New Show", "S01"), // nor its parent
		filepath.Join(base, "into", "e.mkv"):      filepath.Join(resolvedRoot, "Show", "e.mkv"),   // symlink into the root
		filepath.Join(root, "Show", "..", "Show"): filepath.Join(resolvedRoot, "Show"),
	}
	for in, want := range allowed {
		got, err := c.Check(in)
		if err != nil || got != want {
			t.Errorf("Check(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	refused := map[string]string{
		outside:                                 "outside every root folder",
		filepath.Join(root, "escape", "passwd"): "leads to",
		filepath.Join(root, "..", "etc"):        "outside every root folder",
		root + "-other":                         "outside every root folder", // prefix, not a parent
		"relative/path":                         "not an absolute path",
		"":                                      "empty",
	}
	for in, want := range refused {
		_, err := c.Check(in)
		r, ok := IsRefused(err)
		if !ok || !strings.Contains(r.Reason, want) {
			t.Errorf("Check(%q) error = %v; want a refusal containing %q", in, err, want)
		}
	}

	if _, err := NewConfiner().Check(root); err == nil || !strings.Contains(err.Error(), "no root folders yet") {
		t.Errorf("empty Confiner: error = %v; want one saying there are no root folders", err)
	}
	// A root folder that doesn't exist confines nothing.
	if _, err := NewConfiner(filepath.Join(base, "missing")).Check(filepath.Join(base, "missing", "x")); err == nil {
		t.Error("a missing root folder allowed a path under it")
	}
}
