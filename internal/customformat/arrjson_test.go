package customformat

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// tree decodes JSON for comparison: key order and spacing don't matter,
// everything else does.
func tree(t *testing.T, data []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("%v in %s", err, data)
	}
	return v
}

func sameJSON(t *testing.T, got, want []byte) {
	t.Helper()
	if !reflect.DeepEqual(tree(t, got), tree(t, want)) {
		t.Errorf("JSON changed\n got %s\nwant %s", got, want)
	}
}

func ptr[T any](v T) *T { return &v }

// spec wraps one specification in a format.
func spec(s string) string { return `{"name":"F","specifications":[` + s + `]}` }

var roundTrips = []struct {
	name string
	app  App
	json string
}{
	{"trash file", Radarr, `{"trash_id":"ed38b889b31be83fda192888e2286d83","trash_scores":{"default":-10000,"german":-35000},
		"trash_regex":"https://regex101.com/r/NnBZx0/1","name":"BR-DISK","includeCustomFormatWhenRenaming":false,
		"specifications":[{"name":"BR-DISK","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"fields":{"value":"^(?!.*\\bBD\\b)<&>"}}]}`},
	{"two conditions with one name", Radarr, `{"name":"German Scene","specifications":[
		{"name":"X","implementation":"ReleaseGroupSpecification","negate":false,"required":false,"fields":{"value":"^(A)$"}},
		{"name":"X","implementation":"ReleaseGroupSpecification","negate":true,"required":false,"fields":{"value":"^(B)$"}}]}`},
	{"api shape", Sonarr, `{"id":7,"name":"Season Pack","includeCustomFormatWhenRenaming":true,"specifications":[
		{"id":0,"name":"Pack","implementation":"ReleaseTypeSpecification","implementationName":"Release Type","infoLink":"https://x","negate":false,"required":false,
		"fields":[{"order":0,"name":"value","label":"Release Type","value":3,"type":"select","advanced":false,"selectOptions":[{"value":3,"name":"Season Pack"}],"isFloat":false}],"presets":[]}]}`},
	{"except language given as false", Radarr, spec(`{"name":"L","implementation":"LanguageSpecification","negate":true,"required":true,"fields":{"value":-2,"exceptLanguage":false}}`)},
	{"except language left out", Sonarr, spec(`{"name":"L","implementation":"LanguageSpecification","negate":true,"required":true,"fields":{"value":1}}`)},
	{"negate and required left out", Radarr, spec(`{"name":"R","implementation":"ResolutionSpecification","fields":{"value":2160}}`)},
	{"size that isn't whole bytes", Radarr, spec(`{"name":"S","implementation":"SizeSpecification","negate":false,"required":false,"fields":{"min":0.1,"max":1.70}}`)},
	{"unknown fields everywhere", Radarr, `{"name":"F","new_top":{"a":[1,2.50,null]},"specifications":[
		{"name":"Y","implementation":"YearSpecification","negate":false,"required":false,"new_spec":12345678901234567890,"fields":{"min":1990,"max":1999,"new_field":"z"}}]}`},
	{"condition type from the future", Sonarr, spec(`{"name":"N","implementation":"CodecSpecification","negate":true,"required":false,"fields":{"value":"AV1"}}`)},
	{"value from the future", Sonarr, spec(`{"name":"N","implementation":"SourceSpecification","negate":true,"required":false,"fields":{"value":99}}`)},
	{"no specifications key", Radarr, `{"name":"F"}`},
	{"null specifications", Radarr, `{"name":"F","specifications":null}`},
}

func TestArrJSONRoundTrip(t *testing.T) {
	for _, tc := range roundTrips {
		t.Run(tc.name, func(t *testing.T) {
			d, err := ParseArr(tc.app, []byte(tc.json))
			if err != nil {
				t.Fatal(err)
			}
			// Also through Curator's own JSON, which is what the database holds.
			stored, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			var back Definition
			if err := json.Unmarshal(stored, &back); err != nil {
				t.Fatal(err)
			}
			for _, d := range []Definition{d, back} {
				got, err := d.ArrJSON(tc.app)
				if err != nil {
					t.Fatal(err)
				}
				sameJSON(t, got, []byte(tc.json))
			}
		})
	}
}

