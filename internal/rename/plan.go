package rename

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/KRDucky/curator/internal/library"
)

// file is something in a title's folder, by its path inside it.
type file struct {
	Path    string
	Special bool // a link, a socket: anything but a regular file
}

// move is what happens to a file, or why nothing does. Paths are inside the
// title's folder.
type move struct{ Was, Path, Problem string }

// maxName is what a file system takes, in bytes.
const maxName = 255

// planFiles says how the files of a title get their new names, in an order in
// which each name is free when its turn comes. want has the new path of each
// video in the library. What is named after a video goes with it, or neither
// goes. The rest of a folder comes along if all its videos go to one other.
func planFiles(files []file, want map[string]string) []move {
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.Path, b.Path) })
	p := planner{at: map[string][]string{}, group: map[string]*group{}}
	there := map[string]file{}
	for _, f := range files {
		there[f.Path] = f
		p.at[fold(f.Path)] = append(p.at[fold(f.Path)], f.Path)
	}
	for _, was := range slices.Sorted(maps.Keys(want)) {
		g := &group{lead: was}
		f, ok := there[was]
		switch {
		case !ok:
			g.problem = "it isn't there any more"
		case f.Special && want[was] != was:
			g.problem = "it's a link or another special file, which Curator doesn't rename"
		}
		g.moves = []move{{Was: was, Path: want[was]}}
		p.groups, p.group[was] = append(p.groups, g), g
	}
	var rest []file
	for _, f := range files {
		if p.group[f.Path] != nil {
			continue
		}
		owner := ownerOf(f.Path, files)
		g := p.group[owner]
		if g == nil {
			rest = append(rest, f)
			continue
		}
		p.group[f.Path] = g
		if to := want[owner]; to != owner && g.problem == "" {
			m := move{Was: f.Path, Path: stem(to) + strings.TrimPrefix(f.Path, stem(owner))}
			switch {
			case f.Special:
				g.problem = f.Path + " is a link or another special file, which Curator doesn't rename"
			case len(path.Base(m.Path)) > maxName:
				g.problem = fmt.Sprintf("the new name of %s would be too long", f.Path)
			}
			g.moves = append(g.moves, m)
		}
	}
	p.settle()
	// Only now is it known which videos do go.
	if p.follow(rest, files) {
		p.settle()
	}
	return p.ordered()
}

// group is a video and what is named after it, or a single other file.
type group struct {
	lead    string
	moves   []move
	problem string
	other   bool // not a video's; these go last
}

func (g *group) goes() bool { return g.problem == "" && g.moves[0].Was != g.moves[0].Path }

type planner struct {
	at     map[string][]string // the files there are, by folded path: a.mkv and A.mkv may both be
	groups []*group
	group  map[string]*group // of each file
}

// follow has the other files of a folder go where all its videos go.
func (p *planner) follow(rest, files []file) (any bool) {
	to := map[string]string{} // of a folder; "" is nowhere
	// A folder with only videos that aren't the library's, such as extras,
	// goes along with the one it is in.
	ours := map[string]bool{}
	for _, f := range files {
		if library.IsVideo(f.Path) && p.group[f.Path] != nil {
			ours[path.Dir(f.Path)] = true
		}
	}
	for _, f := range files {
		if !library.IsVideo(f.Path) || !ours[path.Dir(f.Path)] {
			continue
		}
		dir, new := path.Dir(f.Path), ""
		if g := p.group[f.Path]; g != nil && g.goes() {
			new = path.Dir(g.moves[0].Path)
		}
		if was, ok := to[dir]; ok && was != new {
			new = ""
		}
		to[dir] = new
	}
	for _, f := range rest {
		for dir := path.Dir(f.Path); dir != "."; dir = path.Dir(dir) {
			new, ok := to[dir]
			if !ok {
				continue
			}
			if new != "" && new != dir {
				g := &group{lead: f.Path, other: true, moves: []move{{Was: f.Path, Path: path.Join(new, strings.TrimPrefix(f.Path, dir+"/"))}}}
				if f.Special {
					g.problem = "it's a link or another special file, which Curator doesn't rename"
				}
				p.groups, p.group[f.Path], any = append(p.groups, g), g, true
			}
			break
		}
	}
	return any
}

