package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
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
	Title    uuid.UUID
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

	seasons  []metadata.Season
	incoming []metadata.Episode
	have     []Episode
	moves    map[uuid.UUID]move
	state    string
}

// SourceChange applies a preview.
type SourceChange struct {
	Title    uuid.UUID   `json:"title"`
	To       metadata.ID `json:"to"`
	Ordering string      `json:"ordering,omitempty"`
	Token    string      `json:"token"`
	// Place puts files on episodes of the new source by hand, as season and
	// number. A file that needs you and isn't here stays recorded without an
	// episode, and is listed under Needs you.
	Place map[uuid.UUID][][2]int `json:"place,omitempty"`
}

// move is where one episode goes: indexes into the new list, or why not.
type move struct {
	to     []int
	reason string
}

// PreviewSource shows what changing a title's metadata source, or its episode
// order, would do. The new ID has to be known as the same title's.
func (s *Service) PreviewSource(ctx context.Context, title uuid.UUID, to metadata.ID, ordering string) (SourcePlan, error) {
	p := SourcePlan{Title: title, To: to, Ordering: ordering}
	t, err := s.store.Title(ctx, title)
	if err != nil {
		return p, err
	}
	p.From = t.Source()
	if to == t.Source() && ordering == t.Ordering {
		return p, refuse(fmt.Sprintf("%s already gets its metadata from there", t.Name))
	}
	if t.Kind == metadata.Series && !listsEpisodes(to.Provider) {
		return p, refuse(fmt.Sprintf("%s has no episode lists, so it can't number a series' episodes; its ID is kept with the title", to.Provider.Name()))
	}
	item, m, err := s.meta.Get(ctx, t.Kind, to)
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
	if t.SourceProvider.OnePerTitle(t.Kind) && to.Provider.OnePerTitle(t.Kind) {
		was := metadata.Title{Name: t.Name, Year: t.Year}
		if _, m, err := s.meta.Get(ctx, t.Kind, t.Source()); err == nil {
			was = m
		} else if ctx.Err() != nil {
			return p, ctx.Err()
		}
		if !alike(was, m) {
			return p, refuse(fmt.Sprintf("%s is linked to %s but is %s there, which doesn't look like the same title; remove the link if it's wrong",
				tagText(to), nameYear(was), nameYear(m)))
		}
	}
	if err := s.stillIdentified(ctx, t); err != nil {
		return p, err
	}
	p.Name, p.Year = m.Name, m.Year
	p.Folder, p.NewFolder = t.Path, newFolder(t, to)
	if t.Kind == metadata.Series {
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
	files, films := []MediaFile(nil), []LinkedFilm(nil)
	if p.have, err = s.store.Episodes(ctx, title); err != nil {
		return p, err
	}
	if files, err = s.store.Files(ctx, title); err != nil {
		return p, err
	}
	if films, err = s.store.LinkedFilms(ctx, title); err != nil {
		return p, err
	}
	if p.state, err = titleState(ctx, s.store.db, title); err != nil {
		return p, err
	}
	var ix *animelists.Index
	if s.anime != nil && t.Ordering == "" && ordering == "" {
		ix, _ = s.anime.Index()
	}
	p.moves = mapEpisodes(ix, t.Source(), to, p.have, p.incoming)

	code := map[uuid.UUID]string{}
	for _, e := range p.have {
		code[e.ID] = e.Code()
	}
	if t.Kind == metadata.Series {
		for _, f := range files {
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
	list, err := json.Marshal(p.incoming)
	if err != nil {
		return p, err
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{p.state, to.String(), ordering, p.Name, string(list)}, "\x00")))
	p.Token = hex.EncodeToString(sum[:])
	return p, nil
}

// stillIdentified refuses when the IDs in a title's folder name and NFOs don't
// all lead to it. It says nothing about a folder without IDs, or one that
// isn't there.
func (s *Service) stillIdentified(ctx context.Context, t Title) error {
	if _, err := os.Stat(t.Path); err != nil {
		return nil
	}
	conf, err := s.store.Confiner(ctx)
	if err != nil {
		return err
	}
	rf, err := rootFolderFor(ctx, s.store.db, t.Path)
	if err != nil {
		return err
	}
	id, _, err := s.matchFolder(ctx, conf, rf, t.Path, t.Library, ReadFolderName(filepath.Base(t.Path), t.Kind))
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
		return refuse(fmt.Sprintf("it isn't certain that %s is %s: %s. Settle that before changing its metadata source", t.Path, t.Name, why))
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
// episodes, and which files and films are on them.
func titleState(ctx context.Context, idb bun.IDB, title uuid.UUID) (string, error) {
	var out string
	err := idb.NewRaw(`SELECT concat_ws('|',
		(SELECT concat_ws(',', item_id, source_provider, source_id, ordering, path) FROM titles WHERE id = ?0),
		(SELECT string_agg(concat_ws(',', id, season, number, absolute, source_id, name, aired), ';' ORDER BY id) FROM episodes WHERE title_id = ?0),
		(SELECT string_agg(concat_ws(',', file_id, episode_id), ';' ORDER BY file_id, episode_id) FROM episode_files WHERE title_id = ?0),
		(SELECT string_agg(concat_ws(',', episode_id, movie_item_id, linked), ';' ORDER BY episode_id) FROM linked_films WHERE title_id = ?0))`, title).Scan(ctx, &out)
	return out, err
}

// ChangeSource applies a preview: the title gets its metadata from the new
// source, files, Tracked choices and linked films follow their episodes, and a
// folder tagged with the old source's ID is renamed. All of it happens, or
// none. Doing it again finishes a change that was cut short.
func (s *Service) ChangeSource(ctx context.Context, c SourceChange) error {
	p, err := s.PreviewSource(ctx, c.Title, c.To, c.Ordering)
	if err != nil {
		return err
	}
	changed := refuse("the title or its metadata changed since the preview; look at the preview again")
	if p.Token != c.Token {
		return changed
	}
	slots := map[[2]int]int{}
	for i, e := range p.incoming {
		slots[[2]int{e.Season, e.Number}] = i
	}
	files, err := s.store.Files(ctx, c.Title)
	if err != nil {
		return err
	}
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
	var t Title
	renamed := false
	err = s.store.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if err := tx.NewSelect().Model(&t).Where("id = ?", c.Title).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "SELECT 1 FROM episodes WHERE title_id = ? FOR UPDATE", c.Title); err != nil {
			return err
		}
		state, err := titleState(ctx, tx, c.Title)
		if err != nil {
			return err
		}
		if state != p.state {
			return changed
		}
		t.SourceProvider, t.SourceID, t.Ordering = c.To.Provider, c.To.Value, c.Ordering
		if p.Name != "" {
			t.Name, t.SortName = p.Name, SortName(p.Name)
		}
		if _, err := tx.NewUpdate().Model((*Title)(nil)).
			Set("source_provider = ?, source_id = ?, ordering = ?, name = ?, sort_name = ?, year = ?, updated_at = now()",
				t.SourceProvider, t.SourceID, t.Ordering, t.Name, t.SortName, nullYear(p.Year)).
			Where("id = ?", t.ID).Exec(ctx); err != nil {
			return err
		}
		if t.Kind == metadata.Series {
			if err := p.apply(ctx, tx, t, files, place, s.now()); err != nil {
				return err
			}
		}
		if p.NewFolder == p.Folder {
			return nil
		}
		if err := recordMove(ctx, tx, p.Folder, p.NewFolder); err != nil {
			return err
		}
		t.Path = p.NewFolder
		// The disk comes last: whatever fails before leaves it alone.
		renamed, err = moveFolder(conf, p.Folder, p.NewFolder, files)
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
	s.log.Info("metadata source changed", "title", t.Name, "from", p.From.String(), "to", c.To.String())
	if t.Kind == metadata.Series {
		if _, err := s.findFilms(ctx, t, p.seasons); err != nil {
			s.log.Warn("linked films not updated after a change of source", "title", t.Name, "error", err)
		}
	}
	var notes []string
	s.queueAutomaticNFO(ctx, t, &notes)
	return nil
}

// undoMove puts the folder back when saving failed after it was renamed. If
// the database can't say which name it has, the folder stays, and doing the
// change again finishes it.
func (s *Service) undoMove(ctx context.Context, p SourcePlan, cause error) error {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	now, err := s.store.Title(ctx, p.Title)
	switch {
	case err != nil:
		return fmt.Errorf("%w; the folder is now %s, and changing the source again finishes it", cause, p.NewFolder)
	case now.Path == p.NewFolder:
		return nil // it was saved after all
	}
	if err := os.Rename(p.NewFolder, p.Folder); err != nil {
		return fmt.Errorf("%w; the folder couldn't be renamed back from %s: %v", cause, p.NewFolder, err)
	}
	return cause
}

// apply rewrites a series' episodes and what hangs on them.
func (p *SourcePlan) apply(ctx context.Context, tx bun.Tx, t Title, files []MediaFile, place map[uuid.UUID][]int, now time.Time) error {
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
	var added []Episode
	for i, in := range p.incoming {
		e := Episode{ID: rows[i], TitleID: t.ID, Season: in.Season, Number: in.Number, Absolute: in.Absolute,
			SourceID: in.SourceID, Name: in.Name, Aired: in.Aired, Runtime: in.Runtime}
		if e.ID == uuid.Nil {
			e.ID, e.Tracked = db.NewID(), trackNew(t, "", in, now)
			rows[i] = e.ID
			added = append(added, e)
			continue
		}
		if _, err := tx.NewUpdate().Model(&e).
			Column("season", "number", "absolute", "source_id", "name", "aired", "runtime", "pending", "note").
			Set("updated_at = now()").WherePK().Exec(ctx); err != nil {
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
				joinCodes(m.From), p.From.Provider.Name(), p.To.Provider.Name(), m.Reason),
		}); err != nil {
			return err
		}
	}
	return nil
}

