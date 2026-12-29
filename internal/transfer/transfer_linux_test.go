package transfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func seed(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "source")
	must(t, os.WriteFile(p, []byte("sample"), 0644))
	stamp := time.Unix(1723456789, 123456789)
	must(t, os.Chtimes(p, stamp, stamp))
	return p
}
func content(t *testing.T, p string) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil || string(b) != "sample" {
		t.Fatalf("content %q, %v", b, err)
	}
}

func TestPlacement(t *testing.T) {
	for _, method := range []Method{Copy, Hardlink, Move} {
		t.Run(string(method), func(t *testing.T) {
			src, root := seed(t), t.TempDir()
			orig, err := os.Stat(src)
			must(t, err)
			target := "show/season/file"
			result, err := Put(t.Context(), src, root, target, method)
			must(t, err)
			path := filepath.Join(root, target)
			content(t, path)
			st, err := os.Stat(path)
			must(t, err)
			if st.Size() != result.Size || !st.ModTime().Equal(result.ModifiedAt) || !orig.ModTime().Equal(st.ModTime()) || result.Method != method || os.SameFile(orig, st) == (method == Copy) {
				t.Fatal(result)
			}
			if method == Move {
				if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			} else {
				content(t, src)
			}
			other := seed(t)
			if _, err := Put(t.Context(), other, root, target, method); !errors.Is(err, ErrExists) {
				t.Fatal(err)
			}
			content(t, other)
			content(t, path)
			must(t, Rename(t.Context(), root, target, "prev/old"))
			if err := Rename(t.Context(), root, "prev/old", "prev/old"); !errors.Is(err, ErrExists) {
				t.Fatal(err)
			}
			must(t, Rename(t.Context(), root, "prev/old", "restored"))
			content(t, filepath.Join(root, "restored"))
		})
	}
}
func TestConfined(t *testing.T) {
	src, root, out := seed(t), t.TempDir(), t.TempDir()
	must(t, os.Symlink(out, filepath.Join(root, "link")))
	for _, target := range []string{"link/file", "link/nested/file", "../escape", "/absolute", "foo/../bar", "."} {
		if _, err := Put(t.Context(), src, root, target, Move); err == nil {
			t.Fatal(target)
		}
		content(t, src)
	}
	if rows, err := os.ReadDir(out); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	must(t, os.Symlink("gone", filepath.Join(root, "dangling")))
	if _, err := Put(t.Context(), src, root, "dangling", Copy); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	must(t, unix.Mkfifo(filepath.Join(root, "fifo"), 0600))
	for _, path := range []string{"link", "fifo", "dangling", "."} {
		if _, err := Put(t.Context(), filepath.Join(root, path), root, "target", Move); !errors.Is(err, ErrNotRegular) {
			t.Fatal(path, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Put(ctx, src, root, "target", Move); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	content(t, src)
}
func TestConcurrent(t *testing.T) {
	root, src := t.TempDir(), seed(t)
	done := make(chan error, 12)
	for range cap(done) {
		go func() { _, err := Put(t.Context(), src, root, "file", Copy); done <- err }()
	}
	wins := 0
	for range cap(done) {
		err := <-done
		if err == nil {
			wins++
		} else if !errors.Is(err, ErrExists) {
			t.Error(err)
		}
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 1 || wins != 1 {
		t.Fatal(files, wins, err)
	}
}
func TestCleanup(t *testing.T) {
	root := t.TempDir()
	file := func(c string) string { return filepath.Join(root, prefix+strings.Repeat(c, 32)+".part") }
	must(t, os.WriteFile(file("a"), nil, 0600))
	must(t, os.WriteFile(file("z"), nil, 0600))
	must(t, os.Symlink(file("z"), file("b")))
	lock, err := os.Create(file("c"))
	must(t, err)
	must(t, unix.Flock(fd(lock), unix.LOCK_EX))
	for i := range 2 {
		n, err := Cleanup(t.Context(), root, ".")
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if i == 0 {
			must(t, lock.Close())
		}
	}
	rows, err := os.ReadDir(root)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
}

func TestDifferentMount(t *testing.T) {
	mount := os.Getenv("CURATOR_TEST_OTHER_MOUNT")
	if mount == "" {
		t.Skip("set CURATOR_TEST_OTHER_MOUNT to another writable mount")
	}
	root, err := os.MkdirTemp(mount, "curator-placement-*")
	must(t, err)
	defer os.RemoveAll(root)
	src := seed(t)
	if _, err := Put(t.Context(), src, root, "file", Hardlink); !errors.Is(err, ErrCrossDevice) {
		t.Fatal(err)
	}
	content(t, src)
	_, err = Put(t.Context(), src, root, "file", Move)
	must(t, err)
	content(t, filepath.Join(root, "file"))
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestFullMount(t *testing.T) {
	mount := os.Getenv("CURATOR_TEST_SMALL_MOUNT")
	if mount == "" {
		t.Skip("needs disposable 1 MiB filesystem")
	}
	root, err := os.MkdirTemp(mount, "curator-full-*")
	must(t, err)
	defer os.RemoveAll(root)
	src := seed(t)
	must(t, os.Truncate(src, 2<<20))
	if _, err := Put(t.Context(), src, root, "file", Move); !errors.Is(err, unix.ENOSPC) {
		t.Fatal(err)
	}
	st, err := os.Stat(src)
	if err != nil || st.Size() != 2<<20 {
		t.Fatal(st, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestSourceLeft(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires unprivileged test process")
	}
	src, root := seed(t), t.TempDir()
	dir := filepath.Dir(src)
	must(t, os.Chmod(dir, 0500))
	defer os.Chmod(dir, 0700)
	result, err := Put(t.Context(), src, root, "file", Move)
	if !errors.Is(err, ErrSourceLeft) || result.Size != 6 {
		t.Fatal(result, err)
	}
	content(t, src)
	content(t, filepath.Join(root, "file"))
}

func TestLinkErrors(t *testing.T) {
	for _, e := range []error{unix.EXDEV, unix.EPERM, unix.EOPNOTSUPP, unix.ENOSYS, unix.EMLINK} {
		if err := linkError(e); !errors.Is(err, ErrHardlinkUnavailable) || !errors.Is(err, e) {
			t.Fatal(err)
		}
	}
	for _, e := range []error{unix.EEXIST, unix.EIO, unix.ENOSPC, nil} {
		if linkError(e) != e {
			t.Fatal(e)
		}
	}
}

func TestSharedGroup(t *testing.T) {
	source := os.Getenv("CURATOR_TEST_SHARED_FILE")
	if source == "" {
		t.Skip("requires disposable downloader-owned fixture")
	}
	root := filepath.Dir(source)
	_, err := Put(t.Context(), source, root, "linked", Hardlink)
	if !errors.Is(err, ErrHardlinkUnavailable) {
		t.Fatal(err)
	}
	result, err := Put(t.Context(), source, root, "moved", Move)
	must(t, err)
	data, err := os.ReadFile(filepath.Join(root, "moved"))
	must(t, err)
	if string(data) != "sample" || result.Method != Move {
		t.Fatal(result)
	}
	if _, err = os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
