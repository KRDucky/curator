package downloadclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

type qbittorrent struct {
	*wire
	mu       sync.Mutex
	signedIn bool
	settle   time.Duration // between looks for a torrent it just took
}

func newQbittorrent(w *wire) *qbittorrent {
	w.http.Jar, _ = cookiejar.New(nil) // never fails
	return &qbittorrent{wire: w, settle: 200 * time.Millisecond}
}

func (q *qbittorrent) signIn(ctx context.Context) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.signedIn || q.Username == "" {
		return nil
	}
	form := url.Values{"username": {q.Username}, "password": {q.Password}}
	status, body, err := q.send(ctx, "/api/v2/auth/login", formType, strings.NewReader(form.Encode()))
	switch {
	case err != nil:
		return err
	case status == 204 || status == 200 && strings.HasPrefix(body, "Ok"):
		q.signedIn = true
		return nil
	case status == 200 && strings.HasPrefix(body, "Fails"):
		return q.wrongPassword()
	case status == 401:
		return q.unauthorized(ctx)
	case status == 403:
		return q.fail(LoginRefused, "qBittorrent blocked Curator's address after too many failed sign-ins; correct the password, then restart qBittorrent or wait an hour")
	}
	return q.notIt()
}

func (q *qbittorrent) wrongPassword() error {
	return q.fail(LoginRefused, "the username or password is wrong; check them in qBittorrent under Options › Web UI")
}

// unauthorized tells a wrong password from qBittorrent refusing the address:
// then it refuses even its own sign-in page.
func (q *qbittorrent) unauthorized(ctx context.Context) error {
	status, _, err := q.send(ctx, "/", "", nil)
	if err == nil && status == 401 {
		return q.fail(BadAnswer, "qBittorrent refuses the address Curator uses. It must be reached on the same port as its own Web UI port: map 8080:8080, not 9090:8080, or set WEBUI_PORT to the outside port. A host name must be allowed under Options › Web UI › Server domains")
	}
	return q.wrongPassword()
}

const formType = "application/x-www-form-urlencoded"

// call posts to the Web API, and signs in when that's needed.
func (q *qbittorrent) call(ctx context.Context, path, contentType string, body []byte) (int, string, error) {
	for again := false; ; again = true {
		if err := q.signIn(ctx); err != nil {
			return 0, "", err
		}
		status, answer, err := q.send(ctx, "/api/v2/"+path, contentType, bytes.NewReader(body))
		if err != nil || status != 401 && status != 403 {
			return status, answer, err
		}
		if q.Username == "" {
			return 0, "", q.fail(LoginRefused, "qBittorrent asks for a sign-in; enter its username and password")
		}
		if again {
			return 0, "", q.unauthorized(ctx)
		}
		q.mu.Lock()
		q.signedIn = false
		q.mu.Unlock()
	}
}

func (q *qbittorrent) get(ctx context.Context, path string, form url.Values) (string, error) {
	status, body, err := q.call(ctx, path, formType, []byte(form.Encode()))
	if err == nil && status != 200 {
		err = q.notIt()
	}
	return body, err
}

func (q *qbittorrent) version(ctx context.Context) (string, error) {
	body, err := q.get(ctx, "app/version", nil)
	if err != nil {
		return "", err
	}
	v, ok := strings.CutPrefix(strings.TrimSpace(body), "v")
	if !ok || len(v) > 40 {
		return "", q.notIt()
	}
	return clean(v), nil
}

func (q *qbittorrent) categories(ctx context.Context) ([]string, error) {
	body, err := q.get(ctx, "torrents/categories", nil)
	if err != nil {
		return nil, err
	}
	var all map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &all) != nil {
		return nil, q.notIt()
	}
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

func (q *qbittorrent) folder(ctx context.Context) (string, error) {
	return q.get(ctx, "app/defaultSavePath", nil)
}

