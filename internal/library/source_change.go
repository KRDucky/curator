package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

// Providers number episodes differently, so changing where a title's metadata
// comes from is previewed first (DESIGN.md "Metadata providers"). The preview
// changes nothing on the title. Applying it takes the preview's token, and is
// refused when the title or the provider's list is no longer what it showed.

// MoveOutcome says what a change of source does to a file or linked film.
type MoveOutcome string

const (
	MoveUnchanged  MoveOutcome = "unchanged"
	MoveRenumbered MoveOutcome = "renumbered"
	MoveLinked     MoveOutcome = "stays_linked" // a special that is a linked film
	MoveNeedsYou   MoveOutcome = "needs_you"    // no sure place for it
)

// FileMove is what happens to one file: the episodes it holds now and then.
type FileMove struct {
	File     uuid.UUID
	Path     string
	From, To []string // "S01E03"
	Outcome  MoveOutcome
	Reason   string // why it needs you
}

// FilmMove is what happens to a special that is a linked film. One that needs
// you isn't linked afterwards.
type FilmMove struct {
	From, To string
	Outcome  MoveOutcome
	Reason   string
}

// SourcePlan is the preview of a change of source.
type SourcePlan struct {
	Title uuid.UUID
	// Episodes: only the seasons and episodes come from To. The title's name,
	// folder and details stay, and so does their source.
	Episodes bool
	From, To metadata.ID
	Ordering string
	Name     string // the title's name and year at the new source
	Year     int
	// Folder is the title's folder, and NewFolder what it's renamed to when
	// its name has the ID of another source; else they're equal.
	Folder, NewFolder string
	Files             []FileMove
	Films             []FilmMove
	Notes             []string
	// Token goes into SourceChange.
	Token string

	numbered metadata.ID // where the episodes came from before
	season   int         // To is an anime entry, and this is its season here
	seasons  []metadata.Season
	incoming []metadata.Episode
	have     []Episode
	moves    map[uuid.UUID]move
	files    []MediaFile
	state    string
	// folder says which folder on disk is renamed (folderIdentity), "" if none
	// is. renamed: an earlier attempt already did it.
	folder  string
	renamed bool
}

// SourceChange applies a preview.
type SourceChange struct {
	// Renamed queues refresh jobs in the same transaction as the new folder.
	Renamed  func(context.Context, bun.Tx, Title, Title) error `json:"-"`
	Title    uuid.UUID                                         `json:"title"`
	To       metadata.ID                                       `json:"to"`
	Episodes bool                                              `json:"episodes,omitempty"` // as in SourcePlan
	Ordering string                                            `json:"ordering,omitempty"`
	Token    string                                            `json:"token"`
	// Place puts files on episodes of the new source by hand, as season and
	// number. A file that needs you and isn't here stays recorded without an
	// episode, and is listed under Needs you.
	Place map[uuid.UUID][][2]int `json:"place,omitempty"`
}

// move is where one episode goes: indexes into the new list, or why not.
type move struct {
	absent bool // the other list simply doesn't have it
	stays  bool // absent, but a file holds it, so it waits under its number
	to     []int
	reason string
}

// PreviewSource shows what changing a title's metadata source, or its episode
// order, would do. The new ID has to be known as the same title's.
func (s *Service) PreviewSource(ctx context.Context, title uuid.UUID, to metadata.ID, ordering string) (SourcePlan, error) {
	p, err := s.planSource(ctx, title, to, ordering, false)
	if err == nil && p.renamed {
		// Only a change that was cut short can say that this is its folder.
		return SourcePlan{Title: title, To: to, Ordering: ordering}, notThatFolder(p.NewFolder, p.Folder)
	}
	return p, err
}

// PreviewEpisodeSource shows what taking only a series' seasons and episodes
// from another provider would do.
func (s *Service) PreviewEpisodeSource(ctx context.Context, title uuid.UUID, to metadata.ID, ordering string) (SourcePlan, error) {
	return s.planSource(ctx, title, to, ordering, true)
}

