package anidb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/secrets"
)

// Files are looked up by their hash over AniDB's UDP API, with the user's own
// account and client (DESIGN.md "AniDB"). Off unless the user turns it on.

// The limits of the UDP API. AniDB allows one packet in four seconds over a
// longer time; Curator stays well below that.
const (
	udpGap = 10 * time.Second
	// MaxFilesPerDay is how many files are looked up in any 24 hours.
	MaxFilesPerDay = 500
	// unknownFor is how long "no such file" stands before it's asked again.
	unknownFor = 30 * day
)

// FileMode says when files are checked.
type FileMode string

const (
	FilesOff    FileMode = "off"
	FilesUnsure FileMode = "unsure" // folders without a sure match
	FilesAll    FileMode = "all"    // every folder
)

// Paused means no file can be looked up until then.
type Paused struct {
	Reason string
	Until  time.Time
}

func (p *Paused) Error() string { return p.Reason }

type udpState struct {
	Mode          FileMode   `bun:"mode"`
	Username      string     `bun:"username"`
	Client        string     `bun:"client"`
	ClientVersion int        `bun:"client_version"`
	Port          int        `bun:"port"`
	NextAt        *time.Time `bun:"next_at"`
	Bans          int        `bun:"bans"`
	Failures      int        `bun:"failures"`
	PausedUntil   *time.Time `bun:"paused_until"`
	PauseKind     string     `bun:"pause_kind"`
	PauseReason   string     `bun:"pause_reason"`
}

func (s *Service) udpState(ctx context.Context, idb bun.IDB, lock string) (st udpState, err error) {
	err = idb.NewRaw(`SELECT mode, username, client, client_version, port, next_at, bans, failures,
		paused_until, pause_kind, pause_reason FROM anidb_udp `+lock).Scan(ctx, &st)
	if err != nil {
		return st, fmt.Errorf("AniDB file check: %w", err)
	}
	return st, nil
}

// FileStatus is what Settings shows of the file check.
type FileStatus struct {
	Mode          FileMode
	Username      string
	HasPassword   bool
	HasKey        bool
	Client        string
	ClientVersion int
	Port          int
	Problem       string // why no file can be checked; "" when it can
	Used          int    // files looked up in the last 24 hours
	MaxCap        int
	PausedUntil   *time.Time
	PauseReason   string
}

// FileStatus reads the file check's settings and state, never the secrets.
func (s *Service) FileStatus(ctx context.Context) (FileStatus, error) {
	st, err := s.udpState(ctx, s.db, "")
	if err != nil {
		return FileStatus{}, err
	}
	out := FileStatus{Mode: st.Mode, Username: st.Username, Client: st.Client, ClientVersion: st.ClientVersion, Port: st.Port, MaxCap: MaxFilesPerDay}
	if out.HasPassword, out.HasKey, err = s.hasSecrets(ctx, s.db); err != nil {
		return out, err
	}
	now := s.now()
	if err := s.db.NewRaw("SELECT count(*) FROM anidb_files WHERE asked_at > ?", now.Add(-day)).Scan(ctx, &out.Used); err != nil {
		return out, err
	}
	if st.PausedUntil != nil && st.PausedUntil.After(now) {
		out.PausedUntil, out.PauseReason = st.PausedUntil, st.PauseReason
	}
	out.Problem = incomplete(st, out.HasPassword)
	return out, nil
}

func (s *Service) hasSecrets(ctx context.Context, idb bun.IDB) (password, key bool, err error) {
	if s.secrets == nil {
		return false, false, nil
	}
	p, err := s.secrets.With(idb).Status(ctx, secrets.AniDBPassword)
	if err != nil {
		return false, false, err
	}
	k, err := s.secrets.With(idb).Status(ctx, secrets.AniDBKey)
	return p != secrets.NotSet, k != secrets.NotSet, err
}

