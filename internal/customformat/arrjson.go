// The condition types and numbers here follow Sonarr
// (https://github.com/Sonarr/Sonarr) develop@5c6c271 and Radarr
// (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/CustomFormats/Specifications and Parser/Model/IndexerFlags.cs.
// Copyright the Sonarr and Radarr contributors. GPL-3.0.

package customformat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
)

type implementationName struct {
	name string
	typ  ConditionType
	only App // "" when both apps have it
}

// implementations maps condition types to the apps' class names.
var implementations = []implementationName{
	{"ReleaseTitleSpecification", TypeReleaseTitle, ""},
	{"ReleaseGroupSpecification", TypeReleaseGroup, ""},
	{"EditionSpecification", TypeEdition, Radarr},
	{"LanguageSpecification", TypeLanguage, ""},
	{"SourceSpecification", TypeSource, ""},
	{"ResolutionSpecification", TypeResolution, ""},
	{"QualityModifierSpecification", TypeQualityModifier, Radarr},
	{"SizeSpecification", TypeSize, ""},
	{"IndexerFlagSpecification", TypeIndexerFlag, ""},
	{"ReleaseTypeSpecification", TypeReleaseType, Sonarr},
	{"YearSpecification", TypeYear, Radarr},
}

// implementation is app's class name for a condition type.
func implementation(app App, t ConditionType) (string, error) {
	for _, i := range implementations {
		if i.typ == t && (i.only == "" || i.only == app) {
			return i.name, nil
		}
	}
	return "", fmt.Errorf("%s has no %s condition", app.Name(), t)
}

type flagNumber struct {
	flag           Flag
	sonarr, radarr int64 // 0: the app doesn't have it
}

var flagNumbers = []flagNumber{
	{FlagFreeleech, 1, 1},
	{FlagHalfleech, 2, 2},
	{FlagDoubleUpload, 4, 4},
	{FlagPTPGolden, 0, 8},
	{FlagPTPApproved, 0, 16},
	{FlagInternal, 8, 32},
	{FlagAHDInternal, 0, 64},
	{FlagScene, 16, 128},
	{FlagFreeleech75, 32, 256},
	{FlagFreeleech25, 64, 512},
	{FlagAHDUserRelease, 0, 1024},
	{FlagNuked, 128, 2048},
	{FlagSubtitles, 256, 0},
}

func (f flagNumber) in(app App) int64 {
	if app == Sonarr {
		return f.sonarr
	}
	return f.radarr
}

const bytesPerGB = 1 << 30

// object is a decoded JSON object; numbers are json.Number.
type object = map[string]any

// ParseArr reads one custom format in app's JSON: a TRaSH-Guides file, an
// export, or an API object. Nothing is dropped. What Curator doesn't use is
// kept in Raw, and a condition it can't read becomes TypeUnsupported with the
// reason. The error is for JSON that isn't a custom format at all.
//
// ArrJSON gives the same JSON back, apart from key order and spacing.
func ParseArr(app App, data []byte) (Definition, error) {
	if !app.Valid() {
		return Definition{}, fmt.Errorf("unknown app %q", app)
	}
	v, err := decode(data)
	if err != nil {
		return Definition{}, err
	}
	top, ok := v.(object)
	if !ok {
		return Definition{}, errors.New("a custom format must be a JSON object")
	}
	// PostgreSQL's jsonb can't hold NUL, and no real format has one.
	if hasNUL(top) {
		return Definition{}, errors.New("the custom format contains a NUL character")
	}
	name, ok := top["name"].(string)
	if !ok || strings.TrimSpace(name) == "" {
		return Definition{}, errors.New("the custom format has no name")
	}
	d := Definition{Name: name}
	if d.IncludeWhenRenaming, ok = readBool(top, "includeCustomFormatWhenRenaming"); !ok {
		return Definition{}, fmt.Errorf("custom format %q: includeCustomFormatWhenRenaming isn't true or false", name)
	}

	specs, hasSpecs := top["specifications"]
	var list []any
	if specs != nil {
		if list, ok = specs.([]any); !ok {
			return Definition{}, fmt.Errorf("custom format %q: specifications isn't a list", name)
		}
	}
	if specs != nil {
		d.Conditions = make([]Condition, 0, len(list))
	}
	for i, s := range list {
		m, ok := s.(object)
		if !ok {
			return Definition{}, fmt.Errorf("custom format %q: condition %d isn't a JSON object", name, i+1)
		}
		c := parseCondition(app, m)
		if again, err := conditionObject(app, c); err != nil || !reflect.DeepEqual(again, m) {
			if c.Raw, err = encode(m); err != nil {
				return Definition{}, err
			}
		}
		d.Conditions = append(d.Conditions, c)
	}

	rest := object{}
	for k, v := range top {
		// A null list has to stay null.
		if k != "specifications" || specs == nil {
			rest[k] = v
		}
	}
	if plain := (object{"name": name, "includeCustomFormatWhenRenaming": d.IncludeWhenRenaming}); !hasSpecs || !reflect.DeepEqual(rest, plain) {
		if d.Raw, err = encode(rest); err != nil {
			return Definition{}, err
		}
	}
	return d, nil
}