// planSource makes the preview. It also accepts a folder that already has its
// new name, which only a token from before the rename can vouch for.
func (s *Service) planSource(ctx context.Context, title uuid.UUID, to metadata.ID, ordering string, episodes bool) (SourcePlan, error) {
	p := SourcePlan{Title: title, To: to, Ordering: ordering, Episodes: episodes}
	t, err := s.store.Title(ctx, title)
	if err != nil {
		return p, err
	}
	// Once read, a folder never waits again, so this also holds for the change.
	if waiting, err := s.store.waitingOnFolder(ctx, title); err != nil {
		return p, err
	} else if waiting {
		return p, refuse("its folder hasn't been read yet; rescan the title first")
	}
	p.From, p.numbered = t.Source(), t.EpisodeSource()
	if episodes {
		p.From = p.numbered
		if t.Kind != metadata.Series {
			return p, refuse("only series have episodes")
		}
		if to == p.From && ordering == t.Ordering {
			return p, refuse(fmt.Sprintf("%s already gets its episodes from there", t.Name))
		}
	}
	if !episodes && to == t.Source() && ordering == t.Ordering {
		return p, refuse(fmt.Sprintf("%s already gets its metadata from there", t.Name))
	}
	if episodes && entrySource(to.Provider) && to != t.Source() {
		return p, refuse(fmt.Sprintf("%s numbers one season from 1, so it can't number the episodes of a title from elsewhere; change the title's whole source instead", to.Provider.Name()))
	}
	if t.Kind == metadata.Series && !listsEpisodes(to.Provider) && !entrySource(to.Provider) {
		return p, refuse(fmt.Sprintf("%s has no episode lists, so it can't number a series' episodes; its ID is kept with the title", to.Provider.Name()))
	}
	item, m, err := s.details(ctx, t, to)
	if err != nil {
		return p, err
	}
	// Fetching it may have joined two records of the title.
	if t, err = s.store.Title(ctx, title); err != nil {
		return p, err
	}
	if item.ID != t.ItemID {
		return p, refuse(fmt.Sprintf("%s is %s, and nothing says that's the same title as %s", tagText(to), nameYear(m), nameYear(metadata.Title{Name: t.Name, Year: t.Year})))
	}
	// An ID can be linked by a provider's mistake. The folder is renamed after
	// it, so the two have to look like one title.
	if p.From.Provider.OnePerTitle(t.Kind) && to.Provider.OnePerTitle(t.Kind) {
		was := metadata.Title{Name: t.Name, Year: t.Year}
		if _, m, err := s.meta.Get(ctx, t.Kind, p.From); err == nil {
			was = m
		} else if ctx.Err() != nil {
			return p, ctx.Err()
		}
		if !corroborated(t.Kind, p.From, was, to, m) {
			return p, refuse(fmt.Sprintf("%s is linked to %s but is %s there, which doesn't look like the same title; remove the link if it's wrong",
				tagText(to), nameYear(was), nameYear(m)))
		}
	}
	p.Name, p.Year = m.Name, m.Year
	p.Folder, p.NewFolder = t.Path, newFolder(t, to)
	if episodes {
		p.Name, p.Year, p.NewFolder = t.Name, t.Year, t.Path
	}
	if p.NewFolder != p.Folder {
		if err := t.Live(); err != nil {
			return p, err
		}
	}
	if p.files, err = s.store.Files(ctx, title); err != nil {
		return p, err
	}
	dir, err := p.findFolder()
	if err != nil {
		return p, err
	}
	if err := s.stillIdentified(ctx, t, dir); err != nil {
		return p, err
	}
	if t.Kind == metadata.Series && !entrySource(to.Provider) {
		var stale string
		if p.seasons, stale, err = s.meta.Episodes(ctx, to, ordering); err != nil {
			return p, err
		}
		if stale != "" {
			p.Notes = append(p.Notes, stale)
		}
		p.incoming = flatten(p.seasons)
		if len(p.incoming) == 0 {
			return p, refuse(fmt.Sprintf("%s lists no episodes for %s", to.Provider.Name(), nameYear(m)))
		}
	}
	var films []LinkedFilm
	if p.have, err = s.store.Episodes(ctx, title); err != nil {
		return p, err
	}
	if films, err = s.store.LinkedFilms(ctx, title); err != nil {
		return p, err
	}
	if t.Kind == metadata.Series && entrySource(to.Provider) {
		if err := s.planEntry(ctx, &p, t, m); err != nil {
			return p, err
		}
	}
	if p.state, err = titleState(ctx, s.store.db, title); err != nil {
		return p, err
	}
	var ix *animelists.Index
	if s.anime != nil && t.Ordering == "" && ordering == "" {
		ix, _ = s.anime.Index()
	}
	p.moves = mapEpisodes(ix, p.numbered, to, p.have, p.incoming, p.season)
	if p.season > 0 {
		if err := p.keepOthers(t); err != nil {
			return p, err
		}
	}

	code := map[uuid.UUID]string{}
	for _, e := range p.have {
		code[e.ID] = e.Code()
	}
	if t.Kind == metadata.Series {
		for _, f := range p.files {
			if len(f.EpisodeIDs) == 0 {
				continue // already waiting for the user
			}
			p.Files = append(p.Files, p.moveFile(f, code))
		}
	}
	for _, l := range films {
		m := p.moves[l.EpisodeID]
		fm := FilmMove{From: code[l.EpisodeID], Outcome: MoveLinked}
		switch {
		case len(m.to) == 0:
			fm.Outcome, fm.Reason = MoveNeedsYou, m.reason
		case p.incoming[m.to[0]].Season != 0:
			fm.Outcome, fm.Reason = MoveNeedsYou, fmt.Sprintf("it's the regular episode %s at %s", p.code(m.to[0]), to.Provider.Name())
		default:
			fm.To = p.code(m.to[0])
		}
		p.Films = append(p.Films, fm)
	}
	if episodes {
		if n := p.leftUntracked(t, s.now()); n > 0 {
			p.Notes = append(p.Notes, fmt.Sprintf("%d aired episodes are in seasons this title has nothing of yet. They're added without being tracked, so nothing is downloaded for them.", n))
		}
	}
	p.Token, err = p.token()
	return p, err
}

