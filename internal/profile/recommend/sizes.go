package recommend

import (
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

// sizeSet mirrors the decision service's accepted size selection: use the
// template's named set, else the guide/app/library default. The wizard does
// not manufacture size bounds or import a set from the other guide.
func sizeSet(lib metadata.Library, p profile.Profile, accepted []guide.Snapshot) guide.QualitySizes {
	from := p.Guide
	if p.Origin.IsGuide() {
		from = p.Origin
	}
	s, ok := snapshot(accepted, from)
	if !ok {
		return guide.QualitySizes{}
	}
	sets := slices.Clone(s.QualitySizes)
	slices.SortFunc(sets, func(a, b guide.QualitySizes) int { return strings.Compare(a.GuideID, b.GuideID) })
	for _, t := range s.Profiles {
		if t.App == p.App && t.GuideID == p.GuideID && t.QualitySizes != "" {
			for _, set := range sets {
				if set.App == p.App && set.GuideID == t.QualitySizes {
					set.Sizes = slices.Clone(set.Sizes)
					return set
				}
			}
		}
	}
	names := map[metadata.Library][]string{
		metadata.LibraryTV:          {"series", "sonarr"},
		metadata.LibraryAnime:       {"anime", "sonarr"},
		metadata.LibraryMovies:      {"movie", "radarr"},
		metadata.LibraryAnimeMovies: {"anime", "radarr"},
	}
	for _, name := range names[lib] {
		for _, set := range sets {
			if set.App == p.App && strings.EqualFold(set.Name, name) {
				set.Sizes = slices.Clone(set.Sizes)
				return set
			}
		}
	}
	return guide.QualitySizes{}
}
