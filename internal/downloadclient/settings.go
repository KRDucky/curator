package downloadclient

import (
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

// ImportMethod is what happens with a finished download.
type ImportMethod string

const (
	MoveAfterSeeding ImportMethod = "move_after_seeding"
	HardlinkNow      ImportMethod = "hardlink_now" // and clean up after seeding
	MoveNow          ImportMethod = "move_now"     // stops a torrent
	Copy             ImportMethod = "copy"
)

// StopWhen is which goal ends seeding.
type StopWhen string

const (
	Either    StopWhen = "either"
	Both      StopWhen = "both"
	RatioOnly StopWhen = "ratio"
	TimeOnly  StopWhen = "time"
)

// Settings are the user's for a client.
type Settings struct {
	Priority int `json:"priority"` // 1 is tried first
	// Categories are the client's, one per library.
	Categories map[metadata.Library]string `json:"categories"`
	Import     ImportMethod                `json:"import"`

	// For torrents.
	StopWhen    StopWhen `json:"stop_when,omitempty"`
	Ratio       float64  `json:"ratio,omitempty"`
	SeedMinutes int      `json:"seed_minutes,omitempty"`

	Mappings []Mapping `json:"mappings,omitempty"`
}

// Mapping says where Curator sees a folder of the client's.
type Mapping struct {
	Remote string `json:"remote"` // as the client reports it
	Local  string `json:"local"`  // the same folder in Curator's container
}

// DefaultSettings are those a new client starts with.
func DefaultSettings(k Kind) Settings {
	s := Settings{Priority: 1, Import: MoveNow, Categories: map[metadata.Library]string{
		metadata.LibraryTV: "curator-tv", metadata.LibraryAnime: "curator-anime",
		metadata.LibraryMovies: "curator-movies", metadata.LibraryAnimeMovies: "curator-animemovies",
	}}
	if k.Protocol() == profile.Torrent {
		s.Import, s.StopWhen, s.Ratio, s.SeedMinutes = MoveAfterSeeding, Either, 1, 72*60
	}
	return s
}

const maxMappings = 50

// check returns the settings tidied, or what is wrong with them.
func (s Settings) check(k Kind) (Settings, error) {
	if s.Priority < 1 || s.Priority > 50 {
		return s, refuse("the priority goes from 1 to 50")
	}
	s.Categories = maps.Clone(s.Categories)
	for _, l := range metadata.Libraries {
		c := strings.TrimSpace(s.Categories[l])
		if c == "" {
			return s, refuse("every library needs a category")
		}
		if len(c) > 100 || strings.ContainsAny(c, `/\*,|"<>:?`) || strings.IndexFunc(c, unicode.IsControl) >= 0 {
			return s, refuse("the category %q can't be used; keep to letters, digits, spaces and dashes", clean(c))
		}
		s.Categories[l] = c
	}
	if len(s.Categories) != len(metadata.Libraries) {
		return s, refuse("there is a category for a library that doesn't exist")
	}
	if k.Protocol() == profile.Torrent {
		if !slices.Contains([]ImportMethod{MoveAfterSeeding, HardlinkNow, MoveNow, Copy}, s.Import) {
			return s, refuse("unknown import method %q", string(s.Import))
		}
		if !slices.Contains([]StopWhen{Either, Both, RatioOnly, TimeOnly}, s.StopWhen) {
			return s, refuse("unknown seeding goal %q", string(s.StopWhen))
		}
		if s.StopWhen != TimeOnly && !(s.Ratio > 0 && s.Ratio < 1000) {
			return s, refuse("use a ratio above 0 and below 1000, or stop seeding by time only")
		}
		if s.StopWhen != RatioOnly && (s.SeedMinutes < 1 || s.SeedMinutes > 10*365*24*60) {
			return s, refuse("seed for at least a minute and at most ten years, or stop seeding by ratio only")
		}
	} else {
		if s.Import != MoveNow && s.Import != Copy {
			return s, refuse("Usenet downloads aren't seeded: move or copy them")
		}
		s.StopWhen, s.Ratio, s.SeedMinutes = "", 0, 0
	}
	if len(s.Mappings) > maxMappings {
		return s, refuse("at most %d path mappings", maxMappings)
	}
	seen := map[string]bool{}
	s.Mappings = slices.Clone(s.Mappings)
	for i, m := range s.Mappings {
		remote, err := parseRemote(m.Remote)
		if err != nil {
			return s, err
		}
		local, err := parseRemote(m.Local)
		if err != nil {
			return s, err
		}
		if local.windows || local.path == "/" {
			return s, refuse("the path in Curator must be a folder inside its container, such as /data/torrents")
		}
		if key := remote.key(); seen[key] {
			return s, refuse("%s is mapped twice", clean(m.Remote))
		} else {
			seen[key] = true
		}
		s.Mappings[i] = Mapping{Remote: remote.path, Local: local.path}
	}
	return s, nil
}

// SeededEnough reports whether a torrent has met the user's seeding goal.
func (s Settings) SeededEnough(it Item) bool {
	ratio := it.Ratio >= s.Ratio
	long := it.Seeded >= time.Duration(s.SeedMinutes)*time.Minute
	switch s.StopWhen {
	case Both:
		return ratio && long
	case RatioOnly:
		return ratio
	case TimeOnly:
		return long
	}
	return ratio || long
}

// Local is where Curator sees a path the client reported: the longest mapping
// that holds it applies. Without one it's refused, even if both see the same
// path: a client can report any, and the mappings say where Curator may go.
func (s Settings) Local(remote string) (string, error) {
	p, err := parseRemote(remote)
	if err != nil {
		return "", err
	}
	best, rest := Mapping{}, ""
	for _, m := range s.Mappings {
		from, err := parseRemote(m.Remote)
		if err != nil || from.windows != p.windows || len(from.path) <= len(best.Remote) && best.Remote != "" {
			continue
		}
		if r, ok := p.under(from); ok {
			best, rest = Mapping{Remote: from.path, Local: m.Local}, r
		}
	}
	if best.Remote != "" {
		return strings.TrimRight(best.Local, "/") + rest, nil
	}
	if p.windows {
		return "", refuse("%s is a Windows path; add a path mapping that says where Curator sees that folder", clean(remote))
	}
	return "", refuse("%s isn't in a folder that the client has a path mapping for. Add one for the client's download folder, even if Curator sees it at the same path", clean(remote))
}

// remotePath is an absolute path of another machine, with forward slashes and
// none at the end.
type remotePath struct {
	path    string
	windows bool // letter case doesn't matter
}

func parseRemote(s string) (remotePath, error) {
	p := remotePath{path: s}
	if len(s) > 4096 || strings.ContainsRune(s, 0) {
		return p, refuse("the path is too long or has a NUL character")
	}
	drive := len(s) >= 2 && s[1] == ':' && (s[0]|0x20) >= 'a' && (s[0]|0x20) <= 'z'
	if drive || strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, "//") { // qBittorrent writes shares with slashes
		p.windows = true
		p.path = strings.ReplaceAll(s, `\`, "/")
	}
	if !p.windows && !strings.HasPrefix(s, "/") || drive && !strings.HasPrefix(p.path[2:], "/") {
		return p, refuse("%q isn't a full path", clean(s))
	}
	prefix := ""
	if p.windows && !drive {
		prefix = "/" // of a share, \\nas\share
	}
	var parts []string
	for _, part := range strings.Split(p.path, "/") {
		switch part {
		case "", ".":
		case "..":
			return p, refuse("%q has \"..\" in it; use the folder's full path", clean(s))
		default:
			parts = append(parts, part)
		}
	}
	p.path = strings.Join(parts, "/")
	if !drive {
		p.path = prefix + "/" + p.path
	}
	return p, nil
}

func (p remotePath) key() string {
	if p.windows {
		return strings.ToLower(p.path)
	}
	return p.path
}

// under returns what follows base in p, starting with a slash unless empty.
func (p remotePath) under(base remotePath) (string, bool) {
	if base.path == "/" {
		return p.path, true
	}
	n := len(base.path)
	if len(p.path) < n || len(p.path) > n && p.path[n] != '/' {
		return "", false
	}
	same := p.path[:n] == base.path || p.windows && strings.EqualFold(p.path[:n], base.path)
	return p.path[n:], same
}
