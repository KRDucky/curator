package library

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	al "github.com/KRDucky/curator/internal/metadata/anilist"
)

func TestCalendarAniListScheduleOnly(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnime, root, true); err != nil {
		t.Fatal(err)
	}
	add := func(name string, source metadata.ID, links ...metadata.ID) Title {
		item := f.item(t, metadata.Series, append([]metadata.ID{source}, links...)...)
		title, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryAnime, Item: item, Source: source, Name: name, Path: filepath.Join(root, name), Track: TrackAll})
		if err != nil {
			t.Fatal(err)
		}
		return title
	}
	show := add("Moon", anilist("123"), tvdb("654"))
	linked := add("Linked", tmdb("500"), anilist("222"))
	listed := add("Listed", tvdb("100"), anilist("333"))
	f.episode(t, listed.ID, 1, 1)
	off := add("Off", anilist("444"))
	if err := f.lib.SetTracked(f.ctx, off.ID, false); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	start := now
	calls := 0
	svc := &Service{store: f.lib, now: func() time.Time { return now }, airings: func(_ context.Context, ids []string) (map[string][]al.Airing, error) {
		calls++
		slices.Sort(ids)
		if !slices.Equal(ids, []string{"123", "222"}) {
			t.Fatalf("queried %v", ids)
		}
		if calls > 1 {
			return nil, errors.New("unavailable")
		}
		return map[string][]al.Airing{"123": {
			{MediaID: 123, Episode: 1, At: start.Unix()},
			{MediaID: 123, Episode: 2, At: start.Add(36 * time.Hour).Unix()},
			{MediaID: 123, Episode: 2, At: start.Add(36 * time.Hour).Unix()},
			{MediaID: 123, Episode: 3, At: start.Add(7 * 24 * time.Hour).Unix()},
		}, "222": {{MediaID: 222, Episode: 8, At: start.Add(time.Hour).Unix()}}}, nil
	}}
	for range 2 {
		if err := svc.ScheduleJobs(f.ctx); err != nil {
			t.Fatal(err)
		}
		if err := svc.refreshAirings(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	var queued int
	if err := f.db.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind=?", JobAirings).Scan(f.ctx, &queued); err != nil || queued != 1 {
		t.Fatal(queued, err)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	check := func(lib, view string, want int) []Airing {
		t.Helper()
		rows, err := f.lib.Agenda(f.ctx, now, lib, view, 0)
		if err != nil || len(rows) != want {
			t.Fatalf("%s %s got %+v %v", lib, view, rows, err)
		}
		return rows
	}
	calendar, err := f.lib.Calendar(f.ctx, start, start.Add(7*24*time.Hour), "anime")
	if err != nil || len(calendar) != 2 || calendar[0].ID != linked.ID || !calendar[0].ScheduleOnly || calendar[1].Number != 2 {
		t.Fatal(calendar, err)
	}
	undated, err := f.lib.Undated(f.ctx, "anime")
	if err != nil || len(undated) != 1 || undated[0].ID != listed.ID {
		t.Fatal(undated, err)
	}
	rows := check("", "upcoming", 3)
	if rows[0].ID != show.ID || !rows[0].ScheduleOnly || rows[0].Total != 3 || rows[1].ID != linked.ID || rows[2].Number != 2 {
		t.Fatal(rows)
	}
	check("tv", "upcoming", 0)
	check("anime", "missing", 0)
	for _, title := range []Title{show, linked} {
		current, err := f.lib.Title(f.ctx, title.ID)
		if err != nil || current.Source() != title.Source() {
			t.Fatal(current, err)
		}
		eps, err := f.lib.Episodes(f.ctx, title.ID)
		if err != nil || len(eps) != 0 {
			t.Fatal(eps, err)
		}
	}
	now = start.Add(6 * time.Hour)
	if err := svc.refreshAirings(f.ctx); err == nil {
		t.Fatal("expected failed refresh")
	}
	check("anime", "upcoming", 2)
	check("anime", "recent", 0)
	check("anime", "missing", 0)
	if err := f.meta.SetPriority(f.ctx, metadata.Priority{metadata.LibraryAnime: {metadata.TVDB}}); err != nil {
		t.Fatal(err)
	}
	check("anime", "upcoming", 0)
	if err := svc.refreshAirings(f.ctx); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	if err := f.meta.SetPriority(f.ctx, metadata.DefaultPriority()); err != nil {
		t.Fatal(err)
	}
	now = start.Add(24 * time.Hour)
	check("anime", "upcoming", 0)
	now = start
	f.episode(t, show.ID, 1, 1)
	check("anime", "upcoming", 1)
	if err := f.lib.SetTracked(f.ctx, linked.ID, false); err != nil {
		t.Fatal(err)
	}
	check("", "upcoming", 0)
}

func TestScheduleBatchFailureYieldsToNextTitles(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnime, root, true); err != nil {
		t.Fatal(err)
	}
	for i := range al.ScheduleBatch + 1 {
		key := strconv.Itoa(100 + i)
		id := anilist(key)
		if _, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryAnime, Item: f.item(t, metadata.Series, id), Source: id, Name: key, Path: filepath.Join(root, key), Track: TrackAll}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	var batches [][]string
	svc := &Service{store: f.lib, now: func() time.Time { return now }, airings: func(_ context.Context, ids []string) (map[string][]al.Airing, error) {
		batches = append(batches, ids)
		if len(batches) == 1 {
			return nil, errors.New("temporary failure")
		}
		return map[string][]al.Airing{ids[0]: {}}, nil
	}}
	if err := svc.refreshAirings(f.ctx); err == nil {
		t.Fatal("expected provider error")
	}
	for range 2 {
		now = now.Add(time.Minute)
		if err := svc.refreshAirings(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(batches) != 2 || len(batches[0]) != al.ScheduleBatch || len(batches[1]) != 1 || slices.Contains(batches[0], batches[1][0]) {
		t.Fatal(batches)
	}
	now = now.Add(15 * time.Minute)
	if err := svc.refreshAirings(f.ctx); err != nil || len(batches) != 3 || len(batches[2]) != al.ScheduleBatch {
		t.Fatal(batches, err)
	}
}

func TestCalendarSupplementsUndatedAniListNumbers(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnime, root, true); err != nil {
		t.Fatal(err)
	}
	id := anilist("123")
	show, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryAnime, Item: f.item(t, metadata.Series, id), Source: id, Name: "Long series", Path: filepath.Join(root, "Long series"), Track: TrackAll})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	seasons := al.Episodes("123", 52, 24)
	seasons[0].Episodes[49].Aired = now.Add(time.Hour)
	if _, err := f.lib.SyncEpisodes(f.ctx, show, seasons, TrackAll, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Bun.ExecContext(f.ctx, "UPDATE episodes SET tracked=false WHERE title_id=? AND number=52", show.ID); err != nil {
		t.Fatal(err)
	}
	svc := Service{store: f.lib, now: func() time.Time { return now }, airings: func(_ context.Context, ids []string) (map[string][]al.Airing, error) {
		if !slices.Equal(ids, []string{"123"}) {
			t.Fatalf("%v", ids)
		}
		return map[string][]al.Airing{"123": {
			{MediaID: 123, Episode: 50, At: now.Add(time.Hour).Unix()},
			{MediaID: 123, Episode: 51, At: now.Add(2 * time.Hour).Unix()},
			{MediaID: 123, Episode: 52, At: now.Add(3 * time.Hour).Unix()},
		}}, nil
	}}
	if err := svc.refreshAirings(f.ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := f.lib.Calendar(f.ctx, now, now.Add(4*time.Hour), "anime")
	if err != nil || len(rows) != 2 || rows[0].Number != 50 || rows[0].ScheduleOnly || rows[1].Number != 51 || !rows[1].ScheduleOnly {
		t.Fatal(rows, err)
	}
	eps, err := f.lib.Episodes(f.ctx, show.ID)
	if err != nil || len(eps) != 52 || !eps[50].Aired.IsZero() {
		t.Fatal(len(eps), err)
	}
}

func TestCalendarKeepsCompleteScheduleOnPartialFailure(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnime, root, true); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"21", "22"} {
		id := anilist(key)
		if _, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryAnime, Item: f.item(t, metadata.Series, id), Source: id, Name: key, Path: filepath.Join(root, key), Track: TrackAll}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	failure := errors.New("second page unavailable")
	svc := &Service{store: f.lib, now: func() time.Time { return now }, airings: func(_ context.Context, ids []string) (map[string][]al.Airing, error) {
		if len(ids) != 2 {
			t.Fatal(ids)
		}
		return map[string][]al.Airing{"22": {{MediaID: 22, Episode: 3, At: now.Add(time.Hour).Unix()}}}, failure
	}}
	if err := svc.refreshAirings(f.ctx); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	rows, err := f.lib.Calendar(f.ctx, now, now.Add(24*time.Hour), "anime")
	if err != nil || len(rows) != 1 || rows[0].Name != "22" || rows[0].Number != 3 || !rows[0].ScheduleOnly {
		t.Fatalf("calendar after partial failure: %+v, %v", rows, err)
	}
}

