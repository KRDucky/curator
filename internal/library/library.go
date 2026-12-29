// Package library keeps the libraries' root folders, the titles in them and
// their files (DESIGN.md "Libraries and data model", "Naming and import").
//
// The four libraries are fixed: they are metadata.Library values. Each has
// one or more root folders, and every file Curator reads, moves or deletes
// must resolve to a path under one of them (DESIGN.md "Security baseline").
package library

import (
	"errors"
	"slices"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

// Store reads and writes library data.
type Store struct {
	db   *bun.DB
	pool *db.DB
}

// NewStore returns a store on d.
func NewStore(d *db.DB) *Store { return &Store{db: d.Bun, pool: d} }

// Refused is an operation Curator won't do, with the reason to show.
type Refused struct {
	Reason string
}

func (e *Refused) Error() string { return e.Reason }

func refuse(reason string) error { return &Refused{Reason: reason} }

// IsRefused reports whether err is a refusal, and returns it.
func IsRefused(err error) (*Refused, bool) {
	var r *Refused
	ok := errors.As(err, &r)
	return r, ok
}

func validLibrary(l metadata.Library) bool { return slices.Contains(metadata.Libraries, l) }
