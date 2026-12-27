package dictionarry

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

type reader struct {
	ctx           context.Context
	conn          *sql.Conn
	history       *history
	snap          guide.Snapshot
	formats       map[customformat.App]map[string]bool
	notApplicable map[customformat.App]map[string]bool
}

func readSnapshot(ctx context.Context, c *sql.Conn, h *history, revision string) (guide.Snapshot, error) {
	r := reader{ctx: ctx, conn: c, history: h, snap: guide.Snapshot{Guide: customformat.Dictionarry, Revision: revision, ReaderVersion: readerVersion}, formats: map[customformat.App]map[string]bool{}, notApplicable: map[customformat.App]map[string]bool{}}
	for _, app := range customformat.Apps {
		r.formats[app] = map[string]bool{}
		r.notApplicable[app] = map[string]bool{}
	}
	for _, f := range []func() error{r.readFormats, r.readProfiles, r.readSizes} {
		if err := f(); err != nil {
			return guide.Snapshot{}, err
		}
	}
	if err := r.snap.Validate(); err != nil {
		return guide.Snapshot{}, fmt.Errorf("validate Dictionarry snapshot: %w", err)
	}
	return r.snap, nil
}
func (r *reader) rows(query string, scan func(*sql.Rows) error, args ...any) error {
	rows, e := r.conn.QueryContext(r.ctx, query, args...)
	if e != nil {
		return e
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
		if n > 100000 {
			return fmt.Errorf("PCD row limit exceeded")
		}
		if e = scan(rows); e != nil {
			return e
		}
	}
	return rows.Err()
}
func (r *reader) problem(app customformat.App, kind guide.ItemKind, id string, old []string, e error) {
	r.snap.Problems = append(r.snap.Problems, guide.Problem{App: app, Kind: kind, ItemID: id, Item: id, Reason: e.Error(), RenamedFrom: old})
}
func (r *reader) tags(table string) (map[string][]string, error) {
	// Only called with fixed table names from our own code.
	col := strings.TrimSuffix(table, "_tags") + "_name"
	m := map[string][]string{}
	e := r.rows("SELECT "+col+",tag_name FROM "+table+" ORDER BY "+col+",tag_name", func(rows *sql.Rows) error {
		var name, tag string
		if e := rows.Scan(&name, &tag); e != nil {
			return e
		}
		m[name] = append(m[name], tag)
		return nil
	})
	return m, e
}

type pcdCondition struct {
	name, typ, app                                                 string
	negate, required                                               int
	pattern, lang, source, resolution, modifier, flag, releaseType sql.NullString
	except, minSize, maxSize, minYear, maxYear                     sql.NullInt64
}

