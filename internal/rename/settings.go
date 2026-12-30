// Package rename gives the files and folders of a library the names that its
// formats say. It only ever does what the user has looked at first.
package rename

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/naming"
	"github.com/KRDucky/curator/internal/probe"
)

// Settings are a library's formats. Season and Specials are empty for movies.
type Settings struct {
	Folder   string `json:"folder"`
	Season   string `json:"season,omitempty"`
	Specials string `json:"specials,omitempty"`
	File     string `json:"file"`
}

func key(lib metadata.Library) string { return "naming." + string(lib) }

// ReadSettings returns what was saved for a library, or its first preset.
func ReadSettings(ctx context.Context, d *db.DB, lib metadata.Library) (Settings, error) {
	return readSettings(ctx, d.Bun, lib)
}

func readSettings(ctx context.Context, d bun.IDB, lib metadata.Library) (Settings, error) {
	var raw []byte
	err := d.NewRaw("SELECT value FROM settings WHERE key = ?", key(lib)).Scan(ctx, &raw)
	if db.IsNoRows(err) {
		p := naming.Presets(lib)[0]
		return Settings{p.Folder, p.Season, p.Specials, p.File}, nil
	}
	var s Settings
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err != nil {
		return Settings{}, fmt.Errorf("read the naming formats: %w", err)
	}
	return s, nil
}

// SaveSettings keeps a library's formats. Nothing is renamed by it.
func SaveSettings(ctx context.Context, d *db.DB, lib metadata.Library, s Settings) error {
	if errs := s.Check(lib); len(errs) > 0 {
		k := slices.Min(slices.Collect(maps.Keys(errs)))
		return errors.New(k + ": " + errs[k])
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = d.SQL.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES ($1, $2::jsonb) ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = now()", key(lib), string(raw))
	return err
}

// Check says what's wrong, by the field's name on the page.
func (s Settings) Check(lib metadata.Library) map[string]string {
	out := map[string]string{}
	movie := lib.Kind() == metadata.Movie
	check := func(name, format string, f naming.Field) {
		if err := naming.Validate(f, movie, format); err != nil {
			out[name] = err.Error()
		}
	}
	check("folder", s.Folder, naming.TitleFolder)
	if movie {
		check("file", s.File, naming.MovieFile)
		for name, format := range map[string]string{"season": s.Season, "specials": s.Specials} {
			if format != "" {
				out[name] = "movies have no season folders"
			}
		}
		return out
	}
	check("file", s.File, naming.EpisodeFile)
	check("season", s.Season, naming.SeasonFolder)
	check("specials", s.Specials, naming.SpecialsFolder)
	return out
}

// path is where a file goes below its root folder.
func (s Settings) path(f naming.File) (string, error) {
	folder, err := s.title(f.Title)
	if err != nil {
		return "", err
	}
	in, err := s.inside(f)
	return filepath.Join(folder, in), err
}

func (s Settings) title(t naming.Title) (string, error) {
	folder, err := naming.FolderName(s.Folder, t, naming.Options{})
	if err != nil {
		return "", fmt.Errorf("folder: %w", err)
	}
	return folder, nil
}

// inside is where a file goes in its title's folder.
func (s Settings) inside(f naming.File) (string, error) {
	file, err := naming.FileName(s.File, f, naming.Options{})
	if err != nil {
		return "", err
	}
	if f.Title.Movie {
		return file, nil
	}
	if len(f.Episodes) == 0 {
		return "", errors.New("it isn't known which episode this is")
	}
	season, err := s.season(f.Title, f.Episodes[0].Season)
	if err != nil {
		return "", err
	}
	return filepath.Join(season, file), nil
}

func (s Settings) season(t naming.Title, n int) (string, error) {
	format := s.Season
	if n == 0 {
		format = s.Specials
	}
	name, err := naming.SeasonFolderName(format, t, n, naming.Options{})
	if err != nil {
		return "", fmt.Errorf("season folder: %w", err)
	}
	return name, nil
}

// Sample is what made-up titles would be called.
func (s Settings) Sample(lib metadata.Library) ([]string, error) {
	title := naming.Title{
		Movie: lib.Kind() == metadata.Movie, Anime: lib.Anime(), Name: "Sample Title", Year: 2024,
		IDs:           map[metadata.Provider]string{metadata.TVDB: "123456", metadata.TMDB: "234567", metadata.IMDb: "tt1234567", metadata.AniDB: "12345", metadata.AniList: "123456"},
		Certification: "PG", Collection: "Sample Collection", Network: "Sample Network",
	}
	if title.Source = metadata.TVDB; title.Movie {
		title.Source = metadata.TMDB
	}
	file := naming.File{
		Title: title, Quality: "WEBDL-1080p", Group: "Group", Release: "Sample.Title.2024.1080p.WEB-DL.x265-Group", Current: "sample", Ext: ".mkv",
		Media: &probe.Info{
			Container: "matroska,webm",
			Video:     &probe.Video{Codec: "hevc", Width: 1920, Height: 1080, BitDepth: 10, HDR: probe.HDR10},
			Audio:     []probe.Audio{{Codec: "eac3", Channels: "5.1", Language: "jpn", Default: true}, {Codec: "aac", Channels: "2.0", Language: "eng"}},
			Subtitles: []probe.Subtitle{{Codec: "ass", Language: "eng"}},
		},
	}
	first := naming.Episode{Season: 1, Number: 1, Absolute: 1, Name: "First Episode", Aired: "2024-01-05"}
	second := naming.Episode{Season: 1, Number: 2, Absolute: 2, Name: "Second Episode", Aired: "2024-01-12"}
	special := naming.Episode{Season: 0, Number: 1, Name: "Special", Aired: "2024-06-01"}
	several := [][]naming.Episode{{first}, {first, second}, {special}}
	if title.Movie {
		several = [][]naming.Episode{nil}
	}
	var out []string
	for _, eps := range several {
		file.Episodes = eps
		p, err := s.path(file)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
