package recommend

import (
	"fmt"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
)

// Selection is the first part of the preview. Use TemplateID with
// guidesync.Service.Draft for a new profile. For an existing profile use the
// profile itself, not a new draft; its template and user edits stay intact.
type Selection struct {
	Guide      customformat.Origin `json:"guide"`
	TemplateID string              `json:"template_id,omitempty"`
	Conflicts  []Conflict          `json:"conflicts,omitempty"`
}

func conflict(questions []string, message string) Conflict {
	return Conflict{Questions: questions, Text: message}
}

// Select chooses from accepted templates only. A blank Settings default means
// TRaSH, not a license to mix or silently fall back to Dictionarry. A different
// guide can be requested explicitly for a new profile.
func Select(p Preferences, defaultGuide customformat.Origin, accepted []guide.Snapshot, current *profile.Profile) (Selection, error) {
	if err := p.Validate(Questions()); err != nil {
		return Selection{}, err
	}
	if defaultGuide == "" {
		defaultGuide = customformat.TRaSH
	}
	if !defaultGuide.IsGuide() {
		return Selection{}, fmt.Errorf("invalid default guide %q", defaultGuide)
	}
	g := p.Guide
	if g == "" {
		g = defaultGuide
	}
	out := Selection{Guide: g}
	app := customformat.AppFor(p.Library)
	if current != nil {
		if current.App != app {
			return Selection{}, fmt.Errorf("profile is for %s, library requires %s", current.App.Name(), app.Name())
		}
		builtOn := current.Guide
		if builtOn == "" && current.Origin.IsGuide() {
			builtOn = current.Origin
		}
		if builtOn != "" {
			out.Guide = builtOn
			if p.Guide != "" && p.Guide != builtOn {
				out.Conflicts = append(out.Conflicts, conflict(nil, fmt.Sprintf("This profile is built on %s. Create a new %s profile instead of switching guides.", builtOn.Name(), p.Guide.Name())))
			}
		}
		out.TemplateID = current.GuideID
		if len(out.Conflicts) == 0 && current.Origin == customformat.Dictionarry &&
			(p.answer("resolution") != "" || p.answer("source") != "" || p.answer("hdr") != "") {
			// Dictionarry's templates carry quality-specific blocks and score
			// thresholds; changing allowed qualities is not a template migration.
			s, _ := snapshot(accepted, builtOn)
			same := slices.ContainsFunc(s.Profiles, func(t guide.Profile) bool {
				return t.App == app && t.GuideID == current.GuideID && dictionarryTemplateCompatible(p, t)
			})
			if !same {
				out.Conflicts = append(out.Conflicts, conflict([]string{"resolution", "source", "hdr"},
					"The requested answers need a different Dictionarry template. Create a new profile rather than silently carrying the old template's scores and limits to it."))
			}
		}
		return out, nil
	}
	s, ok := snapshot(accepted, g)
	if ok {
		for _, id := range templateCandidates(p, g) {
			var matches []guide.Profile
			for _, tpl := range s.Profiles {
				if tpl.App == app && (tpl.GuideID == id || slices.Contains(tpl.RenamedFrom, id)) {
					matches = append(matches, tpl)
				}
			}
			if len(matches) == 1 {
				out.TemplateID = matches[0].GuideID
				return out, nil
			}
			if len(matches) > 1 {
				out.Conflicts = append(out.Conflicts, conflict(nil, fmt.Sprintf("%s template identity %q is ambiguous after a rename. Review the accepted templates.", g.Name(), id)))
				return out, nil
			}
		}
	}
	out.Conflicts = append(out.Conflicts, conflict(nil, fmt.Sprintf("No suitable accepted %s template. Accept the guide's templates first, or explicitly choose the other guide for a new profile.", g.Name())))
	return out, nil
}

func snapshot(ss []guide.Snapshot, g customformat.Origin) (guide.Snapshot, bool) {
	for _, s := range ss {
		if s.Guide == g {
			return s, true
		}
	}
	return guide.Snapshot{}, false
}

