package naming

import (
	_ "embed"
	"encoding/json"

	"github.com/KRDucky/curator/internal/metadata"
)

// The formats of TRaSH-Guides (MIT), as published at the commit in NOTICE.
var (
	//go:embed guide/sonarr-naming.json
	sonarrNaming []byte
	//go:embed guide/radarr-naming.json
	radarrNaming []byte
)

// Preset is a set of formats to start from. Movies have no season folders.
type Preset struct{ Name, Folder, Season, Specials, File string }

// sourceTag is the tag of the provider that a title's metadata comes from:
// [tvdbid-123456].
const sourceTag = " {[Source Id]}"

// Presets lists the presets for a library. The first is the default: the
// guide's, with tagged folders (Ian, 2026-12-30).
func Presets(lib metadata.Library) (out []Preset) {
	type choice struct{ name, folder, file string }
	if lib.Kind() == metadata.Movie {
		var g struct{ Folder, File map[string]string }
		mustRead(radarrNaming, &g)
		anime := ""
		if lib.Anime() {
			anime = "anime-"
		}
		out = append(out, Preset{Name: "TRaSH with tagged folders", Folder: g.Folder["default"] + sourceTag, File: g.File["standard"]})
		for _, c := range []choice{
			{"TRaSH", "default", "standard"},
			{"TRaSH for Plex", "plex-tmdb", "plex-" + anime + "tmdb"},
			{"TRaSH for Plex (IMDb)", "plex-imdb", "plex-" + anime + "imdb"},
			{"TRaSH for Jellyfin", "jellyfin-tmdb", "jellyfin-" + anime + "tmdb"},
			{"TRaSH for Jellyfin (IMDb)", "jellyfin-imdb", "jellyfin-" + anime + "imdb"},
			{"TRaSH for Emby", "emby-tmdb", "emby-" + anime + "tmdb"},
			{"TRaSH for Emby (IMDb)", "emby-imdb", "emby-" + anime + "imdb"},
			{"Scene names", "default", "p2p-scene"},
			{"Release names", "default", "original"},
		} {
			out = append(out, Preset{Name: c.name, Folder: g.Folder[c.folder], File: g.File[c.file]})
		}
		return append(out, Preset{Name: "Radarr default", Folder: "{Movie Title} ({Release Year})", File: "{Movie Title} ({Release Year}) {Quality Full}"})
	}
	var g struct {
		Season, Series map[string]string
		Episodes       map[string]map[string]string
	}
	mustRead(sonarrNaming, &g)
	file := g.Episodes["standard"]["default"]
	if lib.Anime() {
		file = g.Episodes["anime"]["default"]
	}
	season := g.Season["default"]
	out = append(out, Preset{"TRaSH with tagged folders", g.Series["default"] + sourceTag, season, season, file})
	for _, c := range []choice{
		{"TRaSH", "default", file},
		{"TRaSH for Plex", "plex-tvdb", file},
		{"TRaSH for Plex (IMDb)", "plex-imdb", file},
		{"TRaSH for Jellyfin", "jellyfin-tvdb", file},
		{"TRaSH for Emby", "emby-tvdb", file},
		{"TRaSH for Emby (IMDb)", "emby-imdb", file},
		{"Scene names", "default", g.Episodes["standard"]["p2p-scene"]},
		{"Release names", "default", g.Episodes["standard"]["original"]},
	} {
		out = append(out, Preset{c.name, g.Series[c.folder], season, season, c.file})
	}
	return append(out, Preset{"Sonarr default", "{Series Title}", "Season {season}", "Specials", "{Series Title} - S{season:00}E{episode:00} - {Episode Title} {Quality Full}"})
}

// mustRead reads one of the embedded files, which the tests have checked.
func mustRead(raw []byte, into any) {
	if err := json.Unmarshal(raw, into); err != nil {
		panic(err)
	}
}