func TestParseArrConditions(t *testing.T) {
	gb := int64(1 << 30)
	cases := []struct {
		name string
		app  App
		impl string
		in   string // fields
		want Condition
	}{
		{"title", Sonarr, "ReleaseTitleSpecification", `{"value":"a"}`, Condition{Type: TypeReleaseTitle, Pattern: "a"}},
		{"group", Sonarr, "ReleaseGroupSpecification", `{"value":"a"}`, Condition{Type: TypeReleaseGroup, Pattern: "a"}},
		{"edition", Radarr, "EditionSpecification", `{"value":"a"}`, Condition{Type: TypeEdition, Pattern: "a"}},
		// The apps number languages, sources and flags differently.
		{"sonarr arabic", Sonarr, "LanguageSpecification", `{"value":26}`, Condition{Type: TypeLanguage, Language: "arabic"}},
		{"radarr arabic", Radarr, "LanguageSpecification", `{"value":31,"exceptLanguage":true}`, Condition{Type: TypeLanguage, Language: "arabic", ExceptLanguage: true}},
		{"original", Radarr, "LanguageSpecification", `{"value":-2}`, Condition{Type: TypeLanguage, Language: "original"}},
		{"radarr bluray includes remuxes", Radarr, "SourceSpecification", `{"value":9}`, Condition{Type: TypeSource, Source: "bluray"}},
		{"sonarr bluray excludes remuxes", Sonarr, "SourceSpecification", `{"value":6}`, Condition{Type: TypeSource, Source: "bluray", Modifier: "none"}},
		{"sonarr bluray raw", Sonarr, "SourceSpecification", `{"value":7}`, Condition{Type: TypeSource, Source: "bluray", Modifier: "remux"}},
		{"modifier", Radarr, "QualityModifierSpecification", `{"value":4}`, Condition{Type: TypeQualityModifier, Modifier: "brdisk"}},
		{"resolution", Radarr, "ResolutionSpecification", `{"value":1080}`, Condition{Type: TypeResolution, Resolution: 1080}},
		{"sonarr internal", Sonarr, "IndexerFlagSpecification", `{"value":8}`, Condition{Type: TypeIndexerFlag, Flag: FlagInternal}},
		{"radarr internal", Radarr, "IndexerFlagSpecification", `{"value":32}`, Condition{Type: TypeIndexerFlag, Flag: FlagInternal}},
		{"release type", Sonarr, "ReleaseTypeSpecification", `{"value":3}`, Condition{Type: TypeReleaseType, ReleaseType: "season_pack"}},
		{"size in bytes", Radarr, "SizeSpecification", `{"min":1.5,"max":4}`, Condition{Type: TypeSize, Min: ptr(gb * 3 / 2), Max: ptr(gb * 4)}},
		{"year", Radarr, "YearSpecification", `{"min":1990,"max":1999}`, Condition{Type: TypeYear, Min: ptr(int64(1990)), Max: ptr(int64(1999))}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := spec(`{"name":"C","implementation":"` + tc.impl + `","negate":true,"required":false,"fields":` + tc.in + `}`)
			d, err := ParseArr(tc.app, []byte(in))
			if err != nil {
				t.Fatal(err)
			}
			tc.want.Name, tc.want.Negate = "C", true
			// Raw is kept only where the typed fields can't rebuild the JSON.
			if !reflect.DeepEqual(d.Conditions, []Condition{tc.want}) {
				t.Errorf("got %+v\nwant %+v", d.Conditions, tc.want)
			}
			if err := d.Validate(tc.app); err != nil {
				t.Error(err)
			}
		})
	}
}

// A condition Curator can't read must stay visible as such: if it were
// dropped, or read as "no match", a rule that blocks releases would stop
// blocking them without anyone noticing.
func TestParseArrUnsupported(t *testing.T) {
	for in, want := range map[string]string{
		`{"name":"C","implementation":"CodecSpecification","fields":{"value":1}}`:                                                        "CodecSpecification",
		`{"name":"C","implementation":"EditionSpecification","fields":{"value":"x"}}`:                                                    "Sonarr has no",
		`{"name":"C","implementation":"SourceSpecification","fields":{"value":99}}`:                                                      "99",
		`{"name":"C","implementation":"SourceSpecification","fields":{"value":"web"}}`:                                                   "value",
		`{"name":"C","implementation":"LanguageSpecification","fields":{"value":999}}`:                                                   "999",
		`{"name":"C","implementation":"IndexerFlagSpecification","fields":{"value":3}}`:                                                  "3",
		`{"name":"C","implementation":"SizeSpecification","fields":{"min":1}}`:                                                           "max",
		`{"name":"C","implementation":"SizeSpecification","fields":{"min":1,"max":1e300}}`:                                               "max",
		`{"name":"C","implementation":"ReleaseTitleSpecification"}`:                                                                      "value",
		`{"name":"C","implementation":"ReleaseTitleSpecification","fields":{"value":""}}`:                                                "value",
		`{"name":"C","implementation":"ReleaseTitleSpecification","negate":"yes","fields":{"value":"x"}}`:                                "negate",
		`{"name":"C","implementation":"ReleaseTitleSpecification","fields":[{"name":"value","value":"a"},{"name":"value","value":"b"}]}`: "twice",
	} {
		d, err := ParseArr(Sonarr, []byte(spec(in)))
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		c := d.Conditions[0]
		if c.Type != TypeUnsupported || !strings.Contains(c.Problem, want) {
			t.Errorf("%s: type %q, problem %q; want unsupported, mentioning %q", in, c.Type, c.Problem, want)
		}
		if err := d.Validate(Sonarr); err != nil {
			t.Errorf("%s: %v", in, err)
		}
		got, err := d.ArrJSON(Sonarr)
		if err != nil {
			t.Fatal(err)
		}
		sameJSON(t, got, []byte(spec(in)))
	}
}

