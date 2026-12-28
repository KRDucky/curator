package profile

import (
	"testing"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/google/uuid"
)

func TestWizardScoreOwnershipManualTakeoverAndClear(t *testing.T) {
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	p := Profile{Scores: []Score{{FormatID: a, Guide: ptr(12)}, {FormatID: b, User: ptr(9)}}}
	if err := p.SetWizardScore(a, "hdr", 500); err != nil {
		t.Fatal(err)
	}
	if err := p.SetWizardScore(b, "hdr", 9); err == nil {
		t.Fatal("claimed manual score")
	}
	if err := p.SetWizardScore(a, "codec", 500); err == nil {
		t.Fatal("claimed other question's score")
	}
	if err := p.SetWizardScore(c, "hdr", 700); err != nil {
		t.Fatal(err)
	}
	if err := p.SetWizardScore(d, "audio", 800); err != nil {
		t.Fatal(err)
	}
	p.SetScore(a, ptr(500)) // equal value; now owned by user
	p.ClearWizardScores("hdr")
	if p.ScoreOf(c) != nil || p.ScoreOf(a).WizardQuestion != "" || p.ScoreOf(a).Value() != 500 ||
		p.ScoreOf(b).WizardQuestion != "" || p.ScoreOf(b).Value() != 9 || p.ScoreOf(d).WizardQuestion != "audio" {
		t.Fatalf("wrong ownership after clearing: %+v", p.Scores)
	}
	p.SetScore(a, nil)
	if s := p.ScoreOf(a); s.Value() != 12 || s.WizardQuestion != "" {
		t.Fatal("guide value not restored")
	}
}

func TestWizardScoreMigrationPreservesNumbers(t *testing.T) {
	f := newFixture(t)
	a := f.format(customformat.User, "", "a")
	p := f.manual("wizard migration", a)
	// A legacy user score is manual, and adding a marker to it directly is
	// only for this migration round trip.
	f.exec("UPDATE quality_profile_scores SET user_score=321 WHERE profile_id=? AND format_id=?", p.ID, a.ID)
	f.exec("UPDATE quality_profile_scores SET wizard_question='hdr' WHERE profile_id=? AND format_id=?", p.ID, a.ID)
	if _, err := f.db.Bun.ExecContext(f.ctx, "UPDATE quality_profile_scores SET user_score=NULL, guide_score=321 WHERE profile_id=? AND format_id=?", p.ID, a.ID); err == nil {
		t.Fatal("database accepted wizard ownership without an override")
	}
	m, err := db.NewMigrator(f.db)
	f.must(err)
	f.must(m.DownTo(f.ctx, 12))
	var value int
	f.must(f.db.Bun.NewRaw("SELECT user_score FROM quality_profile_scores WHERE profile_id=? AND format_id=?", p.ID, a.ID).Scan(f.ctx, &value))
	if value != 321 {
		t.Fatalf("downgrade lost score: %d", value)
	}
	f.must(m.UpTo(f.ctx, 13))
	got, err := f.s.Get(f.ctx, p.ID)
	f.must(err)
	if s := got.ScoreOf(a.ID); s == nil || s.Value() != 321 || s.WizardQuestion != "" {
		t.Fatalf("legacy row after upgrade: %+v", s)
	}
}
