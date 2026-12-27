// Package trash reads TRaSH-Guides' published JSON without contacting a
// server or changing the database. The repository's metadata.json is the
// manifest; files outside its relevant paths are not guide items.
package trash

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

const (
	maxFile  = 2 << 20
	maxFiles = 5000
	maxJSON  = 64 << 20
)

type reader struct {
	fs           fs.FS
	files, bytes int
}

// safePath rejects ambiguous and platform-dependent paths, including backslashes.
func safePath(p string) bool {
	return p != "." && fs.ValidPath(p) && !strings.ContainsAny(p, "\\:\x00")
}

// Inspect every path component before opening a file: DirFS alone may follow
// symlinks outside the root. The caller must not mutate the source during Read.
func (r *reader) stat(p string) (fs.DirEntry, error) {
	if !safePath(p) {
		return nil, fmt.Errorf("unsafe guide path %q", p)
	}
	parent := "."
	parts := strings.Split(p, "/")
	for i, part := range parts {
		entries, err := fs.ReadDir(r.fs, parent)
		if err != nil {
			return nil, err
		}
		var found fs.DirEntry
		for _, e := range entries {
			if e.Name() == part {
				found = e
				break
			}
		}
		if found == nil {
			return nil, fmt.Errorf("%s: %w", p, fs.ErrNotExist)
		}
		if found.Type()&fs.ModeSymlink != 0 || (!found.IsDir() && !found.Type().IsRegular()) {
			return nil, fmt.Errorf("%s: non-regular guide entry", p)
		}
		if i == len(parts)-1 {
			return found, nil
		}
		if !found.IsDir() {
			return nil, fmt.Errorf("%s: not a directory", path.Join(parent, part))
		}
		parent = path.Join(parent, part)
	}
	return nil, fmt.Errorf("invalid path %q", p)
}

func (r *reader) read(p string) ([]byte, error) {
	e, err := r.stat(p)
	if err != nil {
		return nil, err
	}
	if e.IsDir() {
		return nil, fmt.Errorf("%s: expected JSON file", p)
	}
	if r.files >= maxFiles {
		return nil, fmt.Errorf("too many guide files")
	}
	f, err := r.fs.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFile || r.bytes+len(b) > maxJSON {
		return nil, fmt.Errorf("guide JSON size limit exceeded at %s", p)
	}
	r.files++
	r.bytes += len(b)
	return b, nil
}

func (r *reader) decode(p string, v any) error {
	b, e := r.read(p)
	if e != nil {
		return e
	}
	if e = json.Unmarshal(b, v); e != nil {
		return fmt.Errorf("%s: %w", p, e)
	}
	return nil
}

// A syntactically valid document with a trustworthy ID can be omitted
// without guessing what upstream item it represented. Missing/unsafe files
// and documents whose identity cannot be decoded remain whole-guide errors.
func (r *reader) identified(p string, v any) (string, error, error) {
	b, e := r.read(p)
	if e != nil {
		return "", nil, e
	}
	var id struct {
		ID string `json:"trash_id"`
	}
	if e = json.Unmarshal(b, &id); e != nil {
		return "", nil, fmt.Errorf("%s: %w", p, e)
	}
	if !validID(id.ID) {
		return "", nil, fmt.Errorf("%s: invalid trash_id", p)
	}
	return id.ID, json.Unmarshal(b, v), nil
}
func problem(s *guide.Snapshot, app customformat.App, kind guide.ItemKind, id, p string, e error) {
	s.Problems = append(s.Problems, guide.Problem{App: app, Kind: kind, ItemID: id, Item: p, Reason: e.Error()})
}
func omitted(s *guide.Snapshot, app customformat.App, kind guide.ItemKind, id string) bool {
	for _, p := range s.Problems {
		if p.App == app && p.Kind == kind && p.ItemID == id {
			return true
		}
	}
	return false
}