// incomplete says what an account lacks.
func incomplete(st udpState, password bool) string {
	switch {
	case st.Username == "" || !password:
		return "it needs your AniDB user name and password"
	case st.Client == "":
		return "it needs a UDP client that you registered at AniDB"
	}
	return ""
}

// FileMode says whether files are to be checked. why says why they can't be.
func (s *Service) FileMode(ctx context.Context) (mode FileMode, why string, err error) {
	st, err := s.FileStatus(ctx)
	if err != nil || st.Mode == FilesOff {
		return FilesOff, "", err
	}
	var enabled bool
	if err := s.db.NewRaw("SELECT enabled FROM anidb_state").Scan(ctx, &enabled); err != nil {
		return FilesOff, "", err
	}
	if !enabled {
		return FilesOff, "", nil
	}
	return st.Mode, st.Problem, nil
}

// ErrFileCheckState means the shared UDP state couldn't be read or saved.
// Retry the job instead of recording a failure against one file.
var ErrFileCheckState = errors.New("AniDB file check state")

// Errors of SetFileSettings.
var (
	ErrAccount  = errors.New("checking files needs an AniDB user name, a password and a UDP client")
	ErrFileMode = errors.New("choose when to check files")
	ErrPort     = errors.New("choose a local port from 1025 to 65535")
	ErrUsername = errors.New("that can't be an AniDB user name or password")
)

// FileSettings are what a user can change; nil leaves one as it is. An empty
// password or key is removed. A client comes with its version.
type FileSettings struct {
	Mode          *FileMode
	Username      *string
	Password      *string
	Key           *string
	Client        *string
	ClientVersion *int
	Port          *int
}

// SetFileSettings saves all of them or none. A new account or client ends a
// pause after a refused login; nothing ends the others.
func (s *Service) SetFileSettings(ctx context.Context, in FileSettings) error {
	return s.SetFileSettingsAndResume(ctx, in, nil)
}

// SetFileSettingsAndResume also wakes checks waiting on a refused login.
// resume receives the old deadline in the transaction that lifts the pause.
func (s *Service) SetFileSettingsAndResume(ctx context.Context, in FileSettings, resume func(context.Context, bun.Tx, time.Time) error) error {
	if s.secrets == nil {
		return errors.New("AniDB file check: no secret store")
	}
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		st, err := s.udpState(ctx, tx, "FOR UPDATE")
		if err != nil {
			return err
		}
		before := st
		if in.Mode != nil {
			if *in.Mode != FilesOff && *in.Mode != FilesUnsure && *in.Mode != FilesAll {
				return ErrFileMode
			}
			st.Mode = *in.Mode
		}
		if in.Username != nil {
			if st.Username = strings.TrimSpace(*in.Username); len(st.Username) > 64 || strings.ContainsAny(st.Username, "\x00\r\n") {
				return ErrUsername
			}
		}
		if in.Port != nil {
			if st.Port = *in.Port; st.Port < 1025 || st.Port > 65535 {
				return ErrPort
			}
		}
		if in.Client != nil {
			st.Client, st.ClientVersion = *in.Client, 0
			if st.Client != "" && in.ClientVersion != nil {
				st.ClientVersion = *in.ClientVersion
			}
			if st.Client != "" && (!clientRe.MatchString(st.Client) || st.ClientVersion < 1 || st.ClientVersion > 1<<31-1) {
				return ErrClient
			}
		} else if in.ClientVersion != nil {
			return ErrClient
		}
		changed := !strings.EqualFold(st.Username, before.Username) || st.Client != before.Client || st.ClientVersion != before.ClientVersion
		keep := s.secrets.With(tx)
		for name, v := range map[secrets.Name]*string{secrets.AniDBPassword: in.Password, secrets.AniDBKey: in.Key} {
			if v == nil {
				continue
			}
			if len(*v) > 200 || strings.ContainsFunc(*v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
				return ErrUsername
			}
			value := strings.TrimSpace(*v)
			if st.PauseKind == "login" && !changed {
				// Re-entering the same secret doesn't lift a pause. Replacing
				// one that can no longer be decrypted does.
				old, _, readErr := keep.Get(ctx, name)
				changed = old != value || (readErr != nil && !errors.Is(readErr, secrets.ErrNotSet))
			}
			if value == "" {
				err = keep.Delete(ctx, name)
			} else {
				err = keep.Set(ctx, name, *v)
			}
			if err != nil {
				return err
			}
		}
		password, _, err := s.hasSecrets(ctx, tx)
		if err != nil {
			return err
		}
		if st.Mode != FilesOff && incomplete(st, password) != "" {
			if in.Mode != nil {
				return ErrAccount
			}
			st.Mode = FilesOff // part of the account was taken away
		}
		clearLogin := changed && st.PauseKind == "login"
		_, err = tx.NewRaw(`UPDATE anidb_udp SET mode = ?0, username = ?1, client = ?2, client_version = ?3, port = ?4,
			paused_until = CASE WHEN ?5 THEN NULL ELSE paused_until END,
			pause_reason = CASE WHEN ?5 THEN '' ELSE pause_reason END,
			pause_kind = CASE WHEN ?5 THEN '' ELSE pause_kind END`,
			string(st.Mode), st.Username, st.Client, st.ClientVersion, st.Port, clearLogin).Exec(ctx)
		if err != nil {
			return fmt.Errorf("save AniDB file check: %w", err)
		}
		if clearLogin && st.PausedUntil != nil && resume != nil {
			return resume(ctx, tx, *st.PausedUntil)
		}
		return nil
	})
}

