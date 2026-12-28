package library

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/KRDucky/curator/internal/metadata"
)

// reviewRecordedNFO refreshes local metadata for a previously recorded
// media file. Its ownership and episode links remain as they were. A
// contradictory edit goes to Needs you, not to a destructive re-import.
func (s *Service) reviewRecordedNFO(ctx context.Context, rf RootFolder, t Title, existing MediaFile, f foundFile, eps []Episode, obs []nfoObservation, notes *[]string, check **titleCheck, wasUnmatched bool, res *FileCounts) error {
	var parsed ParsedFile
	if len(existing.Parsed) != 0 {
		if err := json.Unmarshal(existing.Parsed, &parsed); err != nil {
			return fmt.Errorf("read parsed media information: %w", err)
		}
	}
	// Retain evidence read from the filename originally; replace only
	// the NFO evidence and sidecar paths with the current observations.
	// Keep other JSON keys (later importer/probe data) intact.
	oldNFO := len(parsed.NFOPaths) > 0
	ev := titleNFOEvidence(obs)
	if len(obs) == 0 && !oldNFO && !wasUnmatched {
		return nil
	}
	problem := nfoProblem(obs, notes, true)
	if problem == "" && len(ev) > 0 {
		if *check == nil {
			c, err := s.newTitleCheck(ctx, t, notes)
			if err != nil {
				return err
			}
			*check = c
		}
		why, _, err := (*check).check(ctx, ev, eps, existing.EpisodeIDs)
		if err != nil {
			return err
		}
		problem = why
	}
	if problem == "" && t.Kind == metadata.Series {
		n := nfoEpisodes(t, eps, obs, notes)
		if n.problem != "" {
			problem = n.problem
		} else if n.used && !n.same(placementForIDs(eps, existing.EpisodeIDs, nil)) {
			problem = "NFO episode numbering disagrees with the recorded episode association"
		} else {
			problem = seasonNFOProblem(n, eps, existing.EpisodeIDs, nil)
		}
		if problem == "" {
			problem = s.wrongPart(t, eps, ev, existing.EpisodeIDs, nil, nil)
		}
	}
	var current []Evidence
	for _, e := range parsed.Evidence {
		if e.Origin != OriginNFO {
			current = append(current, e)
		}
	}
	parsed.Evidence = append(current, ev...)
	parsed.NFOPaths = nfoPaths(obs)
	// Update only the NFO provenance fields, leaving the historical parsed
	// filename and links intact. PostgreSQL JSONB avoids rewriting unrelated
	// metadata added by later milestones.
	evJSON, err := json.Marshal(parsed.Evidence)
	if err != nil {
		return err
	}
	pathsJSON, err := json.Marshal(parsed.NFOPaths)
	if err != nil {
		return err
	}
	_, err = s.store.db.ExecContext(ctx, `UPDATE media_files SET parsed =
		jsonb_set(jsonb_set(parsed,'{evidence}',?::jsonb),'{nfoPaths}',?::jsonb)
		WHERE id=? AND (parsed->'evidence',parsed->'nfoPaths') IS DISTINCT FROM (?::jsonb,?::jsonb)`,
		string(evJSON), string(pathsJSON), existing.ID, string(evJSON), string(pathsJSON))
	if err != nil {
		return err
	}
	if problem != "" {
		b, err := json.Marshal(parsed)
		if err != nil {
			return err
		}
		size := f.size
		if err := putUnmatched(ctx, s.store.db, &Unmatched{
			Path: f.path, Kind: UnmatchedFile, Library: t.Library, RootFolderID: rf.ID,
			TitleID: t.ID, Reason: "NFO review: " + problem, Parsed: b, Size: &size,
		}); err != nil {
			return err
		}
		if !wasUnmatched {
			res.Unmatched++
		}
		*notes = append(*notes, fmt.Sprintf("%s: %s", f.path, problem))
	} else if wasUnmatched {
		// Do not clear unrelated review entries.
		_, err := s.store.db.ExecContext(ctx, "DELETE FROM unmatched WHERE path=? AND starts_with(reason,?)", f.path, "NFO review: ")
		if err != nil {
			return err
		}
	}
	return nil
}

// isNFOReview is used when deciding whether a sidecar export is safe.
func isNFOReview(reason string) bool {
	return strings.HasPrefix(reason, "NFO review: ")
}