// token sums up the whole plan and all it was made from, so that what is
// applied is what was shown. Only the notes are left out: they say how fresh
// the provider's list is, and the list itself is in it.
func (p *SourcePlan) token() (string, error) {
	type placed struct {
		Episode uuid.UUID
		To      []string
		Reason  string
		Stays   bool
	}
	all := struct {
		State, Folder string // what the database and the disk hold
		Plan          SourcePlan
		Incoming      []metadata.Episode
		Episodes      []placed
	}{State: p.state, Folder: p.folder, Plan: *p, Incoming: p.incoming}
	all.Plan.Notes, all.Plan.Token = nil, ""
	for _, e := range p.have {
		m := placed{Episode: e.ID, Reason: p.moves[e.ID].reason, Stays: p.moves[e.ID].stays}
		for _, i := range p.moves[e.ID].to {
			m.To = append(m.To, p.code(i))
		}
		all.Episodes = append(all.Episodes, m)
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// findFolder finds the title's folder on disk: under its recorded name or, if
// that's gone, under the new one. A title without files needn't have one yet,
// as long as nothing is to be renamed.
func (p *SourcePlan) findFolder() (string, error) {
	at := p.Folder
	if _, err := os.Lstat(at); errors.Is(err, fs.ErrNotExist) {
		present := slices.ContainsFunc(p.files, func(f MediaFile) bool { return f.MissingSince.IsZero() && within(f.Path, p.Folder) })
		if p.NewFolder == p.Folder {
			if present {
				return "", refuse(fmt.Sprintf("%s isn't there, so it can't be checked; check that its disk is mounted", at))
			}
			return "", nil
		}
		if _, err := os.Lstat(p.NewFolder); err == nil {
			at, p.renamed = p.NewFolder, true
		}
	}
	if p.NewFolder == p.Folder {
		return at, nil
	}
	var err error
	p.folder, _, err = folderIdentity(at, p.Folder, p.files)
	return at, err
}

// stillIdentified refuses when the IDs in the name and NFOs of dir, a title's
// folder, don't all lead to it. It says nothing about a folder without IDs. dir
// is "" for a title that has no folder yet.
func (s *Service) stillIdentified(ctx context.Context, t Title, dir string) error {
	if dir == "" {
		return nil
	}
	conf, err := s.store.Confiner(ctx)
	if err != nil {
		return err
	}
	rf, err := rootFolderFor(ctx, s.store.db, dir)
	if err != nil {
		return err
	}
	id, _, err := s.matchFolder(ctx, conf, rf, dir, t.Library, ReadFolderName(filepath.Base(dir), t.Kind), nil)
	if err != nil {
		return err
	}
	why := ""
	switch {
	case id.Conflict:
		why = id.Reason
	case id.Found && !id.ByName:
		now, err := s.store.Title(ctx, t.ID) // looking IDs up may have joined two records
		if err != nil {
			return err
		}
		if id.Item.ID != now.ItemID {
			why = fmt.Sprintf("%s is another title", id.By)
		}
	}
	if why != "" {
		return refuse(fmt.Sprintf("it isn't certain that %s is %s: %s. Settle that before changing its metadata source", dir, t.Name, why))
	}
	return nil
}

func (p *SourcePlan) code(i int) string {
	return Episode{Season: p.incoming[i].Season, Number: p.incoming[i].Number}.Code()
}

func (p *SourcePlan) moveFile(f MediaFile, code map[uuid.UUID]string) FileMove {
	out := FileMove{File: f.ID, Path: f.Path, Outcome: MoveUnchanged}
	for _, id := range f.EpisodeIDs {
		out.From = append(out.From, code[id])
		m := p.moves[id]
		if m.stays {
			out.To = append(out.To, code[id])
			continue
		}
		if len(m.to) == 0 {
			out.Outcome = MoveNeedsYou
			if out.Reason == "" {
				out.Reason = m.reason
			}
		}
		for _, i := range m.to {
			if c := p.code(i); !slices.Contains(out.To, c) {
				out.To = append(out.To, c)
			}
		}
	}
	if out.Outcome == MoveNeedsYou {
		out.To = nil
	} else if !slices.Equal(out.From, out.To) {
		out.Outcome = MoveRenumbered
	}
	return out
}

// titleState sums up what a preview depends on: the title's source, its
// episodes, its files, which files and films are on which episodes, and what
// waits for the user in its folder.
func titleState(ctx context.Context, idb bun.IDB, title uuid.UUID) (string, error) {
	var out string
	err := idb.NewRaw(`SELECT concat_ws('|',
		(SELECT concat_ws(',', item_id, source_provider, source_id, episode_provider, episode_id, ordering, path) FROM titles WHERE id = ?0),
		(SELECT string_agg(concat_ws(',', id, season, number, absolute, source_id, name, aired), ';' ORDER BY id) FROM episodes WHERE title_id = ?0),
		(SELECT string_agg(concat_ws(',', file_id, episode_id), ';' ORDER BY file_id, episode_id) FROM episode_files WHERE title_id = ?0),
		(SELECT string_agg(concat_ws(',', episode_id, movie_item_id, linked), ';' ORDER BY episode_id) FROM linked_films WHERE title_id = ?0),
		(SELECT string_agg(concat_ws(',', id, to_json(path), size, missing_since, parsed), ';' ORDER BY id) FROM media_files WHERE title_id = ?0),
		(SELECT string_agg(concat_ws(',', u.id, to_json(u.path), u.kind, u.title_id, u.size, u.parsed, to_json(u.reason)), ';' ORDER BY u.id)
			FROM unmatched u JOIN titles t ON t.id = ?0 WHERE u.title_id = t.id OR u.path = t.path OR starts_with(u.path, t.path || '/')))`, title).Scan(ctx, &out)
	return out, err
}

// TitleState sums up what a title is made of: its source and folder, its
// episodes and files, and what waits for the user. It changes when they do.
func (s *Store) TitleState(ctx context.Context, title uuid.UUID) (string, error) {
	state, err := titleState(ctx, s.db, title)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:]), nil
}

