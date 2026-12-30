package rename

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// outcome writes a plan as "was > path" lines in the order they're done, and
// "was ! reason" for what stays with a problem.
func outcome(have []string, want map[string]string) string {
	var files []file
	for _, h := range have {
		name, link := strings.CutSuffix(h, " @")
		files = append(files, file{Path: name, Special: link})
	}
	var out []string
	for _, m := range planFiles(files, want) {
		if m.Problem != "" {
			out = append(out, m.Was+" ! "+m.Problem)
		} else {
			out = append(out, m.Was+" > "+m.Path)
		}
	}
	return strings.Join(out, "\n")
}

func TestPlanFiles(t *testing.T) {
	for _, c := range []struct {
		name string
		have []string
		want map[string]string
		plan string
	}{
		{"a file with the right name isn't in the plan", []string{"Season 01/a.mkv"}, map[string]string{"Season 01/a.mkv": "Season 01/a.mkv"}, ""},
		{"what is named after a video follows it",
			[]string{"a.mkv", "a.en.forced.srt", "a.nfo", "a-thumb.jpg", "ab.srt", "poster.jpg", "tvshow.nfo"},
			map[string]string{"a.mkv": "Season 01/New.mkv"},
			"a.mkv > Season 01/New.mkv\na-thumb.jpg > Season 01/New-thumb.jpg\na.en.forced.srt > Season 01/New.en.forced.srt\na.nfo > Season 01/New.nfo"},
		{"the longest name owns it",
			[]string{"a.mkv", "a.b.mkv", "a.b.srt"}, map[string]string{"a.mkv": "x.mkv", "a.b.mkv": "y.mkv"},
			"a.b.mkv > y.mkv\na.b.srt > y.srt\na.mkv > x.mkv"},
		{"the rest of a season folder comes along when all its videos go to one",
			[]string{"Season 1/a.mkv", "Season 1/b.mkv", "Season 1/season.nfo", "Season 1/Extras/c.txt", "poster.jpg"},
			map[string]string{"Season 1/a.mkv": "Season 01/a.mkv", "Season 1/b.mkv": "Season 01/b.mkv"},
			"Season 1/a.mkv > Season 01/a.mkv\nSeason 1/b.mkv > Season 01/b.mkv\nSeason 1/Extras/c.txt > Season 01/Extras/c.txt\nSeason 1/season.nfo > Season 01/season.nfo"},
		{"but stays when they go apart",
			[]string{"All/a.mkv", "All/b.mkv", "All/cover.jpg"}, map[string]string{"All/a.mkv": "Season 01/a.mkv", "All/b.mkv": "Season 02/b.mkv"},
			"All/a.mkv > Season 01/a.mkv\nAll/b.mkv > Season 02/b.mkv"},
		{"or when one of them stays",
			[]string{"Season 1/a.mkv", "Season 1/b.mkv", "Season 1/season.nfo"}, map[string]string{"Season 1/a.mkv": "Season 01/a.mkv", "Season 1/b.mkv": "Season 1/b.mkv"},
			"Season 1/a.mkv > Season 01/a.mkv"},
		{"two files can't have one name",
			[]string{"a.mkv", "b.mkv", "a.srt"}, map[string]string{"a.mkv": "x.mkv", "b.mkv": "x.mkv"},
			"a.mkv ! b.mkv would get the same name, x.mkv\nb.mkv ! a.mkv would get the same name, x.mkv"},
		{"nor names that Windows takes for one",
			[]string{"a.mkv", "b.mkv"}, map[string]string{"a.mkv": "x.mkv", "b.mkv": "X.mkv"},
			"a.mkv ! b.mkv would get the same name, x.mkv\nb.mkv ! a.mkv would get the same name, X.mkv"},
		{"nothing is replaced",
			[]string{"a.mkv", "x.mkv"}, map[string]string{"a.mkv": "x.mkv"}, "a.mkv ! there is a file named x.mkv already"},
		{"not by a companion either, and the video stays with it",
			[]string{"a.mkv", "a.srt", "x.srt"}, map[string]string{"a.mkv": "x.mkv"}, "a.mkv ! there is a file named x.srt already"},
		{"a name is free once its file has gone",
			[]string{"1.mkv", "2.mkv", "3.mkv"}, map[string]string{"1.mkv": "2.mkv", "2.mkv": "3.mkv", "3.mkv": "4.mkv"},
			"3.mkv > 4.mkv\n2.mkv > 3.mkv\n1.mkv > 2.mkv"},
		{"unless that one has to stay",
			[]string{"1.mkv", "2.mkv", "3.mkv"}, map[string]string{"1.mkv": "2.mkv", "2.mkv": "3.mkv"},
			"1.mkv ! there is a file named 2.mkv already\n2.mkv ! there is a file named 3.mkv already"},
		{"files that trade names",
			[]string{"1.mkv", "2.mkv"}, map[string]string{"1.mkv": "2.mkv", "2.mkv": "1.mkv"},
			"1.mkv ! it would trade names with 2.mkv; rename one of them by hand first\n2.mkv ! it would trade names with 1.mkv; rename one of them by hand first"},
		{"only capitals change", []string{"season 01/a.mkv"}, map[string]string{"season 01/a.mkv": "Season 01/A.mkv"}, "season 01/a.mkv > Season 01/A.mkv"},
		{"a file where a folder has to be",
			[]string{"a.mkv", "Season 01"}, map[string]string{"a.mkv": "Season 01/a.mkv"}, "a.mkv ! Season 01 is a file, and has to be a folder"},
		{"a link is left alone", []string{"a.mkv @"}, map[string]string{"a.mkv": "b.mkv"}, "a.mkv ! it's a link or another special file, which Curator doesn't rename"},
		{"so is a video whose subtitle is one", []string{"a.mkv", "a.srt @"}, map[string]string{"a.mkv": "b.mkv"}, "a.mkv ! a.srt is a link or another special file, which Curator doesn't rename"},
		{"a file that isn't there any more", nil, map[string]string{"a.mkv": "b.mkv"}, "a.mkv ! it isn't there any more"},
		{"what can't come along says why",
			[]string{"Season 1/a.mkv", "Season 1/season.nfo", "Season 1/x @", "Season 01/season.nfo"}, map[string]string{"Season 1/a.mkv": "Season 01/a.mkv"},
			"Season 1/a.mkv > Season 01/a.mkv\nSeason 1/season.nfo ! there is a file named Season 01/season.nfo already\nSeason 1/x ! it's a link or another special file, which Curator doesn't rename"},
		{"a folder that only begins like a video isn't its companion", []string{"a.mkv", "a-x/b.srt"}, map[string]string{"a.mkv": "b.mkv"}, "a.mkv > b.mkv"},
		{"one name for a file and a folder",
			[]string{"a.mkv", "b.mkv"}, map[string]string{"a.mkv": "x.mkv", "b.mkv": "x.mkv/b.mkv"},
			"a.mkv ! x.mkv is a folder\nb.mkv ! x.mkv would be a file, and has to be a folder"},
		{"a name that is a folder now", []string{"a.mkv", "x.mkv/c.txt"}, map[string]string{"a.mkv": "x.mkv"}, "a.mkv ! x.mkv is a folder"},
		{"or a folder until its files have gone",
			[]string{"a.mkv", "x.mkv/b.mkv"}, map[string]string{"a.mkv": "x.mkv", "x.mkv/b.mkv": "b.mkv"}, "a.mkv ! x.mkv is a folder\nx.mkv/b.mkv > b.mkv"},
		{"extras go along with their season",
			[]string{"Season 1/a.mkv", "Season 1/extras/x.mkv", "Season 1/extras/x.srt"}, map[string]string{"Season 1/a.mkv": "Season 01/a.mkv"},
			"Season 1/a.mkv > Season 01/a.mkv\nSeason 1/extras/x.mkv > Season 01/extras/x.mkv\nSeason 1/extras/x.srt > Season 01/extras/x.srt"},
		{"but not when an unknown video is among the episodes",
			[]string{"Season 1/a.mkv", "Season 1/b.mkv", "Season 1/extras/x.txt"}, map[string]string{"Season 1/a.mkv": "Season 01/a.mkv"},
			"Season 1/a.mkv > Season 01/a.mkv"},
		{"companions in each other's way",
			[]string{"a.mkv", "a-b.srt", "a-b-b.srt"}, map[string]string{"a.mkv": "a-b.mkv"}, "a.mkv ! its files would trade names among themselves; rename one of them by hand first"},
		{"one name in two ways of writing it",
			[]string{"a.mkv", "\u00e9.mkv"}, map[string]string{"a.mkv": "e\u0301.mkv"}, "a.mkv ! there is a file named \u00e9.mkv already"},
		{"a companion's name that gets too long",
			[]string{"a.mkv", "a.en.srt"}, map[string]string{"a.mkv": strings.Repeat("x", 251) + ".mkv"}, "a.mkv ! the new name of a.en.srt would be too long"},
	} {
		if got := outcome(c.have, c.want); got != c.plan {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.plan)
		}
	}
}

