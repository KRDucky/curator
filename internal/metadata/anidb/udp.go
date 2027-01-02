package anidb

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// The UDP API (https://wiki.anidb.net/UDP_API_Definition), for one thing: which
// anime a file belongs to. One packet goes out and its answer comes back before
// the next. Nothing is sent twice by itself.

// Variable only so that web/tests can point the built app away from AniDB.
var udpAddr = "api.anidb.net:9000"

const (
	udpAnswer  = 30 * time.Second // how long to wait for an answer
	udpSession = 30 * time.Minute // AniDB ends one that is idle for 35
)

var (
	// errLogin: AniDB won't have this account or client. Trying again can't help.
	errLogin = errors.New("AniDB refused the login")
	// errNoSession: AniDB has forgotten the login.
	errNoSession = errors.New("AniDB ended the session")
)

type udpLogin struct {
	user, password, key string // key: the UDP API key from the user's profile, for encryption
	client              string
	version, port       int
}

// udpConn is one connection, logged in or not.
type udpConn struct {
	conn    net.Conn
	wait    time.Duration
	pace    func(context.Context) error // waits until a packet may go out
	aes     *[md5.Size]byte
	session string
	last    time.Time
	tag     int
}

func dialUDP(ctx context.Context, addr string, port int, wait time.Duration, pace func(context.Context) error) (*udpConn, error) {
	d := net.Dialer{LocalAddr: &net.UDPAddr{Port: port}, Timeout: wait}
	c, err := d.DialContext(ctx, "udp4", addr)
	if err != nil {
		return nil, fmt.Errorf("AniDB can't be reached: %w", err)
	}
	return &udpConn{conn: c, wait: wait, pace: pace}, nil
}

// escape writes a value the way the API wants it.
var escape = strings.NewReplacer("&", "&amp;", "\n", "<br />")