// ChangeSource applies a preview: the title gets its metadata from the new
// source, files, Tracked choices and linked films follow their episodes, and a
// folder tagged with the old source's ID is renamed. All of it happens, or
// none. Doing it again finishes a change that was cut short.
func (s *Service) ChangeSource(ctx context.Context, c SourceChange) error {
	return s.store.HoldFiles(ctx, c.Title, func(ctx context.Context) error { return s.changeSource(ctx, c) })
}

func (s *Service) changeSource(ctx context.Context, c SourceChange) error {
	// One that was interrupted between a file and its record has to finish
	// first: with the folder renamed, nothing would say where that file is.
	open, err := s.store.db.NewSelect().Table("season_merges").Where("title_id = ? AND state IN ('moving', 'undoing')", c.Title).Exists(ctx)
	if err != nil {
		return err
	}
	if open {
		return refuse("Curator is still merging or restoring season folders of this title; change the source once that's done")
	}
	open, err = s.store.db.NewSelect().Table("rename_titles").Where("title_id = ? AND state IN ('moving', 'undoing')", c.Title).Exists(ctx)
	if err != nil {
		return err
	}
	if open {
		return refuse("Curator is still renaming files of this title; change the source once that's done")
	}
	p, err := s.planSource(ctx, c.Title, c.To, c.Ordering, c.Episodes)
	if err != nil {
		return err
	}
	changed := refuse("the title or its metadata changed since the preview; look at the preview again")
	if p.Token != c.Token {
		if p.renamed {
			return notThatFolder(p.NewFolder, p.Folder)
		}
		return changed
	}
	slots := map[[2]int]int{}
	for i, e := range p.incoming {
		slots[[2]int{e.Season, e.Number}] = i
	}
	files := p.files
	place := map[uuid.UUID][]int{}
	for id, at := range c.Place {
		if !slices.ContainsFunc(files, func(f MediaFile) bool { return f.ID == id }) {
			return refuse("a file placed by hand is no longer the title's")
		}
		for _, slot := range at {
			i, ok := slots[slot]
			if !ok {
				return refuse(fmt.Sprintf("%s doesn't list S%02dE%02d; pick another episode", c.To.Provider.Name(), slot[0], slot[1]))
			}
			if !slices.Contains(place[id], i) {
				place[id] = append(place[id], i)
			}
		}
	}
	conf, err := s.store.Confiner(ctx)
	if err != nil {
		return err
	}
	// Other episodes don't bring back details that were dropped.
	now, err := s.store.Title(ctx, c.Title)
	if err != nil {
		return err
	}
	sources := []metadata.ID{c.To}
	if c.Episodes {
		sources = append(sources, now.Source())
	}
	issue, warning, err := s.dropped(ctx, now.Kind, sources...)
	if err != nil {
		return err
	}
	var t Title
	renamed := false
	err = s.store.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if err := tx.NewSelect().Model(&t).Where("id = ?", c.Title).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "SELECT 1 FROM episodes WHERE title_id = ? FOR UPDATE", c.Title); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "SELECT 1 FROM media_files WHERE title_id = ? FOR UPDATE", c.Title); err != nil {
			return err
		}
		state, err := titleState(ctx, tx, c.Title)
		if err != nil {
			return err
		}
		if state != p.state {
			return changed
		}
		before := t
		// What the user chose when there was no list yet.
		var mode TrackMode
		if err := tx.NewRaw("DELETE FROM late_episodes WHERE title_id = ? RETURNING track", t.ID).Scan(ctx, &mode); err != nil && !db.IsNoRows(err) {
			return err
		}
		mode = entryTrack(mode, c.To)
		if !c.Episodes {
			t.SourceProvider, t.SourceID = c.To.Provider, c.To.Value
		}
		t.numberAt(c.To)
		t.Ordering = c.Ordering
		if p.Name != "" {
			t.Name, t.SortName = p.Name, SortName(p.Name)
		}
		if _, err := tx.NewUpdate().Model((*Title)(nil)).
			Set("source_provider = ?, source_id = ?, episode_provider = ?, episode_id = ?, ordering = ?, name = ?, sort_name = ?, year = ?, source_issue = ?, source_warning = ?, updated_at = now()",
				t.SourceProvider, t.SourceID, t.EpisodeProvider, t.EpisodeID, t.Ordering, t.Name, t.SortName, nullYear(p.Year), string(issue), warning).
			Where("id = ?", t.ID).Exec(ctx); err != nil {
			return err
		}
		if t.Kind == metadata.Series {
			if err := p.apply(ctx, tx, t, files, place, mode, s.now()); err != nil {
				return err
			}
		}
		if c.Episodes {
			// Files that had no episode may have one now.
			return jobs.EnqueueOnce(ctx, tx, JobRescanTitle, rescanTitlePayload{Title: t.ID})
		}
		if p.NewFolder == p.Folder {
			return nil
		}
		if err := recordMove(ctx, tx, p.Folder, p.NewFolder); err != nil {
			return err
		}
		t.Path = p.NewFolder
		if c.Renamed != nil {
			if err := c.Renamed(ctx, tx, before, t); err != nil {
				return fmt.Errorf("queue folder refresh: %w", err)
			}
		}
		// The disk comes last: whatever fails before leaves it alone.
		renamed, err = moveFolder(conf, p.Folder, p.NewFolder, files, p.folder)
		return err
	})
	if err != nil {
		if renamed {
			err = s.undoMove(ctx, p, err)
		}
		if err != nil {
			return err
		}
	}
	s.log.Info("metadata source changed", "title", t.Name, "episodes_only", c.Episodes, "from", p.From.String(), "to", c.To.String())
	if t.Kind == metadata.Series {
		if _, err := s.findFilms(ctx, t, p.seasons); err != nil {
			s.log.Warn("linked films not updated after a change of source", "title", t.Name, "error", err)
		}
	}
	var notes []string
	s.queueAutomaticNFO(ctx, t, &notes)
	return nil
}

