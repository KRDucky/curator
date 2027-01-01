package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

// SyncResult says what SyncEpisodes changed.
type SyncResult struct {
	Added, Updated, Removed int
	// Kept are episodes the provider no longer lists but a file still
	// holds; each has a note saying so.
	Kept int
	// Filled are pending episodes the provider now lists.
	Filled int
}

// renumberOffset moves a row's number out of the way while episodes swap
// places, so the (season, number) key never clashes mid-update.
const renumberOffset = 1_000_000

// SyncEpisodes makes a series' episodes match the provider's list in the
// title's ordering, keeping Curator's own fields: tracked flags, file links
// and notes. Episodes are matched by the provider's episode ID, then by
// season and number (a pending episode, or one the provider re-identified).
//
// New episodes are tracked by mode on the first sync; pass "" afterwards
// to use the title's Track new setting. Specials are never tracked by
// default. An episode the provider dropped is deleted, unless a file holds
// it: then it's kept with a note.
func (s *Store) SyncEpisodes(ctx context.Context, t Title, seasons []metadata.Season, mode TrackMode, now time.Time) (SyncResult, error) {
	return syncEpisodes(ctx, s.db, t, seasons, mode, now)
}

func syncEpisodes(ctx context.Context, dbconn bun.IDB, t Title, seasons []metadata.Season, mode TrackMode, now time.Time) (SyncResult, error) {
	var res SyncResult
	if t.Kind != metadata.Series {
		return res, fmt.Errorf("sync episodes: %s is a movie", t.Name)
	}
	if mode != "" && !mode.valid() {
		return res, fmt.Errorf("sync episodes: unknown track choice %q", mode)
	}
	incoming := flatten(seasons)

	err := dbconn.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		// Serialize refresh with recovery even when there are no episode rows to lock.
		var locked uuid.UUID
		if err := tx.NewRaw("SELECT id FROM titles WHERE id = ? FOR UPDATE", t.ID).Scan(ctx, &locked); err != nil {
			return err
		}
		var selected map[int]bool
		if mode == "" || mode == TrackAll {
			var raw string
			err := tx.NewRaw("SELECT seasons::text FROM requested_seasons WHERE title_id=?", t.ID).Scan(ctx, &raw)
			if err != nil && !db.IsNoRows(err) {
				return err
			}
			if err == nil {
				if err = json.Unmarshal([]byte(raw), &selected); err != nil {
					return err
				}
			}
		}
		var have []Episode
		if err := tx.NewSelect().Model(&have).Where("title_id = ?", t.ID).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		withFile, err := episodesWithFiles(ctx, tx, t.ID)
		if err != nil {
			return err
		}

		bySource := map[string]*Episode{}
		bySlot := map[[2]int]*Episode{}
		for i := range have {
			e := &have[i]
			if e.SourceID != "" {
				bySource[e.SourceID] = e
			}
			bySlot[[2]int{e.Season, e.Number}] = e
		}
		listed := map[string]bool{}
		for _, in := range incoming {
			listed[in.SourceID] = true
		}

		matched := map[uuid.UUID]metadata.Episode{}
		var added []Episode
		for _, in := range incoming {
			e := bySource[in.SourceID]
			if e == nil {
				// Same slot, and that row isn't another listed episode.
				if c := bySlot[[2]int{in.Season, in.Number}]; c != nil && (c.SourceID == "" || !listed[c.SourceID]) {
					if _, taken := matched[c.ID]; !taken {
						e = c
					}
				}
			}
			if e != nil {
				matched[e.ID] = in
				continue
			}
			tracked := trackNew(t, mode, in, now)
			if selected != nil {
				tracked = t.Tracked && t.TrackNew && selected[in.Season]
			}
			added = append(added, Episode{
				ID: db.NewID(), TitleID: t.ID, Season: in.Season, Number: in.Number, Absolute: in.Absolute,
				SourceID: in.SourceID, Name: in.Name, Aired: in.Aired, Runtime: in.Runtime,
				Tracked: tracked,
			})
		}

		// A matched episode moving into a slot held by a row nothing matched
		// (pending, or no longer listed) takes over that row's files.
		absorbed := map[uuid.UUID]bool{}
		for i := range have {
			e := &have[i]
			in, ok := matched[e.ID]
			if !ok {
				continue
			}
			c := bySlot[[2]int{in.Season, in.Number}]
			if c == nil || c.ID == e.ID {
				continue
			}
			if _, taken := matched[c.ID]; taken {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM episode_files AS a WHERE a.episode_id = ? AND EXISTS (
				SELECT 1 FROM episode_files AS b WHERE b.file_id = a.file_id AND b.episode_id = ?)`, c.ID, e.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE episode_files SET episode_id = ? WHERE episode_id = ?", e.ID, c.ID); err != nil {
				return err
			}
			if _, err := tx.NewDelete().Model((*Episode)(nil)).Where("id = ?", c.ID).Exec(ctx); err != nil {
				return err
			}
			absorbed[c.ID] = true
			if c.Pending {
				res.Filled++
			}
		}

		// Episodes no longer listed: delete, or keep with a note if a file holds one.
		var removed []uuid.UUID
		for i := range have {
			e := &have[i]
			if _, ok := matched[e.ID]; ok || absorbed[e.ID] {
				continue
			}
			switch {
			case e.Pending:
				// Made from a file; waits for the provider.
			case withFile[e.ID]:
				if e.Note == "" {
					e.Note = fmt.Sprintf("%s stopped listing this episode on %s; kept because a file holds it", t.EpisodeSource().Provider.Name(), now.UTC().Format("2 Jan 2006"))
					if _, err := tx.NewUpdate().Model(e).Column("note").Set("updated_at = now()").WherePK().Exec(ctx); err != nil {
						return err
					}
				}
				res.Kept++
			default:
				removed = append(removed, e.ID)
			}
		}
		if len(removed) > 0 {
			if _, err := tx.NewDelete().Model((*Episode)(nil)).Where("id IN (?)", bun.List(removed)).Exec(ctx); err != nil {
				return err
			}
			res.Removed = len(removed)
		}

		// Matched episodes that move to another slot step aside first, so
		// two episodes can swap numbers.
		var moving []uuid.UUID
		for i := range have {
			e := &have[i]
			if in, ok := matched[e.ID]; ok && (in.Season != e.Season || in.Number != e.Number) {
				moving = append(moving, e.ID)
			}
		}
		if len(moving) > 0 {
			if _, err := tx.NewUpdate().Model((*Episode)(nil)).Set("number = number + ?", renumberOffset).
				Where("id IN (?)", bun.List(moving)).Exec(ctx); err != nil {
				return err
			}
		}

		for i := range have {
			e := &have[i]
			in, ok := matched[e.ID]
			if !ok {
				continue
			}
			wasPending := e.Pending
			changed := e.Season != in.Season || e.Number != in.Number || e.Absolute != in.Absolute ||
				e.SourceID != in.SourceID || e.Name != in.Name || !e.Aired.Equal(in.Aired) || e.Runtime != in.Runtime || e.Note != ""
			if !changed {
				continue
			}
			e.Season, e.Number, e.Absolute = in.Season, in.Number, in.Absolute
			e.SourceID, e.Name, e.Aired, e.Runtime = in.SourceID, in.Name, in.Aired, in.Runtime
			e.Pending, e.Note = false, ""
			if _, err := tx.NewUpdate().Model(e).
				Column("season", "number", "absolute", "source_id", "name", "aired", "runtime", "pending", "note").
				Set("updated_at = now()").WherePK().Exec(ctx); err != nil {
				return fmt.Errorf("update %s: %w", e.Code(), err)
			}
			if wasPending {
				res.Filled++
			} else {
				res.Updated++
			}
		}

		if len(added) > 0 {
			if _, err := tx.NewInsert().Model(&added).Exec(ctx); err != nil {
				return fmt.Errorf("add episodes: %w", err)
			}
			res.Added = len(added)
		}
		return nil
	})
	return res, err
}

// trackNew decides whether a new episode is tracked.
func trackNew(t Title, mode TrackMode, in metadata.Episode, now time.Time) bool {
	if in.Season == 0 {
		return false
	}
	switch mode {
	case TrackAll:
		return true
	case TrackFuture:
		return in.Aired.IsZero() || in.Aired.After(now)
	case TrackFirstSeason:
		return in.Season == 1
	case TrackNone:
		return false
	}
	return t.Tracked && t.TrackNew
}

// flatten lists a provider's episodes, skipping any without an ID or with a
// slot already taken (a provider glitch; the first wins).
func flatten(seasons []metadata.Season) []metadata.Episode {
	var out []metadata.Episode
	seen := map[string]bool{}
	slots := map[[2]int]bool{}
	for _, se := range seasons {
		for _, e := range se.Episodes {
			if e.Season < 0 || e.Number < 0 {
				continue
			}
			slot := [2]int{e.Season, e.Number}
			if e.SourceID == "" || seen[e.SourceID] || slots[slot] {
				continue
			}
			seen[e.SourceID], slots[slot] = true, true
			if e.Absolute < 0 {
				e.Absolute = 0
			}
			out = append(out, e)
		}
	}
	return out
}

func episodesWithFiles(ctx context.Context, idb bun.IDB, title uuid.UUID) (map[uuid.UUID]bool, error) {
	var ids []uuid.UUID
	if err := idb.NewSelect().Table("episode_files").Column("episode_id").Where("title_id = ?", title).Scan(ctx, &ids); err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// AddPendingEpisode records an episode a file holds before the provider
// lists it ("Episode 65 isn't on AniList yet"). The next sync fills it in.
// If the slot exists already, that episode is returned.
func (s *Store) AddPendingEpisode(ctx context.Context, title uuid.UUID, season, number, absolute int) (Episode, error) {
	e := Episode{ID: db.NewID(), TitleID: title, Season: season, Number: number, Absolute: absolute, Pending: true, Tracked: false}
	_, err := s.db.NewInsert().Model(&e).On("CONFLICT (title_id, season, number) DO NOTHING").Exec(ctx)
	if err != nil {
		return Episode{}, fmt.Errorf("add pending episode: %w", err)
	}
	var got Episode
	err = s.db.NewSelect().Model(&got).Where("title_id = ? AND season = ? AND number = ?", title, season, number).Scan(ctx)
	return got, err
}

// UpdateTitleInfo copies the metadata's name and year to the title, for
// sorting and lists, unless the title has another source by now.
func (s *Store) UpdateTitleInfo(ctx context.Context, t Title, m metadata.Title) error {
	if m.Name == "" {
		return nil
	}
	_, err := s.db.NewUpdate().Model((*Title)(nil)).
		Set("name = ?, sort_name = ?, year = ?, updated_at = now()", m.Name, SortName(m.Name), nullYear(m.Year)).
		Where("id = ? AND (source_provider, source_id) = (?, ?)", t.ID, string(t.SourceProvider), t.SourceID).
		Where("(name, sort_name) IS DISTINCT FROM (?, ?) OR year IS DISTINCT FROM ?::integer",
			m.Name, SortName(m.Name), nullYear(m.Year)).Exec(ctx)
	return err
}

func nullYear(y int) any {
	if y < 1800 || y > 3000 {
		return nil
	}
	return y
}