func (r *reader) readFormats() error {
	tags, e := r.tags("custom_format_tags")
	if e != nil {
		return e
	}
	all := map[string][]pcdCondition{}
	e = r.rows(`SELECT c.custom_format_name,c.name,c.type,c.arr_type,c.negate,c.required,re.pattern,l.language_name,l.except_language,s.source,z.resolution,m.quality_modifier,f.flag,t.release_type,b.min_bytes,b.max_bytes,y.min_year,y.max_year
 FROM custom_format_conditions c
 LEFT JOIN condition_patterns p ON p.custom_format_name=c.custom_format_name AND p.condition_name=c.name
 LEFT JOIN regular_expressions re ON re.name=p.regular_expression_name
 LEFT JOIN condition_languages l ON l.custom_format_name=c.custom_format_name AND l.condition_name=c.name
 LEFT JOIN condition_sources s ON s.custom_format_name=c.custom_format_name AND s.condition_name=c.name
 LEFT JOIN condition_resolutions z ON z.custom_format_name=c.custom_format_name AND z.condition_name=c.name
 LEFT JOIN condition_quality_modifiers m ON m.custom_format_name=c.custom_format_name AND m.condition_name=c.name
 LEFT JOIN condition_indexer_flags f ON f.custom_format_name=c.custom_format_name AND f.condition_name=c.name
 LEFT JOIN condition_release_types t ON t.custom_format_name=c.custom_format_name AND t.condition_name=c.name
 LEFT JOIN condition_sizes b ON b.custom_format_name=c.custom_format_name AND b.condition_name=c.name
 LEFT JOIN condition_years y ON y.custom_format_name=c.custom_format_name AND y.condition_name=c.name
 ORDER BY c.custom_format_name,c.id`, func(rows *sql.Rows) error {
		var n string
		var c pcdCondition
		if e := rows.Scan(&n, &c.name, &c.typ, &c.app, &c.negate, &c.required, &c.pattern, &c.lang, &c.except, &c.source, &c.resolution, &c.modifier, &c.flag, &c.releaseType, &c.minSize, &c.maxSize, &c.minYear, &c.maxYear); e != nil {
			return e
		}
		all[n] = append(all[n], c)
		return nil
	})
	if e != nil {
		return e
	}
	return r.rows("SELECT id,name,coalesce(description,''),include_in_rename FROM custom_formats ORDER BY name", func(rows *sql.Rows) error {
		var id int64
		var n, desc string
		var rename int
		if e := rows.Scan(&id, &n, &desc, &rename); e != nil {
			return e
		}
		old := r.history.former("custom_formats", id, n)
		for _, app := range customformat.Apps {
			f := guide.Format{App: app, GuideID: n, Description: desc, Tags: tags[n], RenamedFrom: old, Definition: customformat.Definition{Name: n, IncludeWhenRenaming: rename == 1, FormerIDs: old}}
			var bad error
			if rename != 0 && rename != 1 {
				bad = fmt.Errorf("invalid include_in_rename")
			}
			if bad == nil {
				f.Definition.Conditions, bad = convertConditions(all[n], app)
			}
			if bad == nil && len(f.Definition.Conditions) == 0 {
				r.notApplicable[app][n] = true
				r.snap.Problems = append(r.snap.Problems, guide.Problem{App: app, Kind: guide.ItemFormat, ItemID: n, Item: n, RenamedFrom: old, NotApplicable: true, Reason: fmt.Sprintf("no applicable conditions for %s; would match every release", app)})
				continue
			}
			if bad == nil {
				bad = f.Definition.Validate(app)
			}
			if bad == nil {
				bad = f.Definition.CheckPatterns()
			}
			if bad != nil {
				r.problem(app, guide.ItemFormat, n, old, bad)
				continue
			}
			r.formats[app][n] = true
			r.snap.Formats = append(r.snap.Formats, f)
		}
		return nil
	})
}

// convertConditions returns no partial list on a malformed applicable condition.
// An empty, successfully converted list means the format has no app-specific
// conditions; it is not the same as a failure.
func convertConditions(conditions []pcdCondition, app customformat.App) ([]customformat.Condition, error) {
	var result []customformat.Condition
	for _, c := range conditions {
		if c.app != "all" && c.app != "sonarr" && c.app != "radarr" {
			return nil, fmt.Errorf("condition %q has unknown app %q", c.name, c.app)
		}
		if c.app != "all" && c.app != string(app) {
			continue
		}
		// Profilarr excludes quality_modifier for Sonarr and release_type
		// for Radarr. Edition/year stay applicable when marked all;
		// conversion must fail rather than silently broadening a match.
		if c.app == "all" && ((app == customformat.Sonarr && c.typ == "quality_modifier") || (app == customformat.Radarr && c.typ == "release_type")) {
			continue
		}
		v, e := c.convert(app)
		if e != nil {
			return nil, fmt.Errorf("condition %q: %w", c.name, e)
		}
		result = append(result, v)
	}
	return result, nil
}