// command sends one command and returns the answer's code, the rest of its
// first line, and its other lines. Errors never hold what was sent.
func (u *udpConn) command(ctx context.Context, name string, args ...string) (code int, text string, lines []string, err error) {
	if err := u.pace(ctx); err != nil {
		return 0, "", nil, err
	}
	u.tag++
	tag := "c" + strconv.Itoa(u.tag)
	var b strings.Builder
	b.WriteString(name)
	sep := " "
	for i := 0; i+1 < len(args); i += 2 {
		b.WriteString(sep + args[i] + "=" + escape.Replace(args[i+1]))
		sep = "&"
	}
	b.WriteString(sep + "tag=" + tag)
	packet := []byte(b.String())
	if u.aes != nil {
		packet = encrypt(*u.aes, packet)
	}
	stop := context.AfterFunc(ctx, func() { _ = u.conn.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	if err := u.conn.SetReadDeadline(time.Now().Add(u.wait)); err != nil {
		return 0, "", nil, err
	}
	if _, err := u.conn.Write(packet); err != nil {
		return 0, "", nil, fmt.Errorf("AniDB can't be reached: %w", err)
	}
	u.last = time.Now()
	buf := make([]byte, 4096)
	for {
		n, err := u.conn.Read(buf)
		if ctx.Err() != nil {
			return 0, "", nil, ctx.Err()
		}
		if err != nil {
			return 0, "", nil, errors.New("AniDB didn't answer")
		}
		answer := buf[:n]
		if u.aes != nil {
			if plain, ok := decrypt(*u.aes, answer); ok {
				answer = plain
			}
		}
		if code, text, lines, ok := readAnswer(string(answer), tag); ok {
			return code, text, lines, nil
		}
	}
}

// readAnswer reads "tag code text". An answer to an earlier command isn't ok. A
// ban or server trouble may come without a tag.
func readAnswer(s, tag string) (code int, text string, lines []string, ok bool) {
	all := strings.Split(strings.TrimRight(s, "\r\n\x00"), "\n")
	first := strings.TrimRight(all[0], "\r")
	rest, tagged := strings.CutPrefix(first, tag+" ")
	num, text, _ := strings.Cut(rest, " ")
	code, err := strconv.Atoi(num)
	if err != nil || len(num) != 3 || !tagged && code < 500 {
		return 0, "", nil, false
	}
	return code, strings.TrimSpace(text), all[1:], true
}

// failed turns an answer that no command expects into an error.
func failed(code int, text string) error {
	switch code {
	case 555:
		return fmt.Errorf("%w over UDP", errBanned)
	case 501, 506:
		return errNoSession
	case 500:
		return fmt.Errorf("%w: check the user name and password", errLogin)
	case 394:
		return fmt.Errorf("%w: it doesn't know that user name", errLogin)
	case 309:
		return fmt.Errorf("%w: your AniDB profile has no UDP API key", errLogin)
	case 503:
		return fmt.Errorf("%w: the client version is too old", errLogin)
	case 504:
		return fmt.Errorf("%w: AniDB doesn't accept this client", errLogin)
	}
	return fmt.Errorf("AniDB answered %d %s", code, cut(text, 100))
}

// login starts a session. With a key everything after it is encrypted, the
// password included; without one AniDB only takes the password as it is.
func (u *udpConn) login(ctx context.Context, l udpLogin) error {
	u.session, u.aes = "", nil
	if l.key != "" {
		code, text, _, err := u.command(ctx, "ENCRYPT", "user", l.user, "type", "1")
		if err != nil {
			return err
		}
		salt, _, _ := strings.Cut(text, " ")
		if code != 209 || salt == "" {
			return failed(code, text)
		}
		key := md5.Sum([]byte(l.key + salt))
		u.aes = &key
	}
	code, text, _, err := u.command(ctx, "AUTH", "user", l.user, "pass", l.password, "protover", "3",
		"client", l.client, "clientver", strconv.Itoa(l.version), "enc", "UTF8")
	if err != nil {
		return err
	}
	session, _, _ := strings.Cut(text, " ")
	if code != 200 && code != 201 || session == "" {
		return failed(code, text)
	}
	u.session = session
	return nil
}

// file asks which anime a file belongs to; 0 when AniDB doesn't know it.
func (u *udpConn) file(ctx context.Context, hash string, size int64) (int, error) {
	// fmask: only the anime. The hash and size are all AniDB learns of the file.
	code, text, lines, err := u.command(ctx, "FILE", "size", strconv.FormatInt(size, 10), "ed2k", hash,
		"fmask", "4000000000", "amask", "00000000", "s", u.session)
	if err != nil {
		return 0, err
	}
	switch code {
	case 220:
		if len(lines) > 0 {
			f := strings.Split(strings.TrimRight(lines[0], "\r"), "|")
			if aid, err := strconv.Atoi(f[min(1, len(f)-1)]); err == nil && len(f) == 2 && aid > 0 {
				return aid, nil
			}
		}
		return 0, errors.New("AniDB's answer about a file can't be read")
	case 320, 322: // none, or several
		return 0, nil
	}
	return 0, failed(code, text)
}

// close logs out, if that's still of use, and gives the port back.
func (u *udpConn) close(ctx context.Context) {
	if u.session != "" && time.Since(u.last) < udpSession {
		_, _, _, _ = u.command(ctx, "LOGOUT", "s", u.session)
	}
	_ = u.conn.Close()
}

// AniDB encrypts with AES-128, each block by itself, padded as in PKCS#5.
func encrypt(key [md5.Size]byte, p []byte) []byte {
	c, err := aes.NewCipher(key[:])
	if err != nil {
		panic(err) // the key has the right length
	}
	pad := aes.BlockSize - len(p)%aes.BlockSize
	out := append(bytes.Clone(p), bytes.Repeat([]byte{byte(pad)}, pad)...)
	for i := 0; i < len(out); i += aes.BlockSize {
		c.Encrypt(out[i:], out[i:])
	}
	return out
}

func decrypt(key [md5.Size]byte, p []byte) ([]byte, bool) {
	if len(p) == 0 || len(p)%aes.BlockSize != 0 {
		return nil, false
	}
	c, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, false
	}
	out := make([]byte, len(p))
	for i := 0; i < len(p); i += aes.BlockSize {
		c.Decrypt(out[i:], p[i:])
	}
	pad := int(out[len(out)-1])
	if pad < 1 || pad > aes.BlockSize || !bytes.Equal(out[len(out)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, false
	}
	return out[:len(out)-pad], true
}