// An unanswered source is not the highest allowed source: Balanced
// templates can allow Blu-ray or remux. Derive the omitted selection from
// the accepted template's identity (or verified rename history), not from
// its editable quality list. Efficient is deliberately a candidate for both
// WEB and Blu-ray. An unknown identity doesn't authorize migration.
func dictionarryTemplateCompatible(p Preferences, t guide.Profile) bool {
	compatible := func(id string) (known, matches bool) {
		res, name, ok := strings.Cut(id, " ")
		if !ok || (res != "720p" && res != "1080p" && res != "2160p") {
			return false, false
		}
		var sources []string
		switch name {
		case "Balanced":
			sources = []string{"web"}
		case "Quality", "Quality HDR":
			sources = []string{"bluray"}
		case "Remux":
			sources = []string{"remux"}
		case "Efficient":
			sources = []string{"web", "bluray"}
		default:
			return false, false
		}
		if res == "720p" && name == "Quality" {
			// 720p Quality is a shared candidate regardless of source.
			sources = []string{"web", "bluray", "remux"}
		}
		for _, source := range sources {
			next := Preferences{Library: p.Library, Answers: map[string][]string{
				"resolution": {res}, "source": {source},
			}}
			if name == "Quality HDR" {
				next.Answers["hdr"] = []string{"hdr10"}
			}
			for k, v := range p.Answers {
				if len(v) != 0 {
					next.Answers[k] = v
				}
			}
			if slices.Contains(templateCandidates(next, customformat.Dictionarry), id) {
				return true, true
			}
		}
		return true, false
	}
	// Prefer the current canonical identity. When a renamed identity isn't
	// recognized, all recognized aliases must agree that the answers fit.
	if known, matches := compatible(t.GuideID); known {
		return matches
	}
	found := false
	for _, alias := range t.RenamedFrom {
		if known, matches := compatible(alias); known {
			if !matches {
				return false
			}
			found = true
		}
	}
	return found
}

// These are guide identities, not mutable display names. Dictionarry's
// upstream identity is the name; its proven rename history is honored.
func templateCandidates(p Preferences, g customformat.Origin) []string {
	res, src := p.answer("resolution"), p.answer("source")
	if res == "" {
		res = "1080p"
	}
	if src == "" {
		if p.Library.Anime() {
			src = "remux"
		} else {
			src = "web"
		}
	}
	if g == customformat.Dictionarry {
		if res == "720p" {
			return []string{"720p Quality", "1080p Balanced"}
		}
		switch src {
		case "remux":
			return []string{res + " Remux"}
		case "bluray":
			if res == "1080p" && p.answer("hdr") != "" && p.answer("hdr") != "sdr" {
				return []string{"1080p Quality HDR", "1080p Quality", "1080p Efficient"}
			}
			return []string{res + " Quality", res + " Efficient"}
		default:
			return []string{res + " Balanced", res + " Efficient"}
		}
	}
	if p.Library.Anime() {
		if customformat.AppFor(p.Library) == customformat.Sonarr {
			return []string{"20e0fc959f1f1704bed501f23bdae76f"}
		}
		return []string{"722b624f9af1e492284c4bc842153a38"}
	}
	if customformat.AppFor(p.Library) == customformat.Sonarr {
		if res == "2160p" {
			if src != "web" {
				return []string{"76a5053bdb2d1e4a8f16a69a37d46c12"}
			}
			return []string{"d1498e7d189fbe6c7110ceaabb7473e6"}
		}
		if src != "web" {
			return []string{"fe9470e577c300a5ad9a3274f6d1cdf2"}
		}
		return []string{"72dae194fc92bf828f32cde7744e51a1"}
	}
	if res == "2160p" {
		switch src {
		case "remux":
			return []string{"fd161a61e3ab826d3a22d53f935696dd"}
		case "bluray":
			return []string{"64fb5f9858489bdac2af690e27c8f42f"}
		default:
			return []string{"0537bd27bcf8da604f30a862343b1742"}
		}
	}
	switch src {
	case "remux":
		return []string{"9ca12ea80aa55ef916e3751f4b874151"}
	case "bluray":
		return []string{"d1d67249d3890e49bc12e275d989a7e9"}
	default:
		return []string{"e8c5acb741363a0dbda67d3978f4912f"}
	}
}