// SourceRecovery carries safe operator guidance separately from the underlying storage error.
type SourceRecovery struct {
	Cause    error
	Guidance string
}

func (e *SourceRecovery) Error() string { return e.Cause.Error() + ". " + e.Guidance }
func (e *SourceRecovery) Unwrap() error { return e.Cause }

// undoMove puts the folder back when saving failed after it was renamed. If
// the database can't say which name it has, the folder stays, and the job's next
// try finishes the change.
func (s *Service) undoMove(ctx context.Context, p SourcePlan, cause error) error {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	now, err := s.store.Title(ctx, p.Title)
	switch {
	case err != nil:
		return &SourceRecovery{cause, fmt.Sprintf("The folder moved to %s. The save could not be verified. Keep this preview open and retry the same change before moving any files.", p.NewFolder)}
	case now.Path == p.NewFolder:
		return nil // it was saved after all
	}
	is, _, err := folderIdentity(p.NewFolder, p.Folder, p.files)
	if err == nil && is != p.folder {
		err = errors.New("it isn't the folder that was renamed")
	}
	if err == nil {
		err = renameNoReplace(p.NewFolder, p.Folder)
	}
	if err != nil {
		return &SourceRecovery{fmt.Errorf("%w (rollback: %v)", cause, err), fmt.Sprintf("The folder couldn't be renamed back from %s to %s. Inspect both paths before retrying.", p.NewFolder, p.Folder)}
	}
	return cause
}

// usedSeasons says whether an episode is in a season the title has something
// of, or is still to come. A title without any episodes yet uses all.
func (p *SourcePlan) usedSeasons() func(metadata.Episode, time.Time) bool {
	seasons := map[int]bool{}
	for _, m := range p.moves {
		for _, i := range m.to {
			seasons[p.incoming[i].Season] = true
		}
	}
	return func(e metadata.Episode, now time.Time) bool {
		return len(p.have) == 0 || seasons[e.Season] || e.Aired.After(now)
	}
}

