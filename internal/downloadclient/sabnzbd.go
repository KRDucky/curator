package downloadclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type sabnzbd struct{ *wire }

// call posts to the API, so the key is in no URL, and reads the answer into v.
func (s *sabnzbd) call(ctx context.Context, mode string, v any, params ...string) error {
	form := url.Values{"mode": {mode}, "output": {"json"}, "apikey": {s.Password}}
	for i := 0; i+1 < len(params); i += 2 {
		form.Set(params[i], params[i+1])
	}
	status, body, err := s.send(ctx, "/api", formType, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	return s.read(status, body, v)
}

func (s *sabnzbd) read(status int, body string, v any) error {
	var failure struct {
		Error string `json:"error"`
	}
	isJSON := json.Unmarshal([]byte(body), &failure) == nil
	text := failure.Error
	if !isJSON {
		text = body
	}
	switch {
	case strings.Contains(text, "API Key"):
		return s.fail(LoginRefused, "the API key was refused; copy the API key, not the NZB key, from SABnzbd under Config › General")
	case strings.Contains(text, "Hostname verification failed"):
		return s.fail(BadAnswer, "SABnzbd refuses the host name in the URL; add it to host_whitelist in SABnzbd under Config › Special")
	case strings.Contains(text, "External internet access denied"):
		return s.fail(BadAnswer, "SABnzbd doesn't let Curator's address in; set External internet access to Full API in SABnzbd under Config › General")
	case failure.Error != "":
		return s.fail(BadAnswer, "SABnzbd says: %s", s.said(failure.Error))
	case !isJSON || status != 200 || json.Unmarshal([]byte(body), v) != nil:
		return s.notIt()
	}
	return nil
}

func (s *sabnzbd) version(ctx context.Context) (string, error) {
	var v struct{ Version string }
	if err := s.call(ctx, "version", &v); err != nil {
		return "", err
	}
	if v.Version == "" {
		return "", s.notIt()
	}
	return clean(v.Version), nil
}

func (s *sabnzbd) categories(ctx context.Context) ([]string, error) {
	var v struct{ Categories []string }
	if err := s.call(ctx, "get_cats", &v); err != nil {
		return nil, err
	}
	if v.Categories == nil {
		return nil, s.notIt()
	}
	// "*" is what SABnzbd calls no category.
	return slices.DeleteFunc(v.Categories, func(c string) bool { return c == "*" }), nil
}

func (s *sabnzbd) folder(ctx context.Context) (string, error) {
	var v struct {
		Status struct {
			CompleteDir string `json:"completedir"`
		}
	}
	err := s.call(ctx, "fullstatus", &v, "skip_dashboard", "1")
	return v.Status.CompleteDir, err
}

func (s *sabnzbd) ready(ctx context.Context, category string) error {
	have, err := s.categories(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(have, func(c string) bool { return strings.EqualFold(c, category) }) {
		return s.fail(Misconfigured, "SABnzbd has no category %q; add it there under Config › Categories", category)
	}
	return nil
}

func (s *sabnzbd) add(ctx context.Context, r Release, category string, _ bool) (Added, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, f := range [][2]string{{"mode", "addfile"}, {"output", "json"}, {"apikey", s.Password}, {"cat", category}} {
		_ = form.WriteField(f[0], f[1]) // a Buffer takes everything
	}
	part, _ := form.CreateFormFile("name", fileName(r.Name, ".nzb"))
	_, _ = part.Write(r.Data)
	_ = form.Close()

	status, answer, err := s.send(ctx, "/api", form.FormDataContentType(), &body)
	var e *Error
	if errors.As(err, &e) && e.Kind == Unavailable {
		return Added{}, s.fail(Unclear, "SABnzbd may have the NZB, but its answer was lost (%s); look there before trying again", e.Reason)
	}
	if err != nil {
		return Added{}, err
	}
	var v struct {
		Status bool
		IDs    []string `json:"nzo_ids"`
	}
	if err := s.read(status, answer, &v); err != nil {
		return Added{}, err
	}
	if v.Status && (len(v.IDs) == 0 || !oneID(v.IDs[0])) {
		return Added{}, s.fail(Unclear, "SABnzbd took the NZB, but didn't say under which ID; look there before trying again")
	}
	if !v.Status {
		return Added{}, s.fail(Rejected, "SABnzbd refused the NZB without saying why; its log does. It may be broken or empty, or one SABnzbd had before")
	}
	return Added{ID: v.IDs[0]}, nil
}

func (s *sabnzbd) items(ctx context.Context, ids []string) (map[string]Item, error) {
	out := map[string]Item{}
	for some := range slices.Chunk(ids, 100) {
		// The queue first: a download that finishes in between is then in the
		// history, not missing from both.
		if err := s.queue(ctx, some, out); err != nil {
			return nil, err
		}
		if err := s.history(ctx, some, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *sabnzbd) queue(ctx context.Context, ids []string, out map[string]Item) error {
	var v struct {
		Queue *struct {
			Paused bool
			Slots  []struct {
				ID       string `json:"nzo_id"`
				Name     string `json:"filename"`
				Status   string
				MB       string `json:"mb"`
				MBLeft   string `json:"mbleft"`
				Priority string
				Labels   []string
			}
		}
	}
	if err := s.call(ctx, "queue", &v, "nzo_ids", strings.Join(ids, ",")); err != nil {
		return err
	}
	if v.Queue == nil {
		return s.notIt()
	}
	for _, x := range v.Queue.Slots {
		it := Item{ID: x.ID, Name: clean(x.Name), Size: megabytes(x.MB), Left: megabytes(x.MBLeft)}
		switch {
		case slices.Contains(x.Labels, "ENCRYPTED"):
			it.State, it.Reason = Blocked, "the archive needs a password; enter it in SABnzbd, or remove the download there"
		case x.Status == "Paused":
			it.State, it.Reason = Paused, "paused in SABnzbd"
		case v.Queue.Paused && x.Priority != "Force":
			it.State, it.Reason = Paused, "all of SABnzbd is paused"
		case x.Status == "Downloading":
			it.State = Downloading
		case x.Status == "Checking":
			it.State = Processing
		default:
			it.State = Queued
		}
		out[x.ID] = it
	}
	return nil
}

func (s *sabnzbd) history(ctx context.Context, ids []string, out map[string]Item) error {
	var v struct {
		History *struct {
			Slots []struct {
				ID      string `json:"nzo_id"`
				Name    string
				Status  string
				Bytes   int64
				Storage string
				Problem string `json:"fail_message"`
			}
		}
	}
	if err := s.call(ctx, "history", &v, "nzo_ids", strings.Join(ids, ",")); err != nil {
		return err
	}
	if v.History == nil {
		return s.notIt()
	}
	for _, x := range v.History.Slots {
		it := Item{ID: x.ID, Name: clean(x.Name), State: Processing, Size: x.Bytes}
		switch x.Status {
		case "Completed":
			it.State, it.Path = Completed, x.Storage
		case "Failed":
			it.State, it.Reason = Failed, s.said(x.Problem)
			if it.Reason == "" {
				it.Reason = "SABnzbd doesn't say why"
			}
		}
		out[x.ID] = it
	}
	return nil
}

// megabytes reads SABnzbd's "684.21", which is in MiB.
func megabytes(s string) int64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || !(f >= 0 && f < 1<<40) {
		return 0
	}
	return int64(f * (1 << 20))
}

func (s *sabnzbd) remove(ctx context.Context, id string, files bool) error {
	if !oneID(id) {
		return s.fail(Rejected, "%q isn't one download", clean(id))
	}
	del := "0"
	if files {
		del = "1"
	}
	var ignored struct{}
	for _, mode := range []string{"queue", "history"} {
		if err := s.call(ctx, mode, &ignored, "name", "delete", "value", id, "del_files", del); err != nil {
			return err
		}
	}
	left, err := s.items(ctx, []string{id})
	if err == nil && len(left) > 0 {
		err = s.fail(Unavailable, "SABnzbd still has the download after being told to remove it")
	}
	return err
}
