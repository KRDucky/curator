package library

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
)

func TestShelfPosters(t *testing.T) {
	f := newFixture(t)
	cache := func(provider, resource, key, kind, artwork, expires string) {
		t.Helper()
		_, err := f.db.Bun.ExecContext(f.ctx, `INSERT INTO metadata_cache(provider,resource,key,payload,fetched_at,refresh_after,expires_at)
 VALUES (?,?,?,jsonb_build_object('Source',?::text,'SourceID',?::text,'Kind',?::text,'Artwork',?::jsonb),now()-interval '2 days',now()-interval '1 day',now()+?::interval)`,
			provider, resource, key, provider, key, kind, artwork, expires)
		if err != nil {
			t.Fatal(err)
		}
	}
	two := f.series(t, "Two sources", tvdb("1"), TrackAll)
	if _, err := f.db.Bun.ExecContext(f.ctx, "INSERT INTO metadata_ids(provider,kind,provider_id,item_id,source) VALUES ('tmdb','series','11',?,'test')", two.ItemID); err != nil {
		t.Fatal(err)
	}
	cache("tmdb", "tv", "11", "series", `[{"Type":"poster","URL":"https://image.tmdb.org/other"}]`, "1 day")
	cache("tvdb", "series", "1", "series", `[{"Type":"logo","URL":"https://artworks.thetvdb.com/logo"},{"Type":"poster","URL":"https://artworks.thetvdb.com/first"},{"Type":"poster","URL":"https://artworks.thetvdb.com/second"}]`, "1 day")
	expired := f.series(t, "Expired", tvdb("2"), TrackAll)
	cache("tvdb", "series", "2", "series", `[{"Type":"poster","URL":"https://artworks.thetvdb.com/old"}]`, "-1 hour")
	other := f.series(t, "Another kind", tvdb("3"), TrackAll)
	cache("tvdb", "series", "3", "movie", `[{"Type":"poster","URL":"https://artworks.thetvdb.com/film"}]`, "1 day")
	none := f.series(t, "No artwork", tvdb("4"), TrackAll)
	cache("tvdb", "series", "4", "series", `null`, "1 day")
	posters := func(ids []uuid.UUID) (map[uuid.UUID]string, error) {
		rows, err := f.lib.Shelf(f.ctx, ids)
		out := map[uuid.UUID]string{}
		for _, r := range rows {
			if r.Poster != "" {
				out[r.ID] = r.Poster
			}
		}
		return out, err
	}
	ids := []uuid.UUID{two.ID, expired.ID, other.ID, none.ID}

	got, err := posters(ids)
	if err != nil || len(got) != 1 || got[two.ID] != "https://artworks.thetvdb.com/first" {
		t.Fatalf("%v %v; want the first poster of the title's own source only", got, err)
	}
	if err := f.lib.SelectArt(f.ctx, two, string(metadata.ArtPoster), "https://image.tmdb.org/other"); err != nil {
		t.Fatal(err)
	}
	if got, err = posters(ids); err != nil || got[two.ID] != "https://image.tmdb.org/other" {
		t.Fatalf("%v %v; want the chosen poster", got, err)
	}
	if err := f.lib.SelectArt(f.ctx, two, string(metadata.ArtPoster), ""); err != nil {
		t.Fatal(err)
	}
	if got, err = posters(ids); err != nil || got[two.ID] != "https://artworks.thetvdb.com/first" {
		t.Fatalf("%v %v; want source order again", got, err)
	}
	if got, err = posters(nil); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func TestShelfProgress(t *testing.T) {
	f := newFixture(t)
	s := f.series(t, "Counted", tvdb("1"), TrackAll)
	past, future := time.Now().Add(-24*time.Hour), time.Now().Add(24*time.Hour)
	add := func(season, number int, aired time.Time, tracked, held bool) {
		t.Helper()
		e := f.episode(t, s.ID, season, number)
		if _, err := f.db.Bun.ExecContext(f.ctx, "UPDATE episodes SET aired=?,tracked=? WHERE id=?", aired, tracked, e.ID); err != nil || !held {
			if err != nil {
				t.Fatal(err)
			}
			return
		}
		id := uuid.New()
		_, err := f.db.Bun.ExecContext(f.ctx, `INSERT INTO media_files(id,title_id,path,size,modified_at,import_method,probe_needed,probe)
 VALUES (?,?,?,100,now(),'adopted',false,'{"video":{"codec":"av1","width":1920,"height":1080,"bitDepth":10}}')`, id, s.ID, fmt.Sprintf("%s/%d-%d.mkv", s.Path, season, number))
		if err == nil {
			_, err = f.db.Bun.ExecContext(f.ctx, "INSERT INTO episode_files(file_id,episode_id,title_id) VALUES (?,?,?)", id, e.ID, s.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	add(1, 1, past, true, true)
	add(1, 2, past, true, false)   // wanted
	add(1, 3, past, false, false)  // not tracked, so not counted
	add(1, 4, past, false, true)   // on disk counts all the same
	add(2, 1, future, true, false) // not aired
	add(0, 1, past, true, true)    // a special
	rows, err := f.lib.Shelf(f.ctx, []uuid.UUID{s.ID})
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if r := rows[0]; r.Aired != 3 || r.Have != 2 || r.Seasons != 2 || r.Size != 300 || !strings.Contains(string(r.Video), `"av1"`) {
		t.Errorf("%+v %s", r, r.Video)
	}
	files, err := f.lib.BrowseFiles(f.ctx, s.ID)
	if err != nil || len(files) != 3 || len(files[0].Episodes) < 36 {
		t.Errorf("%+v %v; want each file with its episode", files, err)
	}
}

func TestLetters(t *testing.T) {
	f := newFixture(t)
	for i, name := range []string{"Beta", "alpha", "9 Lives", "Bravo", "Zulu"} {
		f.series(t, name, tvdb(fmt.Sprint(i+1)), TrackAll)
	}
	letters, err := f.lib.Letters(f.ctx, "tv", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	titles, err := f.lib.Browse(f.ctx, "tv", "", "", "", 0)
	if err != nil || len(letters) != 4 {
		t.Fatal(letters, err)
	}
	for _, l := range letters {
		first := strings.ToUpper(titles[l.Offset].Name[:1])
		if first != l.Letter && l.Letter != "#" {
			t.Errorf("%s leads to %s", l.Letter, titles[l.Offset].Name)
		}
	}
	if letters, err = f.lib.Letters(f.ctx, "tv", "br", "", ""); err != nil || len(letters) != 1 || letters[0].Offset != 0 {
		t.Error(letters, err)
	}
	if _, err := f.db.Bun.Exec("UPDATE titles SET source_issue = 'dropped', source_warning = 'x' WHERE name IN ('Bravo', 'Zulu')"); err != nil {
		t.Fatal(err)
	}
	if letters, err = f.lib.Letters(f.ctx, "tv", "", "", "source"); err != nil || len(letters) != 2 || letters[1] != (Letter{Letter: "Z", Offset: 1}) {
		t.Error(letters, err)
	}
}