func normalized(s string) string {
	return strings.NewReplacer("-", "_", " ", "_").Replace(strings.ToLower(s))
}
func ptr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}
func (c pcdCondition) convert(app customformat.App) (customformat.Condition, error) {
	v := customformat.Condition{Name: c.name, Type: customformat.ConditionType(c.typ), Negate: c.negate == 1, Required: c.required == 1}
	if (c.negate != 0 && c.negate != 1) || (c.required != 0 && c.required != 1) {
		return v, fmt.Errorf("invalid condition flags")
	}
	switch v.Type {
	case customformat.TypeReleaseTitle, customformat.TypeReleaseGroup, customformat.TypeEdition:
		v.Pattern = c.pattern.String
		if len(v.Pattern) > 64<<10 {
			return v, fmt.Errorf("pattern exceeds size limit")
		}
	case customformat.TypeLanguage:
		l, ok := language.ByName(c.lang.String)
		if !ok {
			l, ok = language.ByKey(strings.ReplaceAll(normalized(c.lang.String), "_", "-"))
		}
		if !ok || !c.lang.Valid {
			return v, fmt.Errorf("unknown language %q", c.lang.String)
		}
		if !c.except.Valid || (c.except.Int64 != 0 && c.except.Int64 != 1) {
			return v, fmt.Errorf("invalid language exception flag")
		}
		v.Language = l.Key
		v.ExceptLanguage = c.except.Int64 == 1
	case customformat.TypeSource:
		s := normalized(c.source.String)
		m := "none"
		switch s {
		case "tv", "hdtv":
			s = "television"
		case "web_dl", "webdl":
			s = "web"
		case "web_rip":
			s = "webrip"
		case "television_raw":
			s, m = "television", "rawhd"
		case "bluray_raw":
			s, m = "bluray", "remux"
		}
		v.Source = s
		if app == customformat.Sonarr {
			v.Modifier = m
		} else if m != "none" {
			return v, fmt.Errorf("compound source %q is unsupported by Radarr", c.source.String)
		}
	case customformat.TypeResolution:
		n, e := strconv.Atoi(strings.TrimSuffix(strings.ToLower(c.resolution.String), "p"))
		if e != nil || n <= 0 {
			return v, fmt.Errorf("unknown resolution %q", c.resolution.String)
		}
		v.Resolution = n
	case customformat.TypeQualityModifier:
		v.Modifier = strings.ToLower(c.modifier.String)
	case customformat.TypeIndexerFlag:
		v.Flag = customformat.Flag(normalized(c.flag.String))
	case customformat.TypeReleaseType:
		v.ReleaseType = normalized(c.releaseType.String)
		if v.ReleaseType == "none" {
			v.ReleaseType = "unknown"
		}
	case customformat.TypeSize:
		v.Min, v.Max = ptr(c.minSize), ptr(c.maxSize)
	case customformat.TypeYear:
		v.Min, v.Max = ptr(c.minYear), ptr(c.maxYear)
	default:
		return v, fmt.Errorf("unknown condition type %q", c.typ)
	}
	return v, v.Validate(app)
}

type qualityMapping struct {
	key   string
	known bool
}

