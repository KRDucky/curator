// Package auth manages local administrator accounts and revocable sessions.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"golang.org/x/crypto/argon2"

	"github.com/KRDucky/curator/internal/db"
)

var (
	ErrDenied  = errors.New("sign-in failed")
	ErrLimited = errors.New("too many attempts")
	ErrSetup   = errors.New("setup unavailable")
	ErrInput   = errors.New("choose a username and a password of at least 12 characters")
)

type Store struct {
	db    *bun.DB
	slots chan struct{}
}

func New(d *db.DB) *Store { return &Store{db: d.Bun, slots: make(chan struct{}, 2)} }

func (s *Store) NeedsSetup(ctx context.Context) (bool, error) {
	var needed bool
	err := s.db.NewRaw("SELECT NOT EXISTS(SELECT 1 FROM local_accounts WHERE role='admin')").Scan(ctx, &needed)
	return needed, err
}

func private(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

func (s *Store) CanSetup(ctx context.Context, ip netip.Addr) (bool, error) {
	if !private(ip) {
		return false, nil
	}
	return s.NeedsSetup(ctx)
}

// Limit by peer address across processes and bound concurrent password work.
func (s *Store) reserve(ctx context.Context, ip netip.Addr) error {
	var n int
	err := s.db.NewRaw(`INSERT INTO sign_in_attempts (address,attempts,reset_at)
 VALUES (?,1,now()+interval '1 minute')
 ON CONFLICT(address) DO UPDATE SET
 attempts=CASE WHEN sign_in_attempts.reset_at<=now() THEN 1 ELSE sign_in_attempts.attempts+1 END,
 reset_at=CASE WHEN sign_in_attempts.reset_at<=now() THEN now()+interval '1 minute' ELSE sign_in_attempts.reset_at END
 RETURNING attempts`, ip.Unmap().WithZone("").String()).Scan(ctx, &n)
	if err != nil {
		return err
	}
	if n > 5 {
		return ErrLimited
	}
	select {
	case s.slots <- struct{}{}:
		return nil
	default:
		return ErrLimited
	}
}

func hash(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32)
}

func digest(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func (s *Store) Login(ctx context.Context, ip netip.Addr, name, password string, setup bool) (string, error) {
	if !ip.IsValid() {
		return "", ErrDenied
	}
	name = strings.TrimSpace(name)
	if setup {
		ok, err := s.CanSetup(ctx, ip)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", ErrSetup
		}
	}
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsFunc(name, unicode.IsControl) || len(password) > 1024 || utf8.RuneCountInString(password) < 12 {
		if setup {
			return "", ErrInput
		}
		return "", ErrDenied
	}
	if err := s.reserve(ctx, ip); err != nil {
		return "", err
	}
	defer func() { <-s.slots }()
	var id uuid.UUID
	salt := make([]byte, 16)
	var want []byte
	if setup {
		id = db.NewID()
		rand.Read(salt)
	} else {
		err := s.db.NewRaw("SELECT id,salt,password_hash FROM local_accounts WHERE lower(username)=lower(?) AND role='admin'", name).Scan(ctx, &id, &salt, &want)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	got := hash(password, salt)
	if !setup && subtle.ConstantTimeCompare(got, want) != 1 {
		return "", ErrDenied
	}
	raw := make([]byte, 32)
	rand.Read(raw)
	token := base64.RawURLEncoding.EncodeToString(raw)
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if setup {
			if _, err := tx.ExecContext(ctx, "LOCK TABLE local_accounts IN SHARE ROW EXCLUSIVE MODE"); err != nil {
				return err
			}
			r, err := tx.ExecContext(ctx, `INSERT INTO local_accounts (id,username,salt,password_hash,role)
 SELECT ?,?,?,?,'admin' WHERE NOT EXISTS(SELECT 1 FROM local_accounts WHERE role='admin')`, id, name, salt, got)
			if err != nil {
				return err
			}
			n, err := r.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrSetup
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM sign_in_attempts WHERE address=? OR reset_at<=now()", ip.Unmap().WithZone("").String()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM local_sessions WHERE expires_at<=now()"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO local_sessions(token_hash,account_id,expires_at) VALUES (?,?,now()+interval '7 days')", digest(token), id)
		return err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *Store) User(ctx context.Context, token string) (string, error) {
	if len(token) != 43 {
		return "", ErrDenied
	}
	var name string
	err := s.db.NewRaw(`SELECT username FROM local_accounts a JOIN local_sessions s ON a.id=s.account_id
 WHERE s.token_hash=? AND s.expires_at>now() AND a.role='admin'`, digest(token)).Scan(ctx, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	return name, err
}

func (s *Store) Logout(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM local_sessions WHERE token_hash=?", digest(token))
	return err
}
