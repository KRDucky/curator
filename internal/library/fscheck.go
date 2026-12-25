package library

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// FolderCheck is what Curator found about a folder, for the Files screen
// and setup checks.
type FolderCheck struct {
	Path     string
	Resolved string // with symlinks resolved; "" if it doesn't exist
	Exists   bool
	IsDir    bool
	Writable bool
	// Volume is the mount point the folder sits on inside the container,
	// such as /data; "" if unknown.
	Volume     string
	FreeBytes  uint64
	TotalBytes uint64
	// Problems are what's wrong, as sentences with the fix. Empty when the
	// folder is usable.
	Problems []string
}

// mountinfo is read for volumes; a variable so tests can point it elsewhere.
var mountinfo = "/proc/self/mountinfo"

// CheckFolder reports on a folder: whether it exists and is writable, the
// volume it's on and its free space.
func CheckFolder(p string) FolderCheck {
	c := FolderCheck{Path: p}
	exists, dir, err := statDir(p)
	if err != nil {
		c.Problems = append(c.Problems, fmt.Sprintf("Curator can't read %s: %v", p, err))
		return c
	}
	c.Exists, c.IsDir = exists, dir
	switch {
	case !exists:
		c.Problems = append(c.Problems, fmt.Sprintf("%s doesn't exist in the container. Create it, or mount the folder in your compose file", p))
		return c
	case !dir:
		c.Problems = append(c.Problems, fmt.Sprintf("%s is a file, not a folder", p))
		return c
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		c.Resolved = r
	} else {
		c.Resolved = p
	}
	c.Writable = canWrite(c.Resolved)
	if !c.Writable {
		c.Problems = append(c.Problems, fmt.Sprintf("Curator can't write to %s. Give the folder to the user Curator runs as (PUID and PGID in your compose file), or remove :ro from its volume", p))
	}
	c.Volume = volumeOf(c.Resolved)
	var st unix.Statfs_t
	if err := unix.Statfs(c.Resolved, &st); err == nil {
		c.FreeBytes = st.Bavail * uint64(st.Bsize)
		c.TotalBytes = st.Blocks * uint64(st.Bsize)
	}
	return c
}

// canWrite tries to create and remove a file in dir. Unlike access(2) it
// also sees read-only mounts and ACLs.
func canWrite(dir string) bool {
	f, err := os.CreateTemp(dir, ".curator-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name) == nil
}

// HardlinksWork tests whether a file in from can be hardlinked into to, by
// doing it with an empty file and cleaning up. Hardlinks need one filesystem
// and, on Linux, one mount: two volumes from the same disk still fail.
// It returns the reason when they don't work.
func HardlinksWork(from, to string) (bool, string) {
	src, err := os.CreateTemp(from, ".curator-link-check-*")
	if err != nil {
		return false, fmt.Sprintf("Curator can't write to %s to test hardlinks: %v", from, err)
	}
	srcName := src.Name()
	_ = src.Close()
	defer os.Remove(srcName)

	var b [8]byte
	_, _ = rand.Read(b[:])
	dst := filepath.Join(to, ".curator-link-check-"+hex.EncodeToString(b[:]))
	err = os.Link(srcName, dst)
	if err == nil {
		_ = os.Remove(dst)
		return true, ""
	}
	if errors.Is(err, syscall.EXDEV) {
		return false, fmt.Sprintf("%s and %s are different volumes, so imports between them are copied, which is slower and uses double the space. Mount both from one host folder in your compose file, e.g. - /mnt/tank:/data, and use /data/... paths", from, to)
	}
	if errors.Is(err, fs.ErrPermission) {
		return false, fmt.Sprintf("Curator may not create hardlinks from %s into %s: %v", from, to, err)
	}
	return false, fmt.Sprintf("hardlinking from %s into %s failed: %v", from, to, err)
}

// volumeOf returns the mount point p sits on: the longest mount point in
// mountinfo that p is under.
func volumeOf(p string) string {
	f, err := os.Open(mountinfo)
	if err != nil {
		return ""
	}
	defer f.Close()
	best := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		// id parent major:minor root mount-point options ...
		fields := strings.Fields(sc.Text())
		if len(fields) < 5 {
			continue
		}
		mp := unescapeMount(fields[4])
		if within(p, mp) || mp == "/" {
			if len(mp) > len(best) {
				best = mp
			}
		}
	}
	return best
}

// unescapeMount undoes mountinfo's octal escapes (\040 for a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
