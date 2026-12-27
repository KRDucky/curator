package customformat

import (
	"encoding/json"
	"slices"
	"strings"
)

// ConditionKey identifies what a list of conditions matches: two lists of
// the same app with the same key match exactly the same releases. Names,
// order, repeats and leftover app JSON don't count. Neither does a
// difference in Required that can't matter: among conditions of one type,
// only the required ones decide once there are any, and one alone must be met
// either way.
//
// Different keys don't prove a difference, as patterns are compared as text.
// ok is false when a condition can't be read, since nothing is known then.
func ConditionKey(conditions []Condition) (key string, ok bool) {
	type group struct{ all, any []string }
	groups := map[ConditionType]*group{}
	for _, c := range conditions {
		if c.Type == TypeUnsupported {
			return "", false
		}
		g := groups[c.Type]
		if g == nil {
			g = &group{}
			groups[c.Type] = g
		}
		required := c.Required
		c.Name, c.Raw, c.Required = "", nil, false
		b, err := json.Marshal(c)
		if err != nil {
			return "", false
		}
		if required {
			g.all = append(g.all, string(b))
		} else {
			g.any = append(g.any, string(b))
		}
	}
	if len(groups) == 0 {
		return "", false
	}
	var parts []string
	for _, g := range groups {
		mode, set := "all", g.all
		if len(set) == 0 {
			mode, set = "any", g.any
		}
		slices.Sort(set)
		set = slices.Compact(set)
		if len(set) == 1 {
			mode = "all"
		}
		parts = append(parts, mode+"["+strings.Join(set, ",")+"]")
	}
	slices.Sort(parts)
	return strings.Join(parts, "&"), true
}