// ArrJSON writes the format in app's JSON. It fails, naming the condition,
// when the app has no way to say it; leaving the condition out would change
// what the format matches.
func (d Definition) ArrJSON(app App) ([]byte, error) {
	if !app.Valid() {
		return nil, fmt.Errorf("unknown app %q", app)
	}
	top, err := decodeRaw(d.Raw)
	if err != nil {
		return nil, fmt.Errorf("custom format %q: %w", d.Name, err)
	}
	fresh := len(d.Raw) == 0
	top["name"] = d.Name
	setBool(top, "includeCustomFormatWhenRenaming", d.IncludeWhenRenaming, fresh)
	specs := make([]any, len(d.Conditions))
	for i, c := range d.Conditions {
		m, err := conditionObject(app, c)
		if err != nil {
			return nil, fmt.Errorf("custom format %q, condition %d (%s): %w", d.Name, i+1, c.Name, err)
		}
		specs[i] = m
	}
	// nil after reading means the JSON had no list: missing, or the null Raw holds.
	if d.Conditions != nil || fresh {
		top["specifications"] = specs
	}
	return encode(top)
}

func parseCondition(app App, m object) Condition {
	c := Condition{}
	bad := func(format string, a ...any) Condition {
		return Condition{Name: c.Name, Type: TypeUnsupported, Negate: c.Negate, Required: c.Required, Problem: fmt.Sprintf(format, a...)}
	}
	// All three are read before any is refused: whether the condition is
	// required decides what an unreadable one does to the format.
	name, nameOK := m["name"].(string)
	negate, negateOK := readBool(m, "negate")
	required, requiredOK := readBool(m, "required")
	// One that may be required counts as required, or the format could be met
	// without it.
	c.Name, c.Negate, c.Required = name, negate, required || !requiredOK
	switch {
	case !nameOK && m["name"] != nil:
		return bad("its name isn't text")
	case !negateOK:
		return bad("negate isn't true or false")
	case !requiredOK:
		return bad("required isn't true or false")
	}
	impl, _ := m["implementation"].(string)
	for _, i := range implementations {
		if i.name == impl {
			if i.only != "" && i.only != app {
				return bad("%s has no %s", app.Name(), impl)
			}
			c.Type = i.typ
		}
	}
	if c.Type == "" {
		return bad("Curator doesn't know the condition type %q", impl)
	}
	fields, err := readFields(m["fields"])
	if err != nil {
		return bad("%v", err)
	}
	if err := c.readValue(app, fields); err != nil {
		return bad("%v", err)
	}
	return c
}

// readValue fills in the fields c.Type uses.
func (c *Condition) readValue(app App, fields object) error {
	switch c.Type {
	case TypeReleaseTitle, TypeReleaseGroup, TypeEdition:
		s, ok := fields["value"].(string)
		if !ok || s == "" {
			return errors.New("its value isn't a pattern")
		}
		c.Pattern = s
		return nil
	case TypeSize, TypeYear:
		for key, to := range map[string]**int64{"min": &c.Min, "max": &c.Max} {
			var n int64
			var ok bool
			if c.Type == TypeSize {
				n, ok = gigabytes(fields[key])
			} else {
				n, ok = integer(fields[key])
			}
			if !ok || n < 0 {
				return fmt.Errorf("its %s isn't a number Curator can use", key)
			}
			*to = &n
		}
		if *c.Max < *c.Min {
			return errors.New("its max is below its min")
		}
		return nil
	}

	n, ok := integer(fields["value"])
	if !ok {
		return errors.New("its value isn't a whole number")
	}
	id := int(n)
	switch c.Type {
	case TypeLanguage:
		l, ok := language.BySonarrID(id)
		if app == Radarr {
			l, ok = language.ByRadarrID(id)
		}
		if !ok {
			return fmt.Errorf("%s has no language number %d", app.Name(), n)
		}
		c.Language = l.Key
		if c.ExceptLanguage, ok = readBool(fields, "exceptLanguage"); !ok {
			return errors.New("exceptLanguage isn't true or false")
		}
	case TypeSource:
		if app == Radarr {
			s, ok := quality.SourceFromRadarr(id)
			if !ok {
				return fmt.Errorf("%s has no source number %d", app.Name(), n)
			}
			c.Source = s.String()
			return nil
		}
		s, m, ok := quality.SourceFromSonarr(id)
		if !ok {
			return fmt.Errorf("%s has no source number %d", app.Name(), n)
		}
		c.Source, c.Modifier = s.String(), m.String()
	case TypeQualityModifier:
		m, ok := quality.ModifierFromRadarr(id)
		if !ok {
			return fmt.Errorf("%s has no quality modifier number %d", app.Name(), n)
		}
		c.Modifier = m.String()
	case TypeResolution:
		if n < 0 {
			return fmt.Errorf("%d isn't a resolution", n)
		}
		c.Resolution = id
	case TypeIndexerFlag:
		for _, f := range flagNumbers {
			if n > 0 && f.in(app) == n {
				c.Flag = f.flag
			}
		}
		if c.Flag == "" {
			return fmt.Errorf("%s has no indexer flag number %d", app.Name(), n)
		}
	case TypeReleaseType:
		if n < 0 || n >= int64(len(ReleaseTypes)) {
			return fmt.Errorf("%s has no release type number %d", app.Name(), n)
		}
		c.ReleaseType = ReleaseTypes[n]
	}
	return nil
}

