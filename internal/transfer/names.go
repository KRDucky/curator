package transfer

import (
	"os"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// SameName reports whether two names are one on a filesystem that ignores
// case, as Windows, a Mac or a network share does.
func SameName(a, b string) bool {
	return strings.EqualFold(norm.NFC.String(a), norm.NFC.String(b))
}

// Listed reports whether a folder has an entry written exactly so. Looking the
// name up says yes to any case on some filesystems.
func Listed(dir, name string) bool {
	d, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	return err == nil && slices.Contains(names, name)
}

// OnlyCase reports that a file is in its own way, since its new name only has
// other capitals. Where both names exist, they are two files or links.
func OnlyCase(dir, from, to string) bool {
	return SameName(from, to) && Listed(dir, from) && !Listed(dir, to)
}