func (q *qbittorrent) ready(ctx context.Context, category string) error {
	have, err := q.categories(ctx)
	if err != nil || slices.Contains(have, category) {
		return err
	}
	form := url.Values{"category": {category}, "savePath": {""}}
	status, _, err := q.call(ctx, "torrents/createCategory", formType, []byte(form.Encode()))
	if err != nil {
		return err
	}
	if status != 200 && status != 409 { // 409: it was made meanwhile
		return q.fail(Misconfigured, "qBittorrent didn't create the category %q (HTTP %d)", category, status)
	}
	return nil
}

type qbitTorrent struct {
	Hash        string  `json:"hash"`
	Name        string  `json:"name"`
	Category    string  `json:"category"`
	State       string  `json:"state"`
	Size        int64   `json:"size"`
	Left        int64   `json:"amount_left"`
	ContentPath string  `json:"content_path"`
	SavePath    string  `json:"save_path"`
	Ratio       float64 `json:"ratio"`
	SeedingTime int64   `json:"seeding_time"`
}

func (q *qbittorrent) torrents(ctx context.Context, hashes []string) ([]qbitTorrent, error) {
	body, err := q.get(ctx, "torrents/info", url.Values{"hashes": {strings.Join(hashes, "|")}})
	if err != nil {
		return nil, err
	}
	var all []qbitTorrent
	if json.Unmarshal([]byte(body), &all) != nil {
		return nil, q.notIt()
	}
	return all, nil
}

func (q *qbittorrent) add(ctx context.Context, r Release, category string, hold bool) (Added, error) {
	hashes, err := r.hashes()
	if err != nil {
		return Added{}, q.fail(Rejected, "%s", err)
	}
	had, err := q.find(ctx, hashes, category)
	var e *Error
	if errors.As(err, &e) {
		e.before = e.Kind != Rejected
	}
	if err != nil {
		return Added{}, err
	}
	if had != "" && hold {
		// Another program that used the category may have added it.
		status, _, err := q.call(ctx, "torrents/setShareLimits", formType, []byte(url.Values{"hashes": {had},
			"ratioLimit": {"-1"}, "seedingTimeLimit": {"-1"}, "inactiveSeedingTimeLimit": {"-1"},
			"shareLimitAction": {"Default"}, "shareLimitsMode": {"Default"}}.Encode())) // the last two since 5.3
		if err == nil && status != 200 && status != 204 {
			err = q.fail(Misconfigured, "qBittorrent has the torrent already, and didn't let Curator turn off its seeding limits (HTTP %d)", status)
		}
		if err != nil {
			return Added{}, err
		}
	}
	if had != "" {
		return Added{ID: had, Existed: true}, nil
	}

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	fields := [][2]string{{"category", category}, {"stopped", "false"}, {"paused", "false"},
		{"contentLayout", "Subfolder"}} // so that its files never lie among another's
	if hold {
		fields = append(fields, [][2]string{{"ratioLimit", "-1"}, {"seedingTimeLimit", "-1"}, {"inactiveSeedingTimeLimit", "-1"}}...)
	}
	if r.Magnet != "" {
		fields = append(fields, [2]string{"urls", r.Magnet})
	}
	for _, f := range fields {
		_ = form.WriteField(f[0], f[1]) // a Buffer takes everything
	}
	if r.Magnet == "" {
		part, _ := form.CreateFormFile("torrents", fileName(r.Name, ".torrent"))
		_, _ = part.Write(r.Data)
	}
	_ = form.Close()

	status, answer, err := q.call(ctx, "torrents/add", form.FormDataContentType(), body.Bytes())
	switch {
	case errors.As(err, &e) && e.Kind == Unavailable:
		// It may have the torrent all the same: look.
	case err != nil:
		return Added{}, err
	case status == 415 || status == 200 && strings.HasPrefix(answer, "Fails"):
		return Added{}, q.fail(Rejected, "qBittorrent refused the torrent; its log says why")
	case status != 200 && status != 202 && status != 409:
		return Added{}, q.fail(Rejected, "qBittorrent refused the torrent (HTTP %d); its log says why", status)
	}
	// It takes a moment before a new torrent is listed.
	for range 15 {
		id, ferr := q.find(ctx, hashes, category)
		if ctx.Err() != nil {
			return Added{}, ctx.Err()
		}
		if id != "" {
			return Added{ID: id}, nil
		}
		if ferr != nil {
			err = ferr
			break
		}
		select {
		case <-ctx.Done():
			return Added{}, ctx.Err()
		case <-time.After(q.settle):
		}
	}
	if errors.As(err, &e) && e.Kind == Rejected {
		return Added{}, err
	}
	return Added{}, q.fail(Unclear, "qBittorrent may have the torrent, but doesn't list it; look there before trying again")
}