func TestParseArrRefuses(t *testing.T) {
	for in, want := range map[string]string{
		`[]`:                                "object",
		`{"name":"x"} {}`:                   "after",
		`{"specifications":[]}`:             "name",
		`{"name":"  "}`:                     "name",
		`{"name":"x","specifications":{}}`:  "specifications",
		`{"name":"x","specifications":[1]}`: "condition 1",
		`{"name":"a\u0000b"}`:               "NUL",
		`{"name":"x","k":{"a\u0000":1}}`:    "NUL",
		"{\"name\":\"\xff\"}":               "UTF-8",
		`{"name":"x"`:                       "JSON",
		`{"name":"x","includeCustomFormatWhenRenaming":"no"}`: "includeCustomFormatWhenRenaming",
	} {
		if _, err := ParseArr(Radarr, []byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error mentioning %q", in, err, want)
		}
	}
	if _, err := ParseArr("lidarr", []byte(`{"name":"x"}`)); err == nil {
		t.Error("unknown app accepted")
	}
}

// An edited condition writes its new value and keeps the fields Curator
// doesn't know; a changed type drops the old type's fields.
func TestArrJSONAfterEdit(t *testing.T) {
	in := `{"id":7,"name":"F","specifications":[{"name":"S","implementation":"SizeSpecification","implementationName":"Size","negate":false,"required":false,"extra":1,
		"fields":[{"order":0,"name":"min","label":"Minimum Size","value":0.1},{"order":1,"name":"max","label":"Maximum Size","value":2}]}]}`
	d, err := ParseArr(Radarr, []byte(in))
	if err != nil {
		t.Fatal(err)
	}
	d.Name = "G"
	d.Conditions[0].Max = ptr(int64(3 << 30))
	d.Conditions[0].Negate = true
	got, err := d.ArrJSON(Radarr)
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, got, []byte(`{"id":7,"name":"G","specifications":[{"name":"S","implementation":"SizeSpecification","implementationName":"Size","negate":true,"required":false,"extra":1,
		"fields":[{"order":0,"name":"min","label":"Minimum Size","value":0.1},{"order":1,"name":"max","label":"Maximum Size","value":3}]}]}`))

	c := &d.Conditions[0]
	c.Type, c.Min, c.Max, c.Pattern = TypeReleaseTitle, nil, nil, "x"
	if got, err = d.ArrJSON(Radarr); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, got, []byte(`{"id":7,"name":"G","specifications":[{"name":"S","implementation":"ReleaseTitleSpecification","negate":true,"required":false,"fields":{"value":"x"}}]}`))
}

// Dictionarry uses one condition for both apps, so a format can hold one
// that an app has no JSON for. Leaving it out would change what matches.
func TestArrJSONRefusesWhatTheAppCannotHold(t *testing.T) {
	for _, tc := range []struct {
		app  App
		c    Condition
		want string
	}{
		{Sonarr, Condition{Name: "C", Type: TypeQualityModifier, Modifier: "remux"}, "Sonarr has no"},
		{Sonarr, Condition{Name: "C", Type: TypeEdition, Pattern: "x"}, "Sonarr has no"},
		{Sonarr, Condition{Name: "C", Type: TypeYear, Min: ptr(int64(1990)), Max: ptr(int64(1999))}, "Sonarr has no"},
		{Radarr, Condition{Name: "C", Type: TypeReleaseType, ReleaseType: "season_pack"}, "Radarr has no"},
		{Sonarr, Condition{Name: "C", Type: TypeIndexerFlag, Flag: FlagPTPGolden}, "ptp_golden"},
		{Sonarr, Condition{Name: "C", Type: TypeSource, Source: "cam"}, "cam"},
		{Sonarr, Condition{Name: "C", Type: TypeSource, Source: "bluray"}, "bluray"},
		{Radarr, Condition{Name: "C", Type: TypeSource, Source: "bluray", Modifier: "remux"}, "bluray"},
		{Sonarr, Condition{Name: "C", Type: TypeLanguage, Language: "telugu"}, "telugu"},
		{Radarr, Condition{Name: "C", Type: TypeSize, Min: ptr(int64(1))}, "max"},
	} {
		d := Definition{Name: "F", Conditions: []Condition{tc.c}}
		// Validate refuses the same ones, except a size with one limit.
		if err := d.Validate(tc.app); (err == nil) != (tc.c.Type == TypeSize) {
			t.Errorf("%s %+v: Validate gave %v", tc.app, tc.c, err)
		}
		_, err := d.ArrJSON(tc.app)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %+v: got %v, want an error mentioning %q", tc.app, tc.c, err, tc.want)
		}
	}
}

func FuzzArrJSON(f *testing.F) {
	for _, tc := range roundTrips {
		f.Add(tc.json, tc.app == Sonarr)
	}
	f.Fuzz(func(t *testing.T, in string, sonarr bool) {
		app := Radarr
		if sonarr {
			app = Sonarr
		}
		d, err := ParseArr(app, []byte(in))
		if err != nil {
			return
		}
		out, err := d.ArrJSON(app)
		if err != nil {
			t.Fatalf("read but not written: %v", err)
		}
		sameJSON(t, out, []byte(in))
	})
}