// AnimeOfFile says which AniDB anime a file belongs to, 0 when AniDB doesn't
// know the file. The path is a resolved one; a link isn't followed. It reads the
// whole file once; the hash and the answer are kept.
// A *Paused says that no more files can be looked up for now. Call EndFiles when
// done with a series of files.
func (s *Service) AnimeOfFile(ctx context.Context, path string) (int, error) {
	s.udpMu.Lock()
	defer s.udpMu.Unlock()
	hash, size, err := s.hashFile(ctx, path)
	if err != nil {
		return 0, err
	}
	var aid int
	err = s.db.NewRaw(`SELECT aid FROM anidb_files WHERE ed2k = ? AND size = ? AND aid IS NOT NULL
		AND (aid > 0 OR asked_at > ?) ORDER BY asked_at DESC LIMIT 1`, hash, size, s.now().Add(-unknownFor)).Scan(ctx, &aid)
	if err == nil {
		return aid, nil
	}
	if !db.IsNoRows(err) {
		return 0, err
	}
	aid, err = s.askFile(ctx, hash, size)
	if err != nil {
		// askFile turns UDP errors into pauses. Other errors here are
		// failures of the shared limiter, not of this file.
		var pause *Paused
		if errors.As(err, &pause) || ctx.Err() != nil {
			return 0, err
		}
		return 0, fmt.Errorf("%w: %w", ErrFileCheckState, err)
	}
	_, err = s.db.NewRaw("UPDATE anidb_files SET aid = ?, asked_at = ? WHERE ed2k = ? AND size = ?", aid, s.now(), hash, size).Exec(ctx)
	return aid, err
}

