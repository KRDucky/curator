package decision

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

func TestCaseJudgesWithoutStoring(t *testing.T) {
	w := newWorld(t)
	w.profile()
	s := w.service()
	c, err := s.Open(w.ctx, w.title.ID)
	w.must(err)
	d, err := c.Judge(w.ctx, offer(goodName).Release, []uuid.UUID{w.eps[0].ID})
	w.must(err)
	if d.Verdict != Grabbed || len(d.Coverage.Episodes) != 1 {
		t.Fatalf("%s: %s", d.Verdict, d.Reason)
	}
	if rs, err := s.Store().List(w.ctx, w.title.ID, uuid.Nil, 10); err != nil || len(rs) != 0 {
		t.Fatalf("%d stored, %v", len(rs), err)
	}
	// Judged again from its trace alone, it comes out the same.
	again, err := c.Again(w.ctx, d)
	if err != nil || again.Verdict != d.Verdict || again.Reason != d.Reason || again.Score != d.Score {
		t.Fatalf("%+v %v", again, err)
	}
	passed := d.PassOver("A better release was picked")
	if err := passed.Validate(); err != nil || passed.Verdict != NotNeeded || passed.Reason != "A better release was picked" {
		t.Fatalf("%s %q %v", passed.Verdict, passed.Reason, err)
	}
	until := d.At.Add(time.Minute)
	later := d.Postpone("No client is up", until)
	if later.Validate() != nil || later.Verdict != Waiting || !later.WaitUntil.Equal(until) || passed.Postpone("x", until).Verdict != NotNeeded {
		t.Fatalf("%+v", later)
	}
	if d.Outcome(CheckTitle) != Passed || d.Outcome("none") != Skipped {
		t.Error("check outcomes")
	}
	rs, err := s.Save(w.ctx, d, passed, later)
	if err != nil || len(rs) != 3 {
		t.Fatal(rs, err)
	}
	if _, err := s.Open(w.ctx, uuid.New()); err == nil {
		t.Fatal("a title that isn't there was opened")
	}
}

// Only a release that would be grabbed can be passed over: the reason of any
// other says what is wrong with it.
func TestPassOverKeepsOtherVerdicts(t *testing.T) {
	d := decide(t, testRules(noAV1), offer(av1Name))
	if got := d.PassOver("x"); got.Verdict != Rejected || got.Reason != d.Reason {
		t.Fatal(got.Verdict, got.Reason)
	}
}

func TestCaseNames(t *testing.T) {
	w := newWorld(t)
	w.profile()
	c, err := w.service().Open(w.ctx, w.title.ID)
	w.must(err)
	want := []string{"Frieren: Beyond Journey's End", "Sousou no Frieren", "葬送のフリーレン", "Frieren at the Funeral"}
	if got := c.Names(); !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestCompare(t *testing.T) {
	r := testRules(scored{"Good group", `-GOOD\b`, 50})
	web := decide(t, r, offer(goodName))
	better := decide(t, r, offer(betterName))
	disc := decide(t, r, offer("Frieren.Beyond.Journeys.End.S01E01.1080p.BluRay.x264-GRP"))
	unlisted := decide(t, r, offer("Frieren.Beyond.Journeys.End.S01E01.480p.DVDRip.x264-GRP"))
	got := []Decision{unlisted, web, better, disc}
	slices.SortStableFunc(got, Compare)
	for i, want := range []Decision{disc, better, web, unlisted} {
		if got[i].Release.Name != want.Release.Name {
			t.Errorf("%d is %s, want %s", i, got[i].Release.Name, want.Release.Name)
		}
	}
}

func TestFinder(t *testing.T) {
	w := newWorld(t)
	w.profile()
	s := w.service()
	other, err := w.meta.Resolve(w.ctx, metadata.Series, []metadata.ID{pid(metadata.TVDB, "81797")}, "tvdb")
	w.must(err)
	_, err = w.lib.AddTitle(w.ctx, library.NewTitle{Library: metadata.LibraryAnime, Item: other, Source: pid(metadata.TVDB, "81797"),
		Name: "One Piece", Year: 1999, Path: "/data/anime/One Piece", Track: library.TrackNone})
	w.must(err)
	f, err := s.Finder(w.ctx)
	w.must(err)
	for name, want := range map[string]bool{
		goodName: true,
		groupTag + "Sousou no Frieren - 01 (WEB 1080p)":      true,
		"Unknown.Name.S01E01.1080p.WEB-DL-GRP {tvdb-424536}": true,
		"Unknown.Name.S01E01.1080p.WEB-DL-GRP":               false,
		"Unknown.Name.S01E01.1080p.WEB-DL-GRP {tvdb-1}":      false,
		"One.Piece.S01E01.1080p.WEB-DL-GRP":                  false, // not tracked
		"":                                                   false,
		"bad\x00\xff":                                        false,
	} {
		got, err := f.Titles(w.ctx, Release{Name: name})
		var ids []uuid.UUID
		if want {
			ids = []uuid.UUID{w.title.ID}
		}
		if err != nil || !slices.Equal(got, ids) {
			t.Errorf("%q: %v %v", name, got, err)
		}
	}
}