// mapEpisodes finds where each episode of one list is in another. The anime
// lists say so for anime; air dates and names say so for everything, and when
// the two disagree the episode has no sure place. An equal number alone is
// not enough: that's exactly what providers differ in.
func mapEpisodes(ix *animelists.Index, from, to metadata.ID, have []Episode, in []metadata.Episode) map[uuid.UUID]move {
	out := make(map[uuid.UUID]move, len(have))
	slot, abs, byID := map[[2]int]int{}, map[int][]int{}, map[string]int{}
	for i, e := range in {
		slot[[2]int{e.Season, e.Number}], byID[e.SourceID] = i, i
		if e.Absolute > 0 {
			abs[e.Absolute] = append(abs[e.Absolute], i)
		}
	}
	name := to.Provider.Name()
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
		var told []int
		if ix != nil && from != to {
			told = translated(ix, from, to, e, slot, abs)
		}
		switch {
		case len(told) > 0 && sure && !slices.Contains(told, seen) && !near(e.Aired, in[told[0]].Aired, endLag):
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
		switch {
		case !ok:
			out[e.ID] = move{reason: fmt.Sprintf("%s has no %s, and no episode there has its air date or name", name, e.Code())}
		case near(e.Aired, in[i].Aired, 36*time.Hour):
			out[e.ID] = move{reason: fmt.Sprintf("%s's list seems shifted around %s: other episodes there fit its air date as well", name, e.Code())}
		case !e.Aired.IsZero() && !in[i].Aired.IsZero():
			out[e.ID] = move{reason: fmt.Sprintf("%s aired on another date at %s, and has another name", e.Code(), name)}
		case sameSeason[e.Season] || !listed:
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
			if ix != nil && from != to && slices.Contains(translated(ix, from, to, e, slot, abs), i) {
				continue
			}
			out[e.ID] = move{reason: fmt.Sprintf("%s and %s would be the same episode at %s", es[0].Code(), es[1].Code(), name)}
		}
	}
	return out
}

// translated asks the anime lists where an episode is.
func translated(ix *animelists.Index, from, to metadata.ID, e Episode, slot map[[2]int]int, abs map[int][]int) []int {
	at, ok := ix.Translate(from, to, e.slot())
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
