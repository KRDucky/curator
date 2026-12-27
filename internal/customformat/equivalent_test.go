package customformat

import (
	"encoding/json"
	"testing"
)

func TestConditionKey(t *testing.T) {
	title := func(p string, required bool) Condition {
		return Condition{Name: p, Type: TypeReleaseTitle, Pattern: p, Required: required}
	}
	source := func(s string, required bool) Condition {
		return Condition{Name: s, Type: TypeSource, Source: s, Required: required}
	}
	named := title("a", true)
	named.Name, named.Raw = "other", json.RawMessage(`{"x":1}`)
	negated := title("a", true)
	negated.Negate = true
	for name, tc := range map[string]struct {
		a, b []Condition
		same bool
	}{
		"name and app JSON":             {[]Condition{title("a", true)}, []Condition{named}, true},
		"order and repeats":             {[]Condition{title("a", false), title("b", false)}, []Condition{title("b", false), title("a", false), title("b", false)}, true},
		"one alone is required anyway":  {[]Condition{title("a", false), source("web", true)}, []Condition{title("a", true), source("web", false)}, true},
		"optional next to required":     {[]Condition{title("a", true), title("b", false)}, []Condition{title("a", true)}, true},
		"either isn't both":             {[]Condition{title("a", false), title("b", false)}, []Condition{title("a", true), title("b", true)}, false},
		"negated":                       {[]Condition{title("a", true)}, []Condition{negated}, false},
		"another pattern":               {[]Condition{title("a", true)}, []Condition{title("A", true)}, false},
		"one type more":                 {[]Condition{title("a", true)}, []Condition{title("a", true), source("web", true)}, false},
		"the same pattern, other field": {[]Condition{title("a", true)}, []Condition{{Name: "a", Type: TypeReleaseGroup, Pattern: "a", Required: true}}, false},
	} {
		a, ok1 := ConditionKey(tc.a)
		b, ok2 := ConditionKey(tc.b)
		if !ok1 || !ok2 || (a == b) != tc.same {
			t.Errorf("%s: %q and %q, want same %v", name, a, b, tc.same)
		}
	}
	for name, c := range map[string][]Condition{
		"unreadable": {title("a", true), {Type: TypeUnsupported, Problem: "x", Raw: json.RawMessage(`{}`)}},
		"none":       nil,
	} {
		if _, ok := ConditionKey(c); ok {
			t.Errorf("%s: has a key", name)
		}
	}
}