// A title that takes its episodes from TVDB has them all with dates, so
// AniList's broadcasts would only show each one a second time.
func TestCalendarNoBroadcastsBesideEpisodesFromElsewhere(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnime, root, true); err != nil {
		t.Fatal(err)
	}
	id := anilist("21")
	title, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryAnime, Item: f.item(t, metadata.Series, id), Source: id, Name: "21", Path: filepath.Join(root, "21"), Track: TrackAll})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	svc := &Service{store: f.lib, now: func() time.Time { return now }, airings: func(context.Context, []string) (map[string][]al.Airing, error) {
		return map[string][]al.Airing{"21": {{MediaID: 21, Episode: 3, At: now.Add(time.Hour).Unix()}}}, nil
	}}
	if err := svc.refreshAirings(f.ctx); err != nil {
		t.Fatal(err)
	}
	rows := func() []Scheduled {
		t.Helper()
		rows, err := f.lib.Calendar(f.ctx, now, now.Add(24*time.Hour), "anime")
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if got := rows(); len(got) != 1 || !got[0].ScheduleOnly {
		t.Fatalf("before: %+v", got)
	}
	if _, err := f.lib.db.ExecContext(f.ctx, "UPDATE titles SET episode_provider='tvdb',episode_id='9' WHERE id=?", title.ID); err != nil {
		t.Fatal(err)
	}
	title.EpisodeProvider, title.EpisodeID = metadata.TVDB, "9"
	listed := []metadata.Season{{Number: 1, Episodes: []metadata.Episode{{SourceID: "901", Season: 1, Number: 3, Name: "Three", Aired: now.Add(time.Hour)}}}}
	if _, err := f.lib.SyncEpisodes(f.ctx, title, listed, TrackAll, now); err != nil {
		t.Fatal(err)
	}
	if got := rows(); len(got) != 1 || got[0].ScheduleOnly || got[0].Episode != "Three" {
		t.Fatalf("with TVDB's episodes: %+v", got)
	}
}
