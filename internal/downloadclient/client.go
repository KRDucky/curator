// Package downloadclient hands releases to SABnzbd, NZBGet, Weaver and
// qBittorrent and reports how they are doing (DESIGN.md "Download clients").
//
// The programs sit behind api. Store keeps the user's clients and how they
// failed. Service picks the client for a release and puts the two together.
//
// What a client answers is untrusted: paths it reports are translated by
// Settings.Local, and must still be confined before anything is touched.
package downloadclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/KRDucky/curator/internal/profile"
)

const (
	callTimeout = 30 * time.Second
	maxAnswer   = 32 << 20
)

// Kind is the program.
type Kind string

const (
	SABnzbd     Kind = "sabnzbd"
	NZBGet      Kind = "nzbget" // and Weaver, which has the same API
	QBittorrent Kind = "qbittorrent"
)

// Name is what the program calls itself.
func (k Kind) Name() string {
	switch k {
	case SABnzbd:
		return "SABnzbd"
	case NZBGet:
		return "NZBGet or Weaver"
	case QBittorrent:
		return "qBittorrent"
	}
	return string(k)
}

// Protocol is what the program downloads; "" for an unknown one.
func (k Kind) Protocol() profile.Protocol {
	switch k {
	case SABnzbd, NZBGet:
		return profile.Usenet
	case QBittorrent:
		return profile.Torrent
	}
	return ""
}

// State is what a download is doing.
type State string

const (
	Queued      State = "queued"
	Downloading State = "downloading"
	Paused      State = "paused"
	Processing  State = "processing" // downloaded; checked, unpacked or moved now
	Seeding     State = "seeding"    // finished, and shared with others
	Completed   State = "completed"  // finished, and nothing more happens
	Failed      State = "failed"     // the release is no good
	Blocked     State = "blocked"    // the user has to act in the client
)

// Item is a download as its client reports it.
type Item struct {
	ID, Name   string
	State      State
	Reason     string // why it's paused, failed or blocked, or what is being done
	Size, Left int64
	Path       string // as the client sees it, a file or folder; "" is unknown
	Shared     bool   // another of the client's downloads has files in Path
	Ratio      float64
	Seeded     time.Duration
}

// Release is what to download: an NZB, a torrent or a magnet link.
type Release struct {
	Name   string
	Data   []byte
	Magnet string
}

// Added is a download the client has.
type Added struct {
	ID      string
	Existed bool // it had it before, in Curator's category
}

// ErrorKind says what went wrong with a call.
type ErrorKind string

const (
	Unavailable   ErrorKind = "unavailable"   // no answer, or a server error
	LoginRefused  ErrorKind = "login_refused" // the user has to act
	BadAnswer     ErrorKind = "bad_answer"    // not the program, or it refuses Curator's address
	Misconfigured ErrorKind = "misconfigured" // a setting in the client is missing
	Rejected      ErrorKind = "rejected"      // it's the release, not the client
	Unclear       ErrorKind = "unclear"       // the answer was lost; the client may have the release
)

// Error is a failed call, for the user to read. It never holds the password.
type Error struct {
	Client string
	Kind   ErrorKind
	Reason string

	before bool // it failed before the client was sent the release
}

func (e *Error) Error() string { return e.Client + ": " + e.Reason }

// Connection is how to reach a client.
type Connection struct {
	Kind     Kind
	Name     string // for messages
	URL      string // the program's address, with its URL base if it has one
	Username string // qBittorrent and NZBGet; "" when it needs none
	Password string // or the API key
}

// api is one program.
type api interface {
	version(context.Context) (string, error)
	// categories proves that Curator is let in.
	categories(context.Context) ([]string, error)
	// folder is where finished downloads go, as the client sees it.
	folder(context.Context) (string, error)
	// ready makes sure that the client is up and has the category.
	ready(ctx context.Context, category string) error
	// add sends the release. hold keeps the client's own seeding rules from
	// removing the files before Curator has them.
	add(ctx context.Context, r Release, category string, hold bool) (Added, error)
	// items returns those of the downloads that the client has.
	items(ctx context.Context, ids []string) (map[string]Item, error)
	// remove drops a download from the client, with its files if asked.
	remove(ctx context.Context, id string, files bool) error
}