// leftUntracked counts the episodes that would be tracked if the title used
// their season.
func (p *SourcePlan) leftUntracked(t Title, now time.Time) int {
	n, used := 0, p.usedSeasons()
	for _, e := range p.incoming {
		if trackNew(t, "", e, now) && !used(e, now) {
			n++
		}
	}
	return n
}

// apply rewrites a series' episodes and what hangs on them.
func (p *SourcePlan) apply(ctx context.Context, tx bun.Tx, t Title, files []MediaFile, place map[uuid.UUID][]int, mode TrackMode, now time.Time) error {
	// An episode that has a place keeps its row, and with it its Tracked
	// choice and linked film.
	rows := make([]uuid.UUID, len(p.incoming))
	kept := map[uuid.UUID]bool{}
	for _, e := range p.have {
		if m := p.moves[e.ID]; len(m.to) > 0 && rows[m.to[0]] == uuid.Nil {
			rows[m.to[0]], kept[e.ID] = e.ID, true
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM episode_files WHERE title_id = ?", t.ID); err != nil {
		return err
	}
	var gone []uuid.UUID
	for _, e := range p.have {
		kept[e.ID] = kept[e.ID] || p.moves[e.ID].stays
		if !kept[e.ID] {
			gone = append(gone, e.ID)
		}
	}
	if len(gone) > 0 {
		if _, err := tx.NewDelete().Model((*Episode)(nil)).Where("id IN (?)", bun.List(gone)).Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := tx.NewUpdate().Model((*Episode)(nil)).Set("number = number + ?", renumberOffset).Where("title_id = ?", t.ID).Exec(ctx); err != nil {
		return err
	}
	pending := map[uuid.UUID]bool{}
	for _, e := range p.have {
		if p.moves[e.ID].stays {
			if _, err := tx.NewRaw("UPDATE episodes SET number = ?, source_id = '', pending = true, note = '' WHERE id = ?", e.Number, e.ID).Exec(ctx); err != nil {
				return fmt.Errorf("keep %s: %w", e.Code(), err)
			}
		}
		pending[e.ID] = e.Pending
	}
	used := p.usedSeasons()
	var added []Episode
	for i, in := range p.incoming {
		e := Episode{ID: rows[i], TitleID: t.ID, Season: in.Season, Number: in.Number, Absolute: in.Absolute,
			SourceID: in.SourceID, Name: in.Name, Aired: in.Aired, Runtime: in.Runtime}
		if e.ID == uuid.Nil {
			e.ID, e.Tracked = db.NewID(), trackNew(t, mode, in, now) && (!p.Episodes || used(in, now))
			rows[i] = e.ID
			added = append(added, e)
			continue
		}
		q := tx.NewUpdate().Model(&e).
			Column("season", "number", "absolute", "source_id", "name", "aired", "runtime", "pending", "note")
		if p.Episodes && pending[e.ID] && trackNew(t, mode, in, now) {
			q = q.Set("tracked = true") // it was only made for a file
		}
		if _, err := q.Set("updated_at = now()").WherePK().Exec(ctx); err != nil {
			return fmt.Errorf("update %s: %w", e.Code(), err)
		}
	}
	if len(added) > 0 {
		if _, err := tx.NewInsert().Model(&added).Exec(ctx); err != nil {
			return fmt.Errorf("add episodes: %w", err)
		}
	}
	moves := map[uuid.UUID]FileMove{}
	for _, m := range p.Files {
		moves[m.File] = m
	}
	for _, f := range files {
		to, byHand := place[f.ID]
		m, moved := moves[f.ID]
		if !byHand && m.Outcome != MoveNeedsYou {
			for _, id := range f.EpisodeIDs {
				to = append(to, p.moves[id].to...)
			}
		}
		var on []uuid.UUID
		if !byHand && m.Outcome != MoveNeedsYou {
			for _, id := range f.EpisodeIDs {
				if p.moves[id].stays {
					on = append(on, id)
				}
			}
		}
		for _, i := range to {
			if !slices.Contains(on, rows[i]) {
				on = append(on, rows[i])
			}
		}
		if len(on) > 0 {
			if err := linkEpisodes(ctx, tx, f.ID, t.ID, on); err != nil {
				return err
			}
			if byHand {
				if err := clearUnmatched(ctx, tx, f.Path); err != nil {
					return err
				}
			}
			continue
		}
		if !moved {
			continue
		}
		size := f.Size
		if err := putUnmatched(ctx, tx, &Unmatched{
			Path: f.Path, Kind: UnmatchedFile, Library: t.Library, RootFolderID: t.RootFolderID, TitleID: t.ID, Size: &size, Parsed: f.Parsed,
			Reason: fmt.Sprintf("it was %s at %s, and has no sure place at %s: %s; pick the episode",
				joinCodes(m.From), p.numbered.Provider.Name(), p.To.Provider.Name(), m.Reason),
		}); err != nil {
			return err
		}
	}
	return nil
}

// mapEpisodes finds where each episode of one list is in another. The anime
// lists say so for anime; air dates and names say so for everything, and when
// the two disagree the episode has no sure place. An equal number alone is
// not enough: that's exactly what providers differ in. season is the one that
// to has here, if it's an anime entry, else 0.
func mapEpisodes(ix *animelists.Index, from, to metadata.ID, have []Episode, in []metadata.Episode, season int) map[uuid.UUID]move {
	out := make(map[uuid.UUID]move, len(have))
	slot, abs, byID := map[[2]int]int{}, map[int][]int{}, map[string]int{}
	for i, e := range in {
		slot[[2]int{e.Season, e.Number}], byID[e.SourceID] = i, i
		if e.Absolute > 0 {
			abs[e.Absolute] = append(abs[e.Absolute], i)
		}
	}
	name := to.Provider.Name()
	lists := func(Episode) []int { return nil }
	if ix != nil && from != to {
		if season > 0 {
			lists = inEntry(ix, from, to, in, season)
		} else {
			lists = func(e Episode) []int { return translated(ix, from, to, e, slot, abs) }
		}
	}
	var weak []Episode // only their number to go by
	sameSeason, listed := map[int]bool{}, false
	for _, e := range have {
		if e.SourceID != "" {
			listed = true
		}
	}
	for _, e := range have {
		if from == to { // another order of the same list
			if i, ok := byID[e.SourceID]; ok && e.SourceID != "" {
				out[e.ID] = move{to: []int{i}}
				continue
			}
		}
		seen, sure := byEvidence(e, have, in)
		named := func(i int) bool { n := episodeName(e.Name); return n != "" && episodeName(in[i].Name) == n }
		told := lists(e)
		switch {
		// A date near the lists' own is no contradiction, as parts of one
		// evening may be split differently. Another episode's name is.
		case len(told) > 0 && sure && !slices.Contains(told, seen) &&
			(named(seen) && !slices.ContainsFunc(told, named) || !near(e.Aired, in[told[0]].Aired, endLag)):
			at := func(i int) string { return Episode{Season: in[i].Season, Number: in[i].Number}.Code() }
			out[e.ID] = move{reason: fmt.Sprintf("the anime lists say %s is %s at %s, but its air date and name are those of %s", e.Code(), at(told[0]), name, at(seen))}
		case len(told) > 0:
			out[e.ID] = move{to: told}
		case sure:
			out[e.ID] = move{to: []int{seen}}
		default:
			weak = append(weak, e)
			continue
		}
		m := out[e.ID]
		if len(m.to) == 0 || e.SourceID == "" {
			continue
		}
		same := in[m.to[0]].Season == e.Season && in[m.to[0]].Number == e.Number
		if was, ok := sameSeason[e.Season]; !ok || was {
			sameSeason[e.Season] = same
		}
	}
	// What has no date or name goes by its number, if the season's other
	// episodes all keep theirs, or there's nothing else to compare with.
	for _, e := range weak {
		i, ok := slot[[2]int{e.Season, e.Number}]
		was, is := episodeName(e.Name), ""
		if ok {
			is = episodeName(in[i].Name)
		}
		switch {
		case !ok:
			out[e.ID] = move{absent: true, reason: fmt.Sprintf("%s has no %s, and no episode there has its air date or name", name, e.Code())}
		case near(e.Aired, in[i].Aired, 36*time.Hour):
			out[e.ID] = move{reason: fmt.Sprintf("%s's list seems shifted around %s: other episodes there fit its air date as well", name, e.Code())}
		case !e.Aired.IsZero() && !in[i].Aired.IsZero():
			out[e.ID] = move{reason: fmt.Sprintf("%s aired on another date at %s, and has another name", e.Code(), name)}
		case was != "" && is != "" && was != is:
			out[e.ID] = move{reason: fmt.Sprintf("%s is %q, but %q at %s", e.Code(), e.Name, in[i].Name, name)}
		case sameSeason[e.Season] || !listed || e.Pending && !from.Provider.OnePerTitle(metadata.Series):
			// A season's own entry says nothing about the files of other seasons;
			// those go by the number in their name, as in any series.
			out[e.ID] = move{to: []int{i}}
		default:
			out[e.ID] = move{reason: fmt.Sprintf("there's no air date or name to tell whether %s is the same episode at %s", e.Code(), name)}
		}
	}
	// Two episodes on one place: only right when the lists join them.
	users := map[int][]Episode{}
	for _, e := range have {
		for _, i := range out[e.ID].to {
			users[i] = append(users[i], e)
		}
	}
	for i, es := range users {
		if len(es) < 2 {
			continue
		}
		for _, e := range es {
			if slices.Contains(lists(e), i) {
				continue
			}
			out[e.ID] = move{reason: fmt.Sprintf("%s and %s would be the same episode at %s", es[0].Code(), es[1].Code(), name)}
		}
	}
	return out
}

// translated asks the anime lists where an episode is.
func translated(ix *animelists.Index, from, to metadata.ID, e Episode, slot map[[2]int]int, abs map[int][]int) []int {
	s := e.slot()
	if !from.Provider.OnePerTitle(metadata.Series) {
		// Such an entry is one season, and its episodes count from 1 whatever
		// season they were given here (seasonFor).
		if !e.Pending && s.Season > 0 {
			s.Season = 1
		}
		if s.Season > 1 {
			return nil
		}
	}
	at, ok := ix.Translate(from, to, s)
	if !ok {
		return nil
	}
	var out []int
	for _, n := range append([]int{at.Number}, at.Also...) {
		if at.Season == animelists.AbsoluteSeason {
			if len(abs[n]) != 1 {
				return nil
			}
			out = append(out, abs[n][0])
			continue
		}
		i, ok := slot[[2]int{at.Season, n}]
		if !ok {
			return nil
		}
		out = append(out, i)
	}
	return out
}

// byEvidence finds the one episode with the same air date and name, else the
// one with the same number and either, if the lists line up there, else the only one with the same date,
// else the only one with the same name where a date is missing.
func byEvidence(e Episode, have []Episode, in []metadata.Episode) (int, bool) {
	const day = 36 * time.Hour // time zones
	name := episodeName(e.Name)
	var both, dated, named []int
	slot := -1
	for i, x := range in {
		d := near(e.Aired, x.Aired, day)
		n := name != "" && episodeName(x.Name) == name
		if d && n {
			both = append(both, i)
		}
		if d {
			dated = append(dated, i)
		}
		if n && (e.Aired.IsZero() || x.Aired.IsZero()) {
			named = append(named, i)
		}
		if x.Season == e.Season && x.Number == e.Number && (d || n && !far(e.Aired, x.Aired)) {
			slot = i
		}
	}
	if len(both) == 1 {
		return both[0], true
	}
	if slot >= 0 && lined(e, slot, name, have, in) {
		return slot, true
	}
	if len(both) == 0 && len(dated) == 1 {
		// Only if it's as unique on this side.
		n := 0
		for _, x := range have {
			if near(e.Aired, x.Aired, day) {
				n++
			}
		}
		if n == 1 {
			return dated[0], true
		}
	}
	if len(both) == 0 && len(dated) == 0 && len(named) == 1 {
		return named[0], true
	}
	return 0, false
}

// lined reports whether the lists line up around an episode with the same
// number, so that one isn't merely shifted against the other: no other episode
// fits the date better, and as many share it on both sides.
func lined(e Episode, slot int, name string, have []Episode, in []metadata.Episode) bool {
	if e.Aired.IsZero() || in[slot].Aired.IsZero() || name != "" && episodeName(in[slot].Name) == name {
		return true
	}
	const sameDay = 12 * time.Hour
	here, there, exact := 0, 0, near(in[slot].Aired, e.Aired, sameDay)
	for _, x := range have {
		if near(x.Aired, e.Aired, sameDay) {
			here++
		}
		if !exact && x.ID != e.ID && near(x.Aired, in[slot].Aired, sameDay) {
			return false
		}
	}
	for i, x := range in {
		if near(x.Aired, in[slot].Aired, sameDay) {
			there++
		}
		if !exact && i != slot && near(x.Aired, e.Aired, sameDay) {
			return false
		}
	}
	return here == there
}

func near(a, b time.Time, within time.Duration) bool {
	return !a.IsZero() && !b.IsZero() && a.Sub(b).Abs() <= within
}

func far(a, b time.Time) bool { return !a.IsZero() && !b.IsZero() && !near(a, b, 60*24*time.Hour) }

// episodeName folds an episode's name for comparing, or gives "" for one that
// says nothing, such as "Episode 5" or "TBA".
func episodeName(s string) string {
	key := MatchKey(s)
	switch strings.TrimFunc(key, func(r rune) bool { return unicode.IsDigit(r) || unicode.IsSpace(r) }) {
	case "", "episode", "ep", "chapter", "part", "folge", "tba", "tbd", "第話", "第集", "第", "話", "集", "화", "제화":
		return ""
	}
	return key
}

// entryTrack is the track choice for a title's first list from id: an anime
// entry is one season, whichever number that has.
func entryTrack(mode TrackMode, id metadata.ID) TrackMode {
	if mode == TrackFirstSeason && entrySource(id.Provider) {
		return TrackAll
	}
	return mode
}
