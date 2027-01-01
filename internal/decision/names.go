package decision

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

// Describe is what's known of a title, from the database alone.
func (s *Service) Describe(ctx context.Context, row library.Title) (Title, error) {
	t := Title{Title: row}
	item, err := s.items.Get(ctx, row.ItemID)
	if err != nil {
		return t, err
	}
	t.IDs = item.IDs
	info, found, err := s.cfg.Metadata.Stored(ctx, row.Kind, row.Source())
	if !found {
		info = metadata.Title{Kind: row.Kind, Name: row.Name, Year: row.Year}
	}
	t.Info = info
	return t, err
}

// FormatsInNames are the custom formats of each file that the user wants in
// names. Like a score, they are of the title's profile.
func (s *Service) FormatsInNames(ctx context.Context, t Title, files []library.MediaFile) (map[uuid.UUID][]string, error) {
	p, by, err := s.profiles.ForTitle(ctx, t.ID)
	if errors.Is(err, profile.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j, err := s.judge(ctx, t.Library, p, by)
	if err != nil {
		return nil, err
	}
	shown := map[uuid.UUID]bool{}
	for _, f := range j.engine.rules.Formats {
		shown[f.ID] = f.Effective().IncludeWhenRenaming
	}
	out := map[uuid.UUID][]string{}
	for _, f := range files {
		file, _, err := fileRelease(fileFrom(f), Input{Library: t.Library, Title: &t, Now: s.cfg.Now()})
		if err != nil {
			return nil, err
		}
		for _, m := range j.engine.matchers {
			if r := m.Evaluate(file); shown[r.FormatID] && r.Outcome == customformat.Met {
				out[f.ID] = append(out[f.ID], r.Name)
			}
		}
		slices.Sort(out[f.ID])
	}
	return out, nil
}