func (r *reader) mappings(app customformat.App) (map[string]qualityMapping, error) {
	m := map[string]qualityMapping{}
	e := r.rows(`SELECT q.name, a.api_name FROM qualities q LEFT JOIN quality_api_mappings a ON a.quality_name=q.name AND a.arr_type=? ORDER BY q.name`, func(rows *sql.Rows) error {
		var name string
		var api sql.NullString
		if e := rows.Scan(&name, &api); e != nil {
			return e
		}
		if !api.Valid {
			m[name] = qualityMapping{known: true}
			return nil
		}
		for _, q := range quality.All() {
			if app == customformat.Sonarr && q.InSonarr() && strings.EqualFold(q.SonarrName, api.String) || app == customformat.Radarr && q.InRadarr() && strings.EqualFold(q.RadarrName, api.String) {
				m[name] = qualityMapping{q.Key, true}
				return nil
			}
		}
		m[name] = qualityMapping{}
		return nil
	}, string(app))
	return m, e
}
func (r *reader) readProfiles() error {
	tags, e := r.tags("quality_profile_tags")
	if e != nil {
		return e
	}
	type base struct {
		id                               int64
		name, description                string
		upgrades, min, cutoff, increment int
	}
	var bases []base
	e = r.rows("SELECT id,name,coalesce(description,''),upgrades_allowed,minimum_custom_format_score,upgrade_until_score,upgrade_score_increment FROM quality_profiles ORDER BY name", func(rows *sql.Rows) error {
		var b base
		if e := rows.Scan(&b.id, &b.name, &b.description, &b.upgrades, &b.min, &b.cutoff, &b.increment); e != nil {
			return e
		}
		bases = append(bases, b)
		return nil
	})
	if e != nil {
		return e
	}
	for _, app := range customformat.Apps {
		mapping, e := r.mappings(app)
		if e != nil {
			return e
		}
		for _, b := range bases {
			p := guide.Profile{App: app, GuideID: b.name, Name: b.name, Description: b.description, Tags: tags[b.name], RenamedFrom: r.history.former("quality_profiles", b.id, b.name), Scores: map[string]int{}, Settings: profile.Settings{UpgradesAllowed: b.upgrades == 1, MinScore: b.min, UpgradeUntilScore: b.cutoff, MinUpgradeScore: b.increment, Language: "any"}}
			bad := r.profileQualities(&p, mapping)
			if bad != nil && r.ctx.Err() != nil {
				return r.ctx.Err()
			}
			if bad == nil && app == customformat.Radarr {
				bad = r.profileLanguage(&p)
			}
			if bad == nil {
				bad = r.profileScores(&p)
			}
			if bad == nil {
				bad = p.Settings.Validate()
			}
			if bad != nil {
				r.problem(app, guide.ItemProfile, b.name, p.RenamedFrom, bad)
				continue
			}
			r.snap.Profiles = append(r.snap.Profiles, p)
		}
	}
	return nil
}
func (r *reader) profileQualities(p *guide.Profile, mapping map[string]qualityMapping) error {
	groups := map[string][]string{}
	e := r.rows("SELECT quality_group_name,quality_name FROM quality_group_members WHERE quality_profile_name=? ORDER BY quality_group_name,position,quality_name", func(rows *sql.Rows) error {
		var g, q string
		if e := rows.Scan(&g, &q); e != nil {
			return e
		}
		m, ok := mapping[q]
		if !ok || !m.known {
			return fmt.Errorf("unknown quality %q", q)
		}
		if m.key != "" {
			groups[g] = append(groups[g], m.key)
		}
		return nil
	}, p.Name)
	if e != nil {
		return e
	}
	used := map[string]bool{}
	e = r.rows("SELECT quality_name,quality_group_name,enabled,upgrade_until FROM quality_profile_qualities WHERE quality_profile_name=? ORDER BY position,id", func(rows *sql.Rows) error {
		var q, g sql.NullString
		var enabled, cutoff int
		if e := rows.Scan(&q, &g, &enabled, &cutoff); e != nil {
			return e
		}
		item := profile.QualityItem{Allowed: enabled == 1}
		if q.Valid {
			m, ok := mapping[q.String]
			if !ok || !m.known {
				return fmt.Errorf("unknown quality %q", q.String)
			}
			if m.key == "" {
				if cutoff == 1 {
					return fmt.Errorf("cutoff %q unavailable in %s", q.String, p.App)
				}
				return nil
			}
			item.Name = m.key
			item.Qualities = []string{m.key}
		} else {
			item.Name = g.String
			item.Qualities = groups[g.String]
			if len(item.Qualities) == 0 {
				if cutoff == 1 {
					return fmt.Errorf("cutoff group %q has no qualities in %s", g.String, p.App)
				}
				return nil
			}
		}
		if cutoff == 1 {
			p.Settings.UpgradeUntil = item.Name
		}
		for _, key := range item.Qualities {
			used[key] = true
		}
		p.Settings.Qualities = append(p.Settings.Qualities, item)
		return nil
	}, p.Name)
	if e != nil {
		return e
	}
	for _, q := range quality.All() {
		if !used[q.Key] && ((p.App == customformat.Sonarr && q.InSonarr()) || (p.App == customformat.Radarr && q.InRadarr())) {
			p.Settings.Qualities = append(p.Settings.Qualities, profile.QualityItem{Name: q.Key, Qualities: []string{q.Key}})
		}
	}
	return nil
}
func (r *reader) profileLanguage(p *guide.Profile) error {
	count := 0
	return r.rows("SELECT language_name,type FROM quality_profile_languages WHERE quality_profile_name=? ORDER BY language_name", func(rows *sql.Rows) error {
		var n, t string
		if e := rows.Scan(&n, &t); e != nil {
			return e
		}
		count++
		if count > 1 || t != "simple" {
			return fmt.Errorf("profile has language rules Curator cannot represent")
		}
		l, ok := language.ByName(n)
		if !ok {
			l, ok = language.ByKey(strings.ToLower(n))
		}
		if !ok {
			return fmt.Errorf("unknown profile language %q", n)
		}
		if _, ok = l.RadarrID(); !ok {
			return fmt.Errorf("language %q cannot be represented by Radarr", n)
		}
		p.Settings.Language = l.Key
		return nil
	}, p.Name)
}
func (r *reader) profileScores(p *guide.Profile) error {
	// All is the fallback; app-specific scores override it. These are the
	// profile's final scores, not independent TRaSH-style score sets.
	return r.rows("SELECT custom_format_name,score FROM quality_profile_custom_formats WHERE quality_profile_name=? AND arr_type IN ('all',?) ORDER BY CASE WHEN arr_type='all' THEN 0 ELSE 1 END,custom_format_name", func(rows *sql.Rows) error {
		var n string
		var score int
		if e := rows.Scan(&n, &score); e != nil {
			return e
		}
		if r.notApplicable[p.App][n] {
			return nil
		}
		if !r.formats[p.App][n] {
			return fmt.Errorf("profile scores unreadable format %q", n)
		}
		p.Scores[n] = score
		return nil
	}, p.Name, string(p.App))
}
func (r *reader) readSizes() error {
	for _, app := range customformat.Apps {
		mapping, e := r.mappings(app)
		if e != nil {
			return e
		}
		sets := map[string]*guide.QualitySizes{}
		bad := map[string]error{}
		var order []string
		e = r.rows("SELECT name,quality_name,min_size,preferred_size,max_size FROM "+string(app)+"_quality_definitions ORDER BY name,quality_name", func(rows *sql.Rows) error {
			var n, q string
			var z guide.QualitySize
			if e := rows.Scan(&n, &q, &z.Min, &z.Preferred, &z.Max); e != nil {
				return e
			}
			if sets[n] == nil {
				sets[n] = &guide.QualitySizes{App: app, GuideID: n, Name: n}
				order = append(order, n)
			}
			m, ok := mapping[q]
			if !ok || !m.known {
				bad[n] = fmt.Errorf("unknown quality %q", q)
				return nil
			}
			if m.key == "" {
				return nil
			}
			z.Quality = m.key
			if math.IsNaN(z.Min) || math.IsNaN(z.Preferred) || math.IsNaN(z.Max) || math.IsInf(z.Min, 0) || math.IsInf(z.Preferred, 0) || math.IsInf(z.Max, 0) || z.Min < 0 || z.Preferred < z.Min || z.Max < 0 || (z.Max > 0 && z.Preferred > z.Max) {
				bad[n] = fmt.Errorf("invalid size limits for %q", q)
				return nil
			}
			sets[n].Sizes = append(sets[n].Sizes, z)
			return nil
		})
		if e != nil {
			return e
		}
		for _, n := range order {
			if bad[n] != nil {
				r.problem(app, guide.ItemQualitySizes, n, nil, bad[n])
			} else {
				r.snap.QualitySizes = append(r.snap.QualitySizes, *sets[n])
			}
		}
	}
	return nil
}
