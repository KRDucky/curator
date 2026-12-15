package db

import "github.com/google/uuid"

// NewID returns a new primary key: a UUIDv7, which sorts by creation time.
// Every table's id column is uuid filled from here, never by a database default.
func NewID() uuid.UUID { return uuid.Must(uuid.NewV7()) }