// find is the ID under which qBittorrent has the torrent in the category, or
// "". One in another category is the user's own, which Curator leaves alone.
func (q *qbittorrent) find(ctx context.Context, hashes []string, category string) (string, error) {
	all, err := q.torrents(ctx, hashes)
	if err != nil || len(all) == 0 {
		return "", err
	}
	if t := all[0]; t.Category != category {
		return "", q.fail(Rejected, "qBittorrent has this torrent already, in category %q rather than %q, so it isn't Curator's to manage", clean(t.Category), category)
	}
	return all[0].Hash, nil
}

func (q *qbittorrent) items(ctx context.Context, ids []string) (map[string]Item, error) {
	out := map[string]Item{}
	for some := range slices.Chunk(ids, 100) {
		all, err := q.torrents(ctx, some)
		if err != nil {
			return nil, err
		}
		for _, t := range all {
			state, reason := qbitState(t.State)
			if t.ContentPath != "" && strings.TrimRight(t.ContentPath, `/\`) == strings.TrimRight(t.SavePath, `/\`) {
				t.ContentPath = ""
				if reason == "" {
					reason = fmt.Sprintf("The torrent has no folder of its own, so its files lie among others in %s; move them into a folder in qBittorrent", clean(t.SavePath))
				}
			}
			out[t.Hash] = Item{ID: t.Hash, Name: clean(t.Name), State: state, Reason: reason, Size: t.Size, Left: t.Left,
				Path: t.ContentPath, Ratio: t.Ratio, Seeded: time.Duration(t.SeedingTime) * time.Second}
		}
	}
	return out, nil
}

func qbitState(s string) (State, string) {
	switch s {
	case "queuedDL", "checkingResumeData":
		return Queued, ""
	case "downloading", "forcedDL", "checkingDL", "allocating":
		return Downloading, ""
	case "metaDL", "forcedMetaDL":
		return Downloading, "waiting for the torrent's details from other users"
	case "stalledDL":
		return Downloading, "no one is sending data at the moment"
	case "pausedDL", "stoppedDL":
		return Paused, "stopped in qBittorrent"
	case "moving":
		return Processing, ""
	case "uploading", "stalledUP", "forcedUP", "queuedUP", "checkingUP":
		return Seeding, ""
	case "pausedUP", "stoppedUP":
		return Completed, ""
	case "missingFiles":
		return Blocked, "qBittorrent can't find the files any more; check its download folder"
	case "error":
		return Blocked, "qBittorrent reports an error, often a full disk or a folder it can't write to; its log says more"
	}
	return Blocked, "qBittorrent reports a state Curator doesn't know: " + clean(s)
}

func (q *qbittorrent) remove(ctx context.Context, id string, files bool) error {
	if !oneID(id) {
		return q.fail(Rejected, "%q isn't one download", clean(id))
	}
	del := "false"
	if files {
		del = "true"
	}
	_, err := q.get(ctx, "torrents/delete", url.Values{"hashes": {id}, "deleteFiles": {del}})
	return err
}

// oneID keeps words that mean every download out of a removal.
func oneID(id string) bool {
	return id != "" && !strings.ContainsAny(id, "|, ") && !slices.Contains([]string{"all", "failed", "completed"}, strings.ToLower(id))
}