// settle finds what can't go. Each one that stays may be in the way of others,
// so it looks until nothing changes.
func (p *planner) settle() {
	for changed := true; changed; {
		changed = false
		// Who is where in the end.
		final := map[string][]string{}
		folder := map[string]string{} // folded folder to a file in it
		put := func(was, at string) {
			final[fold(at)] = append(final[fold(at)], was)
			for d := path.Dir(at); d != "."; d = path.Dir(d) {
				folder[fold(d)] = was
			}
		}
		moving := map[string]bool{}
		for _, g := range p.groups {
			if g.goes() {
				for _, m := range g.moves {
					moving[m.Was] = true
					put(m.Was, m.Path)
				}
			}
		}
		for _, same := range p.at {
			for _, f := range same {
				if !moving[f] {
					put(f, f)
				}
			}
		}
		// All of a round are judged by the same picture, so that the order of
		// the groups doesn't matter.
		found := map[*group]string{}
		for _, g := range p.groups {
			if !g.goes() {
				continue
			}
			for _, m := range g.moves {
				if why := p.blocked(m, final, folder, moving); why != "" {
					found[g] = why
					break
				}
			}
		}
		if len(found) == 0 {
			found = p.circles()
		}
		for g, why := range found {
			g.problem, changed = why, true
		}
	}
}

func (p *planner) blocked(m move, final map[string][]string, folder map[string]string, moving map[string]bool) string {
	others := slices.DeleteFunc(slices.Clone(final[fold(m.Path)]), func(f string) bool { return f == m.Was })
	slices.Sort(others)
	for _, o := range others {
		if !moving[o] {
			return fmt.Sprintf("there is a file named %s already", o)
		}
	}
	if len(others) > 0 {
		return fmt.Sprintf("%s would get the same name, %s", others[0], m.Path)
	}
	// A name is a file's or a folder's, also while the others still move.
	if folder[fold(m.Path)] != "" {
		return m.Path + " is a folder"
	}
	for d := path.Dir(m.Path); d != "."; d = path.Dir(d) {
		if f := p.at[fold(d)]; len(f) > 0 {
			return f[0] + " is a file, and has to be a folder"
		}
		if len(final[fold(d)]) > 0 {
			return d + " would be a file, and has to be a folder"
		}
	}
	for f := range p.at {
		if strings.HasPrefix(f, fold(m.Path)+"/") {
			return m.Path + " is a folder"
		}
	}
	return ""
}

// waits lists the groups that have to go before g: those with a file where one
// of g's goes.
func (p *planner) waits(g *group) (out []*group) {
	for _, m := range g.moves {
		for _, f := range p.at[fold(m.Path)] {
			if o := p.group[f]; o != nil && o != g && !slices.Contains(out, o) {
				out = append(out, o)
			}
		}
	}
	return out
}

// circles finds the groups that wait for themselves.
func (p *planner) circles() map[*group]string {
	out := map[*group]string{}
	for _, g := range p.groups {
		if !g.goes() {
			continue
		}
		var seen []*group
		var reach func(o *group) bool
		reach = func(o *group) bool {
			for _, next := range p.waits(o) {
				if next == g {
					return true
				}
				if !slices.Contains(seen, next) {
					seen = append(seen, next)
					if reach(next) {
						return true
					}
				}
			}
			return false
		}
		if reach(g) {
			out[g] = fmt.Sprintf("it would trade names with %s; rename one of them by hand first", p.waits(g)[0].lead)
		} else if p.within(g) {
			out[g] = "its files would trade names among themselves; rename one of them by hand first"
		}
	}
	return out
}

// within reports whether a file of a group goes where another one of it still
// is. The files of a group go in one order, so this can't be sorted out.
func (p *planner) within(g *group) bool {
	for _, m := range g.moves {
		for _, f := range p.at[fold(m.Path)] {
			if f != m.Was && p.group[f] == g {
				return true
			}
		}
	}
	return false
}

func (p *planner) ordered() (out []move) {
	slices.SortStableFunc(p.groups, func(a, b *group) int {
		if a.other != b.other {
			return cmp.Compare(btoi(a.other), btoi(b.other))
		}
		return strings.Compare(a.lead, b.lead)
	})
	done := map[*group]bool{}
	var add func(g *group)
	add = func(g *group) {
		if done[g] {
			return
		}
		done[g] = true
		if !g.goes() {
			if g.problem != "" {
				out = append(out, move{Was: g.lead, Path: g.moves[0].Path, Problem: g.problem})
			}
			return
		}
		for _, o := range p.waits(g) {
			add(o)
		}
		out = append(out, g.moves...)
	}
	for _, g := range p.groups {
		add(g)
	}
	return out
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// fold makes the names alike that Windows, a Mac or a network share takes for
// one.
func fold(p string) string { return strings.ToLower(norm.NFC.String(p)) }

func stem(p string) string { return strings.TrimSuffix(p, path.Ext(p)) }

// ownerOf is the video that a file is named after: "a.en.srt" and "a-thumb.jpg"
// are after "a.mkv". The longest name wins.
func ownerOf(name string, files []file) (owner string) {
	if library.IsVideo(name) {
		return ""
	}
	for _, v := range files {
		rest, ok := strings.CutPrefix(name, stem(v.Path))
		if ok && library.IsVideo(v.Path) && rest != "" && strings.ContainsAny(rest[:1], ".-_") && !strings.Contains(rest, "/") && len(v.Path) > len(owner) {
			owner = v.Path
		}
	}
	return owner
}
