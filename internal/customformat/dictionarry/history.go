package dictionarry

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// IDs allocated during one replay are not stable across revisions. They are
// used exclusively to distinguish genuine UPDATEs from delete/create pairs.
// A reused name is never attributed to two different lifetimes.
type identity struct {
	table  string
	serial uint64
}
type history struct {
	rows    map[string]map[int64]identity
	owners  map[string]map[string]identity
	aliases map[identity]map[string]bool
	reused  map[string]map[string]bool
	serial  uint64
	err     error
}

func newHistory() *history {
	return &history{rows: map[string]map[int64]identity{}, owners: map[string]map[string]identity{}, aliases: map[identity]map[string]bool{}, reused: map[string]map[string]bool{}}
}
func (h *history) update(d sqlite.SQLitePreUpdateData) {
	if h.err != nil || d.DatabaseName != "main" || (d.TableName != "custom_formats" && d.TableName != "quality_profiles") {
		return
	}
	t := d.TableName
	if h.rows[t] == nil {
		h.rows[t] = map[int64]identity{}
		h.owners[t] = map[string]identity{}
		h.reused[t] = map[string]bool{}
	}
	rowName := func(new bool) (string, error) {
		// PCD schema 1.1.0 defines INTEGER id followed by TEXT name.
		row := make([]any, 2)
		var err error
		if new {
			err = d.New(row...)
		} else {
			err = d.Old(row...)
		}
		if err != nil {
			return "", err
		}
		n, ok := row[1].(string)
		if !ok || n == "" || len(n) > 400 || !utf8.ValidString(n) || strings.ContainsRune(n, 0) {
			return "", fmt.Errorf("invalid %s name in replay", t)
		}
		return n, nil
	}
	claim := func(id identity, n string) {
		if old, ok := h.owners[t][n]; ok && old != id {
			h.reused[t][n] = true
		}
		h.owners[t][n] = id
		h.aliases[id][n] = true
	}
	switch d.Op {
	case sqlite3.SQLITE_INSERT:
		n, e := rowName(true)
		if e != nil {
			h.err = e
			return
		}
		h.serial++
		id := identity{t, h.serial}
		h.rows[t][d.NewRowID] = id
		h.aliases[id] = map[string]bool{}
		claim(id, n)
	case sqlite3.SQLITE_UPDATE:
		id, ok := h.rows[t][d.OldRowID]
		if !ok {
			h.err = fmt.Errorf("unknown identity %s/%d", t, d.OldRowID)
			return
		}
		n, e := rowName(true)
		if e != nil {
			h.err = e
			return
		}
		delete(h.rows[t], d.OldRowID)
		h.rows[t][d.NewRowID] = id
		claim(id, n)
	case sqlite3.SQLITE_DELETE:
		delete(h.rows[t], d.OldRowID)
	}
	if h.serial > 100000 || len(h.owners[t]) > 100000 {
		h.err = fmt.Errorf("too many identity changes")
	}
}
func (h *history) former(table string, id int64, current string) []string {
	k, ok := h.rows[table][id]
	if !ok {
		return nil
	}
	var out []string
	for n := range h.aliases[k] {
		if n != current && !h.reused[table][n] && h.owners[table][n] == k {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}
