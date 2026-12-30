package naming

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/probe"
)

// Every format the guide has works as it is, not only the ones offered.
func TestEveryGuideFormatIsValid(t *testing.T) {
	n := 0
	var walk func(app string, path []string, v any)
	walk = func(app string, path []string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				walk(app, append(path[:len(path):len(path)], k), x)
			}
		case string:
			field := map[string]Field{"folder": TitleFolder, "series": TitleFolder, "season": SeasonFolder, "file": MovieFile, "episodes": EpisodeFile}[path[0]]
			n++
			if err := Validate(field, app == "radarr", v); err != nil {
				t.Errorf("%s %v: %v\n%s", app, path, err, v)
			}
		}
	}
	for app, raw := range map[string][]byte{"sonarr": sonarrNaming, "radarr": radarrNaming} {
		var v map[string]any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		delete(v, "trash_id")
		walk(app, nil, v)
	}
	if n < 30 {
		t.Errorf("only %d formats", n)
	}
}

func TestPresets(t *testing.T) {
	ids := map[metadata.Provider]string{metadata.TVDB: "424536", metadata.IMDb: "tt22248376", metadata.TMDB: "129"}
	media := &probe.Info{Video: &probe.Video{Codec: "hevc", BitDepth: 10}, Audio: []probe.Audio{{Codec: "flac", Channels: "2.0", Language: "jpn"}}}
	for _, lib := range metadata.Libraries {
		movie := lib.Kind() == metadata.Movie
		f := File{Title: Title{Name: "Some Title", Year: 2023, Movie: movie, Anime: lib.Anime(), IDs: ids}, Quality: "Bluray-1080p", Version: 1, Group: "Group", Release: "Some.Title.S01E02", Media: media, Ext: ".mkv"}
		file := MovieFile
		if !movie {
			f.Episodes, file = []Episode{{Season: 1, Number: 2, Absolute: 2, Name: "Second"}}, EpisodeFile
		}
		seen := map[string]bool{}
		names := map[string]string{}
		for _, p := range Presets(lib) {
			if seen[p.Name] || p.Name == "" {
				t.Errorf("%s: preset %q twice", lib, p.Name)
			}
			seen[p.Name] = true
			fields := map[Field]string{TitleFolder: p.Folder, file: p.File}
			if !movie {
				fields[SeasonFolder], fields[SpecialsFolder] = p.Season, p.Specials
			}
			for field, format := range fields {
				if err := Validate(field, movie, format); err != nil {
					t.Errorf("%s %s: %v", lib, p.Name, err)
				}
			}
			folder, err := FolderName(p.Folder, f.Title, Options{})
			name, err2 := FileName(p.File, f, Options{})
			if err != nil || err2 != nil || strings.ContainsAny(folder+name, "\x01\x02") {
				t.Error(lib, p.Name, folder, name, err, err2)
			}
			names[p.Name] = folder + "/" + name
		}
		want := map[metadata.Library]string{
			metadata.LibraryTV:          "Some Title (2023) [tvdbid-424536]/Some Title (2023) - S01E02 - Second [Bluray-1080p][FLAC 2.0][h265]-Group.mkv",
			metadata.LibraryAnime:       "Some Title (2023) [tvdbid-424536]/Some Title (2023) - S01E02 - 002 - Second [Bluray-1080p][FLAC 2.0][JA][h265 10bit]-Group.mkv",
			metadata.LibraryMovies:      "Some Title (2023) [tmdbid-129]/Some Title (2023) [tmdbid-129] - [Bluray-1080p][FLAC 2.0][h265]-Group.mkv",
			metadata.LibraryAnimeMovies: "Some Title (2023) [tmdbid-129]/Some Title (2023) [tmdbid-129] - [Bluray-1080p][FLAC 2.0][JA][h265 10bit]-Group.mkv",
		}[lib]
		for name, got := range names {
			if strings.HasPrefix(name, "TRaSH for Jellyfin") && !strings.Contains(name, "IMDb") && got != want {
				t.Errorf("%s %s:\n got %s\nwant %s", lib, name, got, want)
			}
		}
		if !seen["TRaSH"] || !seen["TRaSH for Plex"] || !seen["TRaSH for Jellyfin"] || len(seen) < 6 {
			t.Error(lib, seen)
		}
	}
}

// Ian, 2026-12-30: folders are tagged by default. The tag names the provider
// the title gets its metadata from, because a tag is what chooses it.
func TestDefaultFolderHasTheSourcesTag(t *testing.T) {
	ids := map[metadata.Provider]string{metadata.TVDB: "424536", metadata.TMDB: "129", metadata.AniList: "33"}
	for _, c := range []struct {
		lib    metadata.Library
		source metadata.Provider
		want   string
	}{
		{metadata.LibraryTV, metadata.TVDB, "Some Title (2023) [tvdbid-424536]"},
		{metadata.LibraryTV, metadata.TMDB, "Some Title (2023) [tmdbid-129]"},
		{metadata.LibraryAnime, metadata.TVDB, "Some Title (2023) [tvdbid-424536]"},
		{metadata.LibraryMovies, metadata.TMDB, "Some Title (2023) [tmdbid-129]"},
		{metadata.LibraryAnimeMovies, metadata.AniList, "Some Title (2023) [anilistid-33]"},
		{metadata.LibraryMovies, "", "Some Title (2023)"},            // not known
		{metadata.LibraryMovies, metadata.IMDb, "Some Title (2023)"}, // no such ID
	} {
		got, err := FolderName(Presets(c.lib)[0].Folder, Title{Name: "Some Title", Year: 2023, Movie: c.lib.Kind() == metadata.Movie, IDs: ids, Source: c.source}, Options{})
		if err != nil || got != c.want {
			t.Errorf("%s from %s: %q (%v); want %q", c.lib, c.source, got, err, c.want)
		}
	}
}