// field is one entry of a specification's "fields".
type field struct {
	key   string
	value any
	// same reports whether a value already in Raw means the same, so that
	// its exact spelling is kept.
	same func(any) bool
	// optional fields are left out rather than written as false.
	optional bool
}

func intField(key string, n int64) field {
	return field{key: key, value: json.Number(strconv.FormatInt(n, 10)), same: func(v any) bool {
		got, ok := integer(v)
		return ok && got == n
	}}
}

// arrFields are the fields app's JSON has for c.
func (c Condition) arrFields(app App) ([]field, error) {
	missing := func(what, name string) error { return fmt.Errorf("%s has no %s %q", app.Name(), what, name) }
	switch c.Type {
	case TypeReleaseTitle, TypeReleaseGroup, TypeEdition:
		return []field{{key: "value", value: c.Pattern, same: func(v any) bool { return v == c.Pattern }}}, nil
	case TypeLanguage:
		l, _ := language.ByKey(c.Language)
		id, ok := l.SonarrID()
		if app == Radarr {
			id, ok = l.RadarrID()
		}
		if !ok {
			return nil, missing("language", c.Language)
		}
		return []field{intField("value", int64(id)), {
			key: "exceptLanguage", value: c.ExceptLanguage, optional: !c.ExceptLanguage,
			same: func(v any) bool { return v == c.ExceptLanguage || (v == nil && !c.ExceptLanguage) },
		}}, nil
	case TypeSource:
		s, ok := quality.ParseSource(c.Source)
		if !ok {
			return nil, missing("source", c.Source)
		}
		if app == Radarr {
			if c.Modifier != "" {
				return nil, fmt.Errorf("%s has no source %q limited to modifier %q; use a separate quality modifier condition", app.Name(), c.Source, c.Modifier)
			}
			return []field{intField("value", int64(s.RadarrValue()))}, nil
		}
		m, _ := quality.ParseModifier(c.Modifier)
		id, ok := quality.SonarrValue(s, m)
		// Sonarr's numbers name one modifier each, so the pair must come
		// back unchanged.
		if back, bm, _ := quality.SourceFromSonarr(id); !ok || back != s || bm.String() != c.Modifier {
			return nil, fmt.Errorf("%s has no source %q with modifier %q", app.Name(), c.Source, c.Modifier)
		}
		return []field{intField("value", int64(id))}, nil
	case TypeQualityModifier:
		m, ok := quality.ParseModifier(c.Modifier)
		if !ok {
			return nil, missing("quality modifier", c.Modifier)
		}
		return []field{intField("value", int64(m.RadarrValue()))}, nil
	case TypeResolution:
		return []field{intField("value", int64(c.Resolution))}, nil
	case TypeIndexerFlag:
		for _, f := range flagNumbers {
			if f.flag == c.Flag && f.in(app) != 0 {
				return []field{intField("value", f.in(app))}, nil
			}
		}
		return nil, missing("indexer flag", string(c.Flag))
	case TypeReleaseType:
		for i, t := range ReleaseTypes {
			if t == c.ReleaseType {
				return []field{intField("value", int64(i))}, nil
			}
		}
		return nil, missing("release type", c.ReleaseType)
	case TypeSize, TypeYear:
		if c.Min == nil || c.Max == nil {
			return nil, fmt.Errorf("%s needs both min and max", app.Name())
		}
		if c.Type == TypeYear {
			return []field{intField("min", *c.Min), intField("max", *c.Max)}, nil
		}
		size := func(key string, n int64) field {
			return field{key: key, value: json.Number(strconv.FormatFloat(float64(n)/bytesPerGB, 'f', -1, 64)), same: func(v any) bool {
				got, ok := gigabytes(v)
				return ok && got == n
			}}
		}
		return []field{size("min", *c.Min), size("max", *c.Max)}, nil
	}
	return nil, fmt.Errorf("unknown condition type %q", c.Type)
}