// files expands manifest directories recursively; a referenced missing/empty
// directory is a failed download, not a request to remove accepted items.
func (r *reader) paths(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("missing manifest paths")
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) error {
		if !safePath(p) || !strings.EqualFold(path.Ext(p), ".json") {
			return fmt.Errorf("invalid JSON path %q", p)
		}
		if seen[p] {
			return fmt.Errorf("duplicate manifest file %q", p)
		}
		if len(out) >= maxFiles {
			return fmt.Errorf("too many guide files")
		}
		seen[p] = true
		out = append(out, p)
		return nil
	}
	for _, p := range paths {
		e, err := r.stat(p)
		if err != nil {
			return nil, err
		}
		if !e.IsDir() {
			if err = add(p); err != nil {
				return nil, err
			}
			continue
		}
		before := len(out)
		entries := 0
		err = fs.WalkDir(r.fs, p, func(name string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			entries++
			if entries > maxFiles {
				return fmt.Errorf("too many guide entries")
			}
			if !safePath(name) || d.Type()&fs.ModeSymlink != 0 || (!d.IsDir() && !d.Type().IsRegular()) {
				return fmt.Errorf("unsafe guide entry %q", name)
			}
			if !d.IsDir() && strings.EqualFold(path.Ext(name), ".json") {
				return add(name)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(out) == before {
			return nil, fmt.Errorf("empty manifest directory %s", p)
		}
	}
	slices.Sort(out)
	return out, nil
}

type manifest struct {
	Paths map[customformat.App]map[string][]string `json:"json_paths"`
}

type formatMeta struct {
	ID          string         `json:"trash_id"`
	Description string         `json:"trash_description"`
	Scores      map[string]int `json:"trash_scores"`
}

type qualityItem struct {
	Name    string   `json:"name"`
	Allowed *bool    `json:"allowed"`
	Items   []string `json:"items"`
}

type profileJSON struct {
	ID              string            `json:"trash_id"`
	Name            string            `json:"name"`
	Description     string            `json:"trash_description"`
	URL             string            `json:"trash_url"`
	ScoreSet        string            `json:"trash_score_set"`
	QualitySizes    map[string]string `json:"trash_quality_definition"`
	Visibility      string            `json:"visible"`
	UpgradeAllowed  *bool             `json:"upgradeAllowed"`
	Cutoff          string            `json:"cutoff"`
	MinScore        *int              `json:"minFormatScore"`
	CutoffScore     *int              `json:"cutoffFormatScore"`
	MinUpgradeScore *int              `json:"minUpgradeFormatScore"`
	Language        string            `json:"language"`
	Items           []qualityItem     `json:"items"`
	Formats         map[string]string `json:"formatItems"`
}

type groupJSON struct {
	ID          string `json:"trash_id"`
	Name        string `json:"name"`
	Description string `json:"trash_description"`
	Default     string `json:"default"`
	Formats     []struct {
		ID       string `json:"trash_id"`
		Required *bool  `json:"required"`
		Default  bool   `json:"default"`
	} `json:"custom_formats"`
	Profiles struct {
		Include map[string]string `json:"include"`
	} `json:"quality_profiles"`
}

type sizeJSON struct {
	ID    string `json:"trash_id"`
	Type  string `json:"type"`
	Sizes []struct {
		Quality   string   `json:"quality"`
		Min       *float64 `json:"min"`
		Preferred *float64 `json:"preferred"`
		Max       *float64 `json:"max"`
	} `json:"qualities"`
}

type categoryJSON struct {
	Name     string            `json:"name"`
	Profiles map[string]string `json:"profiles"`
}

// Read converts a repository root to a validated snapshot. TRaSH lists
// quality tiers best first, unlike the *arr API. Preserve that order and
// preserve the order of alternatives inside each group. A missing format
// score means zero; a missing score in a named set uses the default score.
func Read(fsys fs.FS, revision string) (guide.Snapshot, error) {
	r := reader{fs: fsys}
	var m manifest
	if err := r.decode("metadata.json", &m); err != nil {
		return guide.Snapshot{}, err
	}
	s := guide.Snapshot{Guide: customformat.TRaSH, Revision: revision}
	for _, app := range customformat.Apps {
		if err := r.app(&s, app, m.Paths[app]); err != nil {
			return guide.Snapshot{}, fmt.Errorf("%s: %w", app, err)
		}
	}
	if err := s.Validate(); err != nil {
		return guide.Snapshot{}, err
	}
	return s, nil
}

func (r *reader) app(s *guide.Snapshot, app customformat.App, m map[string][]string) error {
	sets := map[string]map[string]int{"default": {}}
	files, err := r.paths(m["custom_formats"])
	if err != nil {
		return fmt.Errorf("custom formats: %w", err)
	}
	for _, p := range files {
		b, err := r.read(p)
		if err != nil {
			return err
		}
		var meta formatMeta
		if err = json.Unmarshal(b, &meta); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if !validID(meta.ID) {
			return fmt.Errorf("%s: invalid trash_id %q", p, meta.ID)
		}
		// Keep score metadata even if the format's conditions are unusable.
		sets["default"][meta.ID] = meta.Scores["default"]
		for name, score := range meta.Scores {
			if sets[name] == nil {
				sets[name] = map[string]int{}
			}
			sets[name][meta.ID] = score
		}
		d, err := customformat.ParseArr(app, b)
		if err == nil {
			err = d.Validate(app)
		}
		if err == nil {
			err = d.CheckPatterns()
		}
		if err != nil {
			problem(s, app, guide.ItemFormat, meta.ID, p, err)
			continue
		}
		s.Formats = append(s.Formats, guide.Format{App: app, GuideID: meta.ID, Definition: d, Description: meta.Description})

	}
	for _, name := range slices.Sorted(maps.Keys(sets)) {
		// Materialize inherited scores as well, so consumers never need to
		// infer a default or confuse an explicit zero with absence.
		out := maps.Clone(sets["default"])
		maps.Copy(out, sets[name])
		sets[name] = out
		s.ScoreSets = append(s.ScoreSets, guide.ScoreSet{App: app, Name: name, Scores: out})
	}
	categories := map[string]string{}
	files, err = r.paths(m["quality_profile_groups"])
	if err != nil {
		return fmt.Errorf("profile groups: %w", err)
	}
	for _, p := range files {
		var cs []categoryJSON
		if err = r.decode(p, &cs); err != nil {
			return err
		}
		for _, c := range cs {
			for _, id := range c.Profiles {
				if old, ok := categories[id]; ok && old != c.Name {
					return fmt.Errorf("profile %s belongs to two categories", id)
				}
				categories[id] = c.Name
			}
		}
	}
	files, err = r.paths(m["qualities"])
	if err != nil {
		return fmt.Errorf("sizes: %w", err)
	}
	for _, p := range files {
		var q sizeJSON
		id, itemErr, err := r.identified(p, &q)
		if err != nil {
			return err
		}
		if itemErr == nil && (q.Type == "" || len(q.Sizes) == 0) {
			itemErr = fmt.Errorf("invalid quality size set")
		}
		sizes := guide.QualitySizes{App: app, GuideID: id, Name: q.Type}
		seen := map[string]bool{}
		if itemErr == nil {
			for _, z := range q.Sizes {
				key, e := qualityKey(app, z.Quality)
				if e != nil {
					itemErr = e
					break
				}
				if z.Min == nil || z.Preferred == nil || z.Max == nil || seen[key] {
					itemErr = fmt.Errorf("duplicate quality or missing limit for %s", key)
					break
				}
				seen[key] = true
				if *z.Min < 0 || *z.Preferred < *z.Min || *z.Max < 0 || (*z.Max > 0 && *z.Preferred > *z.Max) {
					itemErr = fmt.Errorf("invalid size limits for %s", key)
					break
				}
				sizes.Sizes = append(sizes.Sizes, guide.QualitySize{Quality: key, Min: *z.Min, Preferred: *z.Preferred, Max: *z.Max})
			}
		}
		if itemErr != nil {
			problem(s, app, guide.ItemQualitySizes, id, p, itemErr)
			continue
		}
		s.QualitySizes = append(s.QualitySizes, sizes)

	}
	files, err = r.paths(m["quality_profiles"])
	if err != nil {
		return fmt.Errorf("profiles: %w", err)
	}
	for _, p := range files {
		var x profileJSON
		id, itemErr, err := r.identified(p, &x)
		if err != nil {
			return err
		}
		category := categories[id]
		delete(categories, id)
		if itemErr != nil {
			problem(s, app, guide.ItemProfile, id, p, itemErr)
			continue
		}
		// Missing references without a known omitted item are evidence of
		// an incomplete download, not a recoverable item failure.
		for _, fid := range slices.Sorted(maps.Values(x.Formats)) {
			if _, ok := sets["default"][fid]; !ok {
				return fmt.Errorf("%s: missing format %q", p, fid)
			}
			if omitted(s, app, guide.ItemFormat, fid) {
				itemErr = fmt.Errorf("depends on unreadable format %s", fid)
			}
		}
		for _, qid := range slices.Sorted(maps.Values(x.QualitySizes)) {
			if omitted(s, app, guide.ItemQualitySizes, qid) {
				itemErr = fmt.Errorf("depends on unreadable quality sizes %s", qid)
				continue
			}
			if !slices.ContainsFunc(s.QualitySizes, func(q guide.QualitySizes) bool { return q.App == app && q.GuideID == qid }) {
				return fmt.Errorf("%s: missing quality size set %q", p, qid)
			}
		}
		if x.ScoreSet != "" && sets[x.ScoreSet] == nil {
			return fmt.Errorf("%s: unknown score set %q", p, x.ScoreSet)
		}
		var q guide.Profile
		if itemErr == nil {
			q, itemErr = convertProfile(app, x, category, sets)
		}
		if itemErr == nil && q.Name == "" {
			itemErr = fmt.Errorf("profile has no name")
		}
		if itemErr != nil {
			problem(s, app, guide.ItemProfile, id, p, itemErr)
			continue
		}
		s.Profiles = append(s.Profiles, q)

	}
	if len(categories) > 0 {
		return fmt.Errorf("profile groups reference missing profiles %v", slices.Sorted(maps.Keys(categories)))
	}
	files, err = r.paths(m["custom_format_groups"])
	if err != nil {
		return fmt.Errorf("format groups: %w", err)
	}
	for _, p := range files {
		var x groupJSON
		id, itemErr, err := r.identified(p, &x)
		if err != nil {
			return err
		}
		if itemErr == nil && (x.Name == "" || len(x.Formats) == 0 || len(x.Profiles.Include) == 0) {
			itemErr = fmt.Errorf("invalid format group")
		}
		if itemErr == nil && x.Default != "" && x.Default != "true" && x.Default != "false" {
			itemErr = fmt.Errorf("invalid default")
		}
		g := guide.Group{App: app, GuideID: id, Name: x.Name, Description: x.Description, Default: x.Default == "true", Profiles: slices.Sorted(maps.Values(x.Profiles.Include))}
		if itemErr == nil {
			for _, f := range x.Formats {
				if _, ok := sets["default"][f.ID]; !ok {
					return fmt.Errorf("%s: missing format %q", p, f.ID)
				}
				if f.Required == nil {
					itemErr = fmt.Errorf("format %s has no required flag", f.ID)
					break
				}
				if omitted(s, app, guide.ItemFormat, f.ID) {
					itemErr = fmt.Errorf("depends on unreadable format %s", f.ID)
					break
				}
				g.Formats = append(g.Formats, guide.GroupFormat{GuideID: f.ID, Required: *f.Required, Default: f.Default})
			}
			for _, pid := range g.Profiles {
				if omitted(s, app, guide.ItemProfile, pid) {
					itemErr = fmt.Errorf("depends on unreadable profile %s", pid)
					continue
				}
				if !slices.ContainsFunc(s.Profiles, func(p guide.Profile) bool { return p.App == app && p.GuideID == pid }) {
					return fmt.Errorf("%s: missing profile %q", p, pid)
				}
			}
		}
		if itemErr != nil {
			problem(s, app, guide.ItemGroup, id, p, itemErr)
			continue
		}
		s.Groups = append(s.Groups, g)

	}
	files, err = r.paths(m["conflicts"])
	if err != nil {
		return fmt.Errorf("conflicts: %w", err)
	}
	for _, p := range files {
		var x struct {
			Formats []map[string]struct {
				Description string `json:"desc"`
			} `json:"custom_formats"`
		}
		if err = r.decode(p, &x); err != nil {
			return err
		}
		if x.Formats == nil {
			return fmt.Errorf("%s: missing conflict list", p)
		}
		for _, c := range x.Formats {
			ids := slices.Sorted(maps.Keys(c))
			var reasons []string
			for _, id := range ids {
				if d := c[id].Description; d != "" {
					reasons = append(reasons, d)
				}
			}
			conflict := guide.Conflict{App: app, Formats: ids, Reason: strings.Join(reasons, "; ")}
			var itemErr error
			for _, id := range ids {
				if _, ok := sets["default"][id]; !ok {
					return fmt.Errorf("%s: missing format %q", p, id)
				}
				if omitted(s, app, guide.ItemFormat, id) {
					itemErr = fmt.Errorf("depends on unreadable format %s", id)
				}
			}
			if len(ids) < 2 {
				itemErr = fmt.Errorf("conflict needs at least two formats")
			}
			if itemErr != nil {
				problem(s, app, guide.ItemConflict, conflict.ID(), p, itemErr)
				continue
			}
			s.Conflicts = append(s.Conflicts, conflict)
		}
	}
	return nil
}

func validID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdefABCDEF") == ""
}

func qualityKey(app customformat.App, name string) (string, error) {
	for _, q := range quality.All() {
		if (app == customformat.Sonarr && q.InSonarr() && q.SonarrName == name) || (app == customformat.Radarr && q.InRadarr() && q.RadarrName == name) {
			return q.Key, nil
		}
	}
	return "", fmt.Errorf("unknown %s quality %q", app, name)
}

func convertProfile(app customformat.App, x profileJSON, category string, sets map[string]map[string]int) (guide.Profile, error) {
	p := guide.Profile{App: app, GuideID: x.ID, Name: x.Name, Description: x.Description, URL: x.URL, Category: category, ScoreSet: x.ScoreSet, Scores: map[string]int{}}
	if x.Visibility != "" {
		p.Tags = append(p.Tags, x.Visibility)
	}
	if p.ScoreSet == "" {
		p.ScoreSet = "default"
	}
	set, ok := sets[p.ScoreSet]
	if !ok {
		return p, fmt.Errorf("unknown score set %q", p.ScoreSet)
	}
	for _, id := range x.Formats {
		score, ok := set[id]
		if !ok {
			return p, fmt.Errorf("missing format %q", id)
		}
		p.Scores[id] = score
	}
	if len(x.QualitySizes) > 1 {
		return p, fmt.Errorf("multiple quality size IDs")
	}
	for _, id := range x.QualitySizes {
		p.QualitySizes = id
	}
	if x.UpgradeAllowed == nil || x.MinScore == nil || x.CutoffScore == nil || x.MinUpgradeScore == nil || x.Cutoff == "" || x.Formats == nil {
		return p, fmt.Errorf("profile is missing a required setting or format list")
	}
	p.Settings = profile.Settings{UpgradesAllowed: *x.UpgradeAllowed, MinScore: *x.MinScore, UpgradeUntilScore: *x.CutoffScore, MinUpgradeScore: *x.MinUpgradeScore, Language: "any"}
	if x.Language != "" {
		l, ok := language.ByName(x.Language)
		if !ok {
			return p, fmt.Errorf("unknown language %q", x.Language)
		}
		p.Settings.Language = l.Key
	}
	for _, i := range x.Items {
		if i.Allowed == nil {
			return p, fmt.Errorf("quality %q has no allowed flag", i.Name)
		}
		q := profile.QualityItem{Name: i.Name, Allowed: *i.Allowed}
		names := i.Items
		if len(names) == 0 {
			names = []string{i.Name}
		}
		for _, name := range names {
			key, err := qualityKey(app, name)
			if err != nil {
				return p, err
			}
			q.Qualities = append(q.Qualities, key)
		}
		if len(i.Items) == 0 {
			q.Name = q.Qualities[0]
		}
		if i.Name == x.Cutoff {
			p.Settings.UpgradeUntil = q.Name
		}
		p.Settings.Qualities = append(p.Settings.Qualities, q)
	}
	if p.Settings.UpgradeUntil == "" && x.Cutoff != "" {
		return p, fmt.Errorf("unknown cutoff %q", x.Cutoff)
	}
	return p, p.Settings.Validate()
}