// Done in its order, a plan never puts a file where another one is, and
// loses none. The order of the listing doesn't matter.
func FuzzPlanFiles(f *testing.F) {
	f.Add([]byte{0, 1, 1, 2, 2, 0, 3, 5}, byte(0))
	f.Add([]byte{4, 4, 5, 6, 0, 4, 9, 1}, byte(3))
	names := []string{"a.mkv", "b.mkv", "A.mkv", "a.srt", "a.b.mkv", "a.b.srt", "S/a.mkv", "s/b.mkv", "S/x.nfo", "S", "S/a.srt", "T/a.mkv", "T"}
	f.Fuzz(func(t *testing.T, in []byte, turn byte) {
		disk, want := map[string]string{}, map[string]string{}
		var have []string
		for i := 0; i+1 < len(in) && i < 24; i += 2 {
			from, to := names[int(in[i])%len(names)], names[int(in[i+1])%len(names)]
			clash := false
			for d := range disk {
				clash = clash || d == from || strings.HasPrefix(d, from+"/") || strings.HasPrefix(from, d+"/")
			}
			if clash {
				continue
			}
			disk[from], have = from, append(have, from)
			if strings.HasSuffix(from, ".mkv") && strings.HasSuffix(to, ".mkv") {
				want[from] = to
			}
		}
		plan := outcome(have, want)
		if n := len(have); n > 0 {
			k := int(turn) % n
			if other := outcome(append(slices.Clone(have[k:]), have[:k]...), want); other != plan {
				t.Fatalf("the order matters:\n%s\n--\n%s", plan, other)
			}
		}
		files := []file{}
		for _, h := range have {
			files = append(files, file{Path: h})
		}
		for _, m := range planFiles(files, want) {
			if m.Problem != "" {
				continue
			}
			for at := range disk {
				if at != m.Was && (strings.EqualFold(at, m.Path) || strings.HasPrefix(m.Path, at+"/") || strings.HasPrefix(at, m.Path+"/")) {
					t.Fatalf("%s goes to %s, where %s is\n%s", m.Was, m.Path, at, plan)
				}
			}
			if disk[m.Was] == "" {
				t.Fatalf("%s isn't there\n%s", m.Was, plan)
			}
			disk[m.Path] = disk[m.Was]
			if m.Path != m.Was {
				delete(disk, m.Was)
			}
		}
		if len(disk) != len(have) {
			t.Fatal(fmt.Sprint(have, " became ", disk))
		}
	})
}
