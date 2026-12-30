// Package serviceapi provides scoped read access independently of browser
// sessions and the indexer-only Prowlarr pairing.
package serviceapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/db"
	"github.com/google/uuid"
)

type Store struct{ DB *db.DB }
type Key struct {
	Requests    bool
	ID          uuid.UUID
	Name, Scope string
	Active      bool
	ChangedAt   time.Time
}
type Event struct {
	Name, Event string
	Status      int
	Attempts    int64
	At          time.Time
}
type Change struct {
	Requests            bool
	Action, Name, Scope string
	ID                  uuid.UUID
}

var ErrInput = errors.New("check the service name, access scope and active key")

func (s Store) List(ctx context.Context) ([]Key, []Event, error) {
	keys := []Key{}
	events := []Event{}
	if err := s.DB.Bun.NewRaw("SELECT id,name,scope,requests,digest IS NOT NULL AS active,changed_at FROM service_keys ORDER BY changed_at DESC").Scan(ctx, &keys); err != nil {
		return nil, nil, err
	}
	err := s.DB.Bun.NewRaw("SELECT coalesce(k.name,'Unknown key') AS name,event,status,attempts,at FROM service_log l LEFT JOIN service_keys k ON k.id=l.key_id WHERE at>now()-interval '7 days' ORDER BY at DESC,seq DESC LIMIT 100").Scan(ctx, &events)
	return keys, events, err
}

func (s Store) Change(ctx context.Context, in Change) (string, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Action == "create" {
		if in.Name == "" || utf8.RuneCountInString(in.Name) > 80 || strings.IndexFunc(in.Name, unicode.IsControl) >= 0 || (in.Scope != "sonarr" && in.Scope != "radarr" && in.Scope != "both") {
			return "", ErrInput
		}
		in.ID = db.NewID()
	} else if (in.Action != "rotate" && in.Action != "revoke") || in.ID == uuid.Nil {
		return "", ErrInput
	}
	tx, err := s.DB.SQL.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var secret string
	var digest []byte
	if in.Action != "revoke" {
		var raw [32]byte
		rand.Read(raw[:])
		secret = "cur_" + hex.EncodeToString(raw[:])
		sum := sha256.Sum256([]byte(secret))
		digest = sum[:]
	}
	if in.Action == "create" {
		_, err = tx.ExecContext(ctx, "INSERT INTO service_keys(id,name,scope,digest,requests) VALUES($1,$2,$3,$4,$5)", in.ID, in.Name, in.Scope, digest, in.Requests)
	} else {
		var id uuid.UUID
		err = tx.QueryRowContext(ctx, "UPDATE service_keys SET digest=$1,changed_at=now() WHERE id=$2 AND digest IS NOT NULL RETURNING id", digest, in.ID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrInput
		}
	}
	if err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO service_log(key_id,event,status) VALUES ($1,$2,200)", in.ID, in.Action); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return secret, nil
}

func (s Store) Authorize(ctx context.Context, token, app string) (uuid.UUID, bool, int) {
	var key uuid.UUID
	var scope string
	var requests bool
	hash := sha256.Sum256([]byte(token))
	err := s.DB.SQL.QueryRowContext(ctx, "SELECT id,scope,requests FROM service_keys WHERE digest=$1", hash[:]).Scan(&key, &scope, &requests)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, false, 401
	}
	if err != nil {
		return uuid.Nil, false, 503
	}
	if scope != "both" && scope != app {
		return key, false, 403
	}
	return key, requests, 200
}

func (s Store) Audit(ctx context.Context, id uuid.UUID, event string, status int) error {
	// Unknown credentials cannot be attributed to a service. Count every
	// attempt in the endpoint's minute bucket, including concurrent failures.
	// A known key gets its own row on every request, even a rejected one.
	// Only constant endpoint labels reach this method, never raw URLs or keys.
	const prune = `WITH old AS (DELETE FROM service_log WHERE seq IN
 (SELECT seq FROM service_log WHERE at<now()-interval '7 days' LIMIT 500)) `
	if status == 401 {
		if id != uuid.Nil {
			return errors.New("authentication failure cannot have a key ID")
		}
		_, err := s.DB.SQL.ExecContext(ctx, prune+`
 INSERT INTO service_log(event,status,failure_minute,attempts)
 VALUES ($1,401,date_trunc('minute',now()),1)
 ON CONFLICT(event,failure_minute) WHERE status=401 DO UPDATE
 SET attempts=service_log.attempts+1, at=greatest(service_log.at,EXCLUDED.at)`, event)
		return err
	}
	var key any
	if id != uuid.Nil {
		key = id
	}
	_, err := s.DB.SQL.ExecContext(ctx, prune+"INSERT INTO service_log(key_id,event,status) VALUES ($1,$2,$3)", key, event, status)
	return err
}