func connect(c Connection, userAgent string) (api, error) {
	base, err := address(c.URL)
	if err != nil {
		return nil, err
	}
	w := &wire{Connection: c, base: base, userAgent: userAgent, http: &http.Client{
		Timeout: callTimeout,
		// A redirect would take the password elsewhere, and turn POST into GET.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	switch c.Kind {
	case SABnzbd:
		return &sabnzbd{w}, nil
	case NZBGet:
		return newNzbget(w), nil
	case QBittorrent:
		return newQbittorrent(w), nil
	}
	return nil, refuse("unknown download client %q", string(c.Kind))
}

// address checks a client's URL.
func address(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "":
		return "", refuse("the URL must start with http:// or https:// and name a server")
	case u.User != nil:
		return "", refuse("leave the user name and password out of the URL; they have their own fields")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return "", refuse("enter only the client's address, without a ? or # and what follows")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// wire carries calls to one client.
type wire struct {
	Connection
	base, userAgent string
	http            *http.Client
	basic           bool // send the username and password with every call
}

func (w *wire) fail(k ErrorKind, format string, args ...any) *Error {
	return &Error{Client: w.Name, Kind: k, Reason: fmt.Sprintf(format, args...)}
}

func (w *wire) notIt() *Error {
	return w.fail(BadAnswer, "what answers there isn't %s; check the URL, and the URL base if you set one", w.Kind.Name())
}

// send posts a body, or gets when there is none. Any status but a redirect or
// a server error is the caller's to judge.
func (w *wire) send(ctx context.Context, path, contentType string, body io.Reader) (int, string, error) {
	method := http.MethodPost
	if body == nil {
		method = http.MethodGet
	}
	r, err := http.NewRequestWithContext(ctx, method, w.base+path, body)
	if err != nil {
		return 0, "", w.fail(BadAnswer, "the URL can't be used")
	}
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	if w.userAgent != "" {
		r.Header.Set("User-Agent", w.userAgent)
	}
	if w.basic {
		r.SetBasicAuth(w.Username, w.Password)
	}
	resp, err := w.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		return 0, "", w.fail(Unavailable, "%s", networkReason(r.URL.Host, err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	switch {
	case ctx.Err() != nil:
		return 0, "", ctx.Err()
	case err != nil:
		return 0, "", w.fail(Unavailable, "the answer was cut off")
	case len(b) > maxAnswer:
		return 0, "", w.fail(BadAnswer, "the answer is larger than %d MiB", maxAnswer>>20)
	case resp.StatusCode >= 500:
		return 0, "", w.fail(Unavailable, "%s had an error (HTTP %d); its log says more", w.Kind.Name(), resp.StatusCode)
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return 0, "", w.fail(BadAnswer, "the address redirects to another one; open it in a browser and enter the URL you end up at")
	}
	return resp.StatusCode, string(b), nil
}

func networkReason(host string, err error) string {
	var dns *net.DNSError
	var op *net.OpError
	var ne net.Error
	switch {
	case errors.As(err, &dns):
		return "can't find " + host + "; check the name, and that Curator's container is on the same Docker network"
	case errors.As(err, &ne) && ne.Timeout():
		return host + " didn't answer in time"
	case errors.As(err, &op) && op.Op == "dial":
		return "can't connect to " + host + "; check the address and port, and that Curator's container can reach it"
	case strings.Contains(err.Error(), "x509") || strings.Contains(err.Error(), "tls:") || strings.Contains(err.Error(), "HTTP response to HTTPS"):
		return "the secure connection to " + host + " failed; check its certificate, or whether the URL should be http"
	}
	return "no usable answer from " + host
}

// said makes a client's own words fit to show.
func (w *wire) said(s string) string {
	if w.Password != "" {
		s = strings.ReplaceAll(s, w.Password, "•••")
	}
	return clean(s)
}

func clean(s string) string {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, "�"), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// fileName is a release's name, fit for an upload.
func fileName(name, ext string) string {
	name = strings.Trim(strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\"`, r) {
			return '-'
		}
		return r
	}, clean(name)), ". ")
	if name == "" {
		name = "release"
	}
	return name + ext
}

// InputError is something the user entered that can't be used.
type InputError struct{ Reason string }

func (e *InputError) Error() string { return e.Reason }

func refuse(format string, args ...any) error {
	return &InputError{Reason: fmt.Sprintf(format, args...)}
}
