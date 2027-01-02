package library

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KRDucky/curator/internal/library/nfo"
	"github.com/KRDucky/curator/internal/metadata"
)

func TestEpisodeRecoveryPreviewsLinkedAnimeAndPreservesSourceUntilConfirmed(t *testing.T) {
	f := newEvidenceFixture(t)
	id := anilist("1400")
	item, m, err := f.meta.Get(f.ctx, metadata.Series, id)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.anime, "Split Show (2018)")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	ti, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryAnime, Item: item, Source: id, Name: m.Name, Year: m.Year, Path: dir, Track: TrackAll})
	if err != nil {
		t.Fatal(err)
	}
	report, err := f.svc.RecoverEpisodes(f.ctx, ti)
	if err != nil || report.Preview == nil || report.Count != 7 || report.Preview.To != tvdb("6000") {
		t.Fatal(report, err)
	}
	unchanged, err := f.lib.Title(f.ctx, ti.ID)
	if err != nil || unchanged.Source() != id {
		t.Fatal(unchanged, err)
	}
	before, err := f.lib.Episodes(f.ctx, ti.ID)
	if err != nil || len(before) != 0 {
		t.Fatal(before, err)
	}
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: report.Preview.To, Episodes: true, Token: report.Preview.Token}); err != nil {
		t.Fatal(err)
	}
	if now, err := f.lib.Title(f.ctx, ti.ID); err != nil || now.Source() != id || now.EpisodeSource() != tvdb("6000") || now.Name != ti.Name || now.Path != ti.Path {
		t.Fatalf("only the episodes change: %+v, %v", now, err)
	}
	eps, err := f.lib.Episodes(f.ctx, ti.ID)
	if err != nil || len(eps) != report.Count {
		t.Fatal(len(eps), err)
	}
}

func TestEpisodeRecoveryNoLinkedListingDoesNotInventEpisodes(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.mustAdopt(t, f.anime, "Nowhere Anime (2011)", anilist("1950"), "Nowhere Anime - S01E01.mkv").Title
	report, err := f.svc.RecoverEpisodes(f.ctx, *ti)
	if err != nil || report.Preview != nil || report.Count != 0 || len(report.Notes) == 0 {
		t.Fatal(report, err)
	}
}

func TestEpisodeRecoveryRetriesSelectedListingOnlyWhenEmpty(t *testing.T) {
	f := newEvidenceFixture(t)
	id := tvdb("6000")
	listed := f.meta.episodes[id]
	delete(f.meta.episodes, id)
	ti := f.splitTitle(t, "Season 01/a - S01E01.mkv")
	f.meta.episodes[id] = listed
	cfg := NFOSettings{Read: true, AutoWrite: true, Detail: nfo.IdentificationOnly}
	if err := f.lib.SetNFOSettings(f.ctx, ti.Library, cfg); err != nil {
		t.Fatal(err)
	}
	report, err := f.svc.RecoverEpisodes(f.ctx, ti)
	if err != nil || report.Preview != nil || report.Count != 7 {
		t.Fatal(report, err)
	}
	before, err := f.lib.Episodes(f.ctx, ti.ID)
	if err != nil || len(before) != 7 {
		t.Fatal(len(before), err)
	}
	_, err = f.svc.RecoverEpisodes(f.ctx, ti)
	if refusal, ok := IsRefused(err); !ok || refusal.Reason != "The episode list has changed. Reopen the title." {
		t.Fatal(err)
	}
	after, err := f.lib.Episodes(f.ctx, ti.ID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("populated listing changed", err)
	}
	var queued int
	if err := f.db.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind=?", JobNFOExport).Scan(f.ctx, &queued); err != nil || queued != 1 {
		t.Fatal(queued, err)
	}
}