// conditionObject writes c in app's JSON: what Raw holds, with everything
// that has changed since put in its place.
func conditionObject(app App, c Condition) (object, error) {
	m, err := decodeRaw(c.Raw)
	if err != nil {
		return nil, err
	}
	fresh := len(c.Raw) == 0
	if c.Type == TypeUnsupported {
		if fresh {
			return nil, fmt.Errorf("its original JSON is missing: %s", c.Problem)
		}
		// Its own flags may be the unreadable part, so it stays as it came.
		return m, nil
	}

	impl, err := implementation(app, c.Type)
	if err != nil {
		return nil, err
	}
	fields, err := c.arrFields(app)
	if err != nil {
		return nil, err
	}
	if !fresh && m["implementation"] != impl {
		// The rest of Raw describes another type of condition.
		m, fresh = object{}, true
	}
	if _, ok := m["name"].(string); ok || fresh || c.Name != "" {
		m["name"] = c.Name
	}
	m["implementation"] = impl
	setBool(m, "negate", c.Negate, fresh)
	setBool(m, "required", c.Required, fresh)

	if list, ok := m["fields"].([]any); ok {
		m["fields"] = setListFields(list, fields)
		return m, nil
	}
	values, ok := m["fields"].(object)
	if !ok {
		values = object{}
		m["fields"] = values
	}
	for _, f := range fields {
		if old, has := values[f.key]; (has && f.same(old)) || (!has && f.optional) {
			continue
		}
		values[f.key] = f.value
	}
	return m, nil
}

// setListFields updates the API's form of fields, a list of
// {"name", "value", ...} objects.
func setListFields(list []any, fields []field) []any {
	for _, f := range fields {
		found := false
		for _, e := range list {
			if o, ok := e.(object); ok && o["name"] == f.key {
				found = true
				if old, has := o["value"]; !has && f.optional || has && f.same(old) {
					continue
				}
				o["value"] = f.value
			}
		}
		if !found && !f.optional {
			list = append(list, object{"name": f.key, "value": f.value})
		}
	}
	return list
}

// readFields reads both forms of fields: {"value": 1} in guide files and
// [{"name": "value", "value": 1}] in the apps' APIs and exports.
func readFields(v any) (object, error) {
	switch v := v.(type) {
	case nil:
		return object{}, nil
	case object:
		return v, nil
	case []any:
		out := object{}
		for _, e := range v {
			o, ok := e.(object)
			name, named := o["name"].(string)
			if !ok || !named {
				return nil, errors.New("one of its fields has no name")
			}
			if _, dup := out[name]; dup {
				return nil, fmt.Errorf("its field %q is given twice", name)
			}
			out[name] = o["value"]
		}
		return out, nil
	}
	return nil, errors.New("its fields are neither an object nor a list")
}

// readBool reads an optional true/false; missing and null are false.
func readBool(m object, key string) (value, ok bool) {
	v := m[key]
	if v == nil {
		return false, true
	}
	value, ok = v.(bool)
	return value, ok
}

// setBool writes a true/false, leaving a missing or null one that already
// means the same.
func setBool(m object, key string, v, fresh bool) {
	if m[key] == nil && !v && !fresh {
		return
	}
	m[key] = v
}

func integer(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(n.String(), 10, 64)
	return i, err == nil && int64(int(i)) == i
}

// gigabytes converts a size to bytes with the apps' rounding (Gigabytes() in
// NumberExtensions.cs: half to even).
func gigabytes(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	if err != nil || f < 0 || f >= math.MaxInt64/bytesPerGB {
		return 0, false
	}
	return int64(math.RoundToEven(f * bytesPerGB)), true
}

func decode(data []byte) (any, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("the JSON isn't valid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("the JSON can't be read: %w", err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("there is more text after the JSON")
	}
	return v, nil
}

func decodeRaw(raw json.RawMessage) (object, error) {
	if len(raw) == 0 {
		return object{}, nil
	}
	v, err := decode(raw)
	if err != nil {
		return nil, fmt.Errorf("its original JSON: %w", err)
	}
	m, ok := v.(object)
	if !ok {
		return nil, errors.New("its original JSON isn't an object")
	}
	return m, nil
}

// encode writes JSON without escaping <, > and &, which patterns are full of.
func encode(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

func hasNUL(v any) bool {
	switch v := v.(type) {
	case string:
		return strings.ContainsRune(v, 0)
	case []any:
		for _, e := range v {
			if hasNUL(e) {
				return true
			}
		}
	case object:
		for k, e := range v {
			if hasNUL(k) || hasNUL(e) {
				return true
			}
		}
	}
	return false
}
