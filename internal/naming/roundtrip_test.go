package naming_test

import (
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/naming"
	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/probe"
)

// What a preset writes says the same to Curator when it reads it: a lost
// database, or another program, finds the same title, episode and release.
func TestPresetsReadBack(t *testing.T) {
	ids := map[metadata.Provider]string{metadata.TVDB: "424536", metadata.IMDb: "tt22248376", metadata.TMDB: "129"}
	media := &probe.Info{Video: &probe.Video{Codec: "hevc", BitDepth: 10, HDR: probe.HDR10}, Audio: []probe.Audio{{Codec: "eac3", Channels: "5.1", Language: "jpn"}, {Codec: "aac", Channels: "2.0", Language: "eng"}}}
	for _, lib := range metadata.Libraries {
		movie := lib.Kind() == metadata.Movie
		for _, p := range naming.Presets(lib) {
			if p.Name == "Release names" {
				continue // the name isn't Curator's
			}
			for _, group := range []string{"Group", ""} {
				f := naming.File{Title: naming.Title{Name: "Frieren: Beyond Journey's End", Year: 2023, Movie: movie, Anime: lib.Anime(), IDs: ids, Source: metadata.TMDB}, Quality: "WEBDL-1080p", Version: 1, Group: group, Release: "x", Media: media, Ext: ".mkv"}
				if !movie {
					f.Episodes = []naming.Episode{{Season: 1, Number: 2, Absolute: 2, Name: "It Didn't Have to Be Magic..."}, {Season: 1, Number: 3, Absolute: 3, Name: "Killing Magic"}}
				}
				folder, err := naming.FolderName(p.Folder, f.Title, naming.Options{})
				if err != nil {
					t.Fatal(err)
				}
				name, err := naming.FileName(p.File, f, naming.Options{})
				if err != nil {
					t.Fatal(err)
				}
				where := string(lib) + " " + p.Name + ": " + folder + "/" + name
				found, err := parser.ExtractIDs(folder)
				if err != nil {
					t.Error(where, err)
				}
				if (strings.Contains(p.Folder, "Id}") || strings.Contains(p.Folder, "Source Id")) && len(found) != 1 {
					t.Errorf("%s: %+v", where, found)
				}
				for _, id := range found {
					if ids[metadata.Provider(id.Provider)] != id.Value {
						t.Errorf("%s: %+v", where, id)
					}
				}
				var got library.ParsedFile
				if movie {
					r := library.ReadMovieFile(folder, name, lib.Anime())
					if got = r.Parsed; r.Skip != "" {
						t.Error(where, r.Skip)
					}
				} else {
					season, err := naming.SeasonFolderName(p.Season, f.Title, 1, naming.Options{})
					if err != nil {
						t.Fatal(err)
					}
					r := library.ReadSeriesFile(folder, path.Join(season, name), lib.Anime())
					if got = r.Parsed; r.Skip != "" || r.Problem != "" || got.Season == nil || *got.Season != 1 || !slices.Equal(got.Episodes, []int{2, 3}) {
						t.Errorf("%s: %+v", where, r)
					}
				}
				if got.Quality != "webdl-1080p" || got.Group != group && !strings.HasPrefix(p.Name, "Sonarr") && !strings.HasPrefix(p.Name, "Radarr") {
					t.Errorf("%s: quality %q, group %q", where, got.Quality, got.Group)
				}
			}
		}
	}
}
