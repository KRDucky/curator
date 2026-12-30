package server

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	cf "github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/profile/guidesync"
	"github.com/KRDucky/curator/internal/profile/recommend"
	"github.com/google/uuid"
)

type wizardRequest struct {
	Guide   cf.Origin
	Answers map[string][]string
	Name    string
	ID      uuid.UUID
	Preview string
}

// Never accept generated scores from the client. Recompute the recommendation
// and bind confirmation to the profile, current revision and guide content.
func (a *Application) profileWizard(w http.ResponseWriter, r *http.Request, lib metadata.Library, formats []cf.Format, in wizardRequest, save bool) error {
	ctx := r.Context()
	prefs := recommend.Preferences{Library: lib, Guide: in.Guide, Answers: in.Answers}
	if !in.Guide.IsGuide() || prefs.Validate(recommend.Questions()) != nil {
		problem(w, 422, "Check the guide and answers for this library.")
		return nil
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.ID == uuid.Nil && in.Name == "" {
		problem(w, 422, "Name the new profile.")
		return nil
	}
	sync := guide.NewSync(guide.NewStore(a.db), guidesync.Adapter{})
	svc := guidesync.NewService(a.db, a.profiles, sync)
	input := recommend.Input{Formats: formats, DefaultGuide: in.Guide}
	if in.ID != uuid.Nil {
		current, err := a.profiles.Get(ctx, in.ID)
		if errors.Is(err, profile.ErrNotFound) || err == nil && (current.App != cf.AppFor(lib) || current.Origin != in.Guide) {
			problem(w, 409, "Reopen the profile in its original guide and library.")
			return nil
		}
		if err != nil {
			return err
		}
		input.Current = &current
	}
	snap, err := sync.AcceptedSnapshot(ctx, in.Guide)
	if err != nil {
		return err
	}
	input.Accepted = []guide.Snapshot{snap}
	sel, err := recommend.Select(prefs, in.Guide, input.Accepted, input.Current)
	if err != nil {
		return err
	}
	conflicts := func(items []recommend.Conflict) {
		if save {
			writeJSON(w, http.StatusConflict, map[string]any{"error": items[0].Text + " Review the profile again before saving.", "conflicts": items})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"conflicts": items})
	}
	if len(sel.Conflicts) > 0 {
		conflicts(sel.Conflicts)
		return nil
	}
	if input.Current == nil {
		draft, err := svc.Draft(ctx, in.Guide, cf.AppFor(lib), sel.TemplateID)
		if err != nil {
			return err
		}
		input.Draft = &draft
	}
	result, err := recommend.Preview(prefs, input)
	if err != nil {
		return err
	}
	if len(result.Conflicts) > 0 {
		conflicts(result.Conflicts)
		return nil
	}
	p := result.Profile
	var changes []recommend.Change
	if input.Current == nil {
		if p.Edits == nil {
			p.Edits = &profile.Edits{}
		}
		p.Edits.Name = &in.Name
	} else {
		changes = recommend.Diff(*input.Current, p)
	}
	raw, err := json.Marshal([]any{prefs, p, result.Formats, result.Sizes})
	if err != nil {
		return err
	}
	token := fmt.Sprintf("%x", sha256.Sum256(raw))
	if !save {
		scores := map[uuid.UUID]int{}
		for _, score := range p.Scores {
			scores[score.FormatID] = score.Value()
		}
		writeJSON(w, 200, map[string]any{"preview": token, "name": p.EffectiveName(), "template": p.Name, "settings": p.Effective(), "scores": scores, "reasons": result.Reasons, "changes": changes})
		return nil
	}
	if token != in.Preview {
		problem(w, 409, "The recommendation changed. Preview it again before saving.")
		return nil
	}
	var saved profile.Profile
	if input.Current == nil {
		saved, err = svc.Create(ctx, p)
	} else {
		saved, err = svc.Replace(ctx, p)
	}
	var refused *profile.Refused
	switch {
	case errors.As(err, &refused):
		problem(w, 422, refused.Reason)
	case errors.Is(err, profile.ErrStale), errors.Is(err, profile.ErrNotFound):
		problem(w, 409, "The profile or guide changed. Preview again.")
	case err != nil:
		return err
	default:
		writeJSON(w, 200, map[string]any{"id": saved.ID})
	}
	return nil
}