// hashFile is the file's hash, from the last time it was read if it's still the
// same file.
func (s *Service) hashFile(ctx context.Context, path string) (string, int64, error) {
	at, err := os.Lstat(path)
	if err != nil {
		return "", 0, err
	}
	if !at.Mode().IsRegular() {
		return "", 0, errors.New("it isn't a file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !os.SameFile(at, st) {
		return "", 0, errors.New("the file was replaced while it was opened")
	}
	mod := st.ModTime().Truncate(time.Microsecond) // what the database keeps
	var hash string
	err = s.db.NewRaw("SELECT ed2k FROM anidb_files WHERE path = ? AND size = ? AND modified_at = ?", path, st.Size(), mod).Scan(ctx, &hash)
	if err == nil {
		return hash, st.Size(), nil
	}
	if !db.IsNoRows(err) {
		return "", 0, err
	}
	hash, size, err := ed2k(ctx, f)
	if err != nil {
		return "", 0, err
	}
	if now, err := f.Stat(); err != nil || now.Size() != size || !now.ModTime().Equal(st.ModTime()) {
		return "", 0, errors.New("the file changed while it was read")
	}
	_, err = s.db.NewRaw(`INSERT INTO anidb_files (path, size, modified_at, ed2k) VALUES (?, ?, ?, ?)
		ON CONFLICT (path) DO UPDATE SET size = EXCLUDED.size, modified_at = EXCLUDED.modified_at, ed2k = EXCLUDED.ed2k, aid = NULL, asked_at = NULL`,
		path, size, mod, hash).Exec(ctx)
	return hash, size, err
}

// askFile asks AniDB, logging in first if need be. Whatever goes wrong pauses
// the file check, so a mistake can't turn into a row of refused requests.
func (s *Service) askFile(ctx context.Context, hash string, size int64) (int, error) {
	if s.udp != nil && time.Since(s.udp.last) >= udpSession {
		s.dropUDP()
	}
	for try := 0; ; try++ {
		if err := s.mayAsk(ctx); err != nil {
			return 0, err
		}
		err := error(nil)
		if s.udp == nil {
			err = s.openUDP(ctx)
		}
		var aid int
		if err == nil {
			aid, err = s.udp.file(ctx, hash, size)
		}
		if err == nil {
			_, err = s.db.NewRaw("UPDATE anidb_udp SET bans = 0, failures = 0, paused_until = NULL, pause_kind = '', pause_reason = ''").Exec(ctx)
			return aid, err
		}
		s.dropUDP()
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if errors.Is(err, errNoSession) && try == 0 {
			continue
		}
		return 0, s.pauseUDP(ctx, err)
	}
}

// mayAsk returns a *Paused during a pause, and when the day's files are used up.
func (s *Service) mayAsk(ctx context.Context) error {
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		st, err := s.udpState(ctx, tx, "FOR UPDATE")
		if err != nil {
			return err
		}
		now := s.now()
		if st.PausedUntil != nil && st.PausedUntil.After(now) {
			return &Paused{st.PauseReason, *st.PausedUntil}
		}
		// A ban is for the address, so one of the HTTP API counts here too.
		var web state
		if err := tx.NewRaw("SELECT "+stateColumns+" FROM anidb_state").Scan(ctx, &web); err != nil {
			return err
		}
		if web.Bans > 0 && web.PausedUntil != nil && web.PausedUntil.After(now) {
			return &Paused{web.PauseReason, *web.PausedUntil}
		}
		var at time.Time
		err = tx.NewRaw("SELECT asked_at FROM anidb_files WHERE asked_at > ? ORDER BY asked_at DESC OFFSET ? LIMIT 1", now.Add(-day), MaxFilesPerDay-1).Scan(ctx, &at)
		if err == nil {
			return &Paused{fmt.Sprintf("%d files were checked in the last 24 hours, the most Curator asks for", MaxFilesPerDay), at.Add(day)}
		}
		if !db.IsNoRows(err) {
			return err
		}
		// After a ban or a failure this is the one try. The next pause is saved
		// first and only an answer lifts it, so a crash can't win another.
		if st.Bans > 0 || st.Failures > 0 {
			// A refused login may have replaced the old reason, and a
			// corrected account clears it without resetting the counters.
			if st.PauseKind == "" || st.PauseKind == "login" || st.PauseReason == "" {
				st.PauseKind, st.PauseReason = "failure", "An earlier AniDB file check failed"
				if st.Bans > 0 {
					st.PauseKind, st.PauseReason = "ban", errBanned.Error()
				}
			}
			_, err := tx.NewRaw("UPDATE anidb_udp SET paused_until = ?, pause_kind = ?, pause_reason = ?",
				nextPause(now, st.Bans, st.Failures), st.PauseKind, st.PauseReason).Exec(ctx)
			return err
		}
		return nil
	})
}

func nextPause(now time.Time, bans, failures int) time.Time {
	t := now
	if bans > 0 {
		t = now.Add(double(banWait, maxBanWait, bans))
	}
	if failures > 0 {
		if f := now.Add(double(failWait, maxFailWait, failures)); f.After(t) {
			t = f
		}
	}
	return t
}

// pauseUDP records a failure and returns the pause it means.
func (s *Service) pauseUDP(ctx context.Context, cause error) error {
	p := &Paused{Reason: cause.Error()}
	err := s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		st, err := s.udpState(ctx, tx, "FOR UPDATE")
		if err != nil {
			return err
		}
		kind, now := "failure", s.now()
		switch {
		case errors.Is(cause, errBanned):
			kind = "ban"
			st.Bans++
			p.Until = nextPause(now, st.Bans, 0)
		case errors.Is(cause, errLogin):
			// Until the user changes something, or a day. AniDB answered, so
			// earlier bans don't make it longer.
			kind = "login"
			p.Until = now.Add(day)
		default:
			st.Failures++
			p.Until = nextPause(now, st.Bans, st.Failures)
		}
		_, err = tx.NewRaw("UPDATE anidb_udp SET bans = ?, failures = ?, paused_until = ?, pause_kind = ?, pause_reason = ?",
			st.Bans, st.Failures, p.Until, kind, p.Reason).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("record AniDB pause: %w", err)
	}
	s.log.Warn("AniDB file check paused", "reason", p.Reason, "until", p.Until)
	return p
}

// pace waits for the next packet's turn. The turn is saved before the packet
// goes out, so a restart can't bring two close together.
func (s *Service) pace(ctx context.Context) error {
	var wait time.Duration
	err := s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		st, err := s.udpState(ctx, tx, "FOR UPDATE")
		if err != nil {
			return err
		}
		now := s.now()
		at := now
		if st.NextAt != nil && st.NextAt.After(now) {
			at = *st.NextAt
		}
		wait = at.Sub(now)
		_, err = tx.NewRaw("UPDATE anidb_udp SET next_at = ?", at.Add(s.udpGap)).Exec(ctx)
		return err
	})
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

func (s *Service) openUDP(ctx context.Context) error {
	st, err := s.udpState(ctx, s.db, "")
	if err != nil {
		return err
	}
	password, _, err := s.secrets.Get(ctx, secrets.AniDBPassword)
	if err != nil {
		return fmt.Errorf("%w: %w", errLogin, err)
	}
	key, _, err := s.secrets.Get(ctx, secrets.AniDBKey)
	if err != nil && !errors.Is(err, secrets.ErrNotSet) {
		return fmt.Errorf("%w: %w", errLogin, err)
	}
	u, err := dialUDP(ctx, s.udpTo, st.Port, s.udpWait, s.pace)
	if err != nil {
		return err
	}
	s.udp = u
	return u.login(ctx, udpLogin{user: strings.ToLower(st.Username), password: password, key: key, client: st.Client, version: st.ClientVersion, port: st.Port})
}

func (s *Service) dropUDP() {
	if s.udp != nil {
		_ = s.udp.conn.Close()
		s.udp = nil
	}
}

// EndFiles logs out after a series of files.
func (s *Service) EndFiles(ctx context.Context) {
	s.udpMu.Lock()
	defer s.udpMu.Unlock()
	if s.udp == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*s.udpGap+s.udpWait)
	defer cancel()
	s.udp.close(ctx)
	s.udp = nil
}
