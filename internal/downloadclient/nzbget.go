package downloadclient

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// nzbget talks to NZBGet, and to Weaver, which answers the same calls.
//
// NZBGet counts its jobs from 1, and starts over when it's set up anew. So
// each is sent with a mark made from the NZB, which both programs keep and
// list, and a download's ID is the number and the mark: "12:0f3a…".
type nzbget struct {
	*wire
	asked  atomic.Bool   // whether the version is known
	weaver atomic.Bool   // as of the last look at it
	settle time.Duration // between looks for what it was told to do
}

const (
	markPrefix = "curator:"
	looks      = 15
	forced     = 900 // jobs with this priority go on when all is paused
)

func newNzbget(w *wire) *nzbget {
	w.basic = true
	return &nzbget{wire: w, settle: 200 * time.Millisecond}
}

func (n *nzbget) program() string {
	if n.weaver.Load() {
		return "Weaver"
	}
	return "NZBGet"
}

// refused is an error the program itself answered with.
type refused struct {
	Code    int
	Message string
}

// rpc calls a method and reads its result into v. no is the program's own
// refusal; err is anything else.
func (n *nzbget) rpc(ctx context.Context, method string, v any, params ...any) (no *refused, err error) {
	if params == nil {
		params = []any{}
	}
	body, err := json.Marshal(map[string]any{"version": "1.1", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	status, answer, err := n.send(ctx, "/jsonrpc", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	switch status {
	case 401:
		return nil, n.fail(LoginRefused, "the sign-in was refused; check the username and password of NZBGet under Settings › Security, or use an API key of Weaver as the password")
	case 403:
		return nil, n.fail(LoginRefused, "the sign-in isn't allowed to do this; Weaver needs an API key that may \"Control the queue\", NZBGet its control username and password")
	case 413:
		return &refused{413, "too large"}, nil
	}
	var a struct {
		Result json.RawMessage
		Error  *refused
	}
	if json.Unmarshal([]byte(answer), &a) != nil {
		return nil, n.notIt()
	}
	if a.Error != nil && a.Error.Code == 401 {
		return nil, n.fail(LoginRefused, "NZBGet doesn't let this username do that; use its control username and password")
	}
	if a.Error != nil {
		return a.Error, nil
	}
	if status != 200 || len(a.Result) == 0 || string(a.Result) == "null" || json.Unmarshal(a.Result, v) != nil {
		return nil, n.notIt()
	}
	return nil, nil
}

// call is rpc for what the program has no reason to refuse.
func (n *nzbget) call(ctx context.Context, method string, v any, params ...any) error {
	no, err := n.rpc(ctx, method, v, params...)
	if err == nil && no != nil {
		err = n.fail(BadAnswer, "%s refused a call (%s): %s", n.program(), method, n.said(no.Message))
	}
	return err
}

func (n *nzbget) version(ctx context.Context) (string, error) {
	var v string
	if err := n.call(ctx, "version", &v); err != nil {
		return "", err
	}
	if api, ok := strings.CutSuffix(v, "-weaver"); ok {
		n.weaver.Store(true)
		n.asked.Store(true)
		return "Weaver (NZBGet API " + clean(api) + ")", nil
	}
	n.weaver.Store(false)
	major, _, _ := strings.Cut(v, ".")
	number, err := strconv.Atoi(major)
	if err != nil {
		return "", n.notIt()
	}
	if number < 18 { // editqueue took other parameters
		return "", n.fail(Misconfigured, "NZBGet %s is too old; Curator needs version 18 or newer", clean(v))
	}
	n.asked.Store(true)
	return "NZBGet " + clean(v), nil
}

type nzbOption struct{ Name, Value string }

// config holds the passwords of NZBGet and its news servers: show none of it.
func (n *nzbget) config(ctx context.Context) ([]nzbOption, error) {
	var all []nzbOption
	err := n.call(ctx, "config", &all)
	return all, err
}

func (n *nzbget) categories(ctx context.Context) ([]string, error) {
	all, err := n.config(ctx)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, o := range all {
		number, ok := strings.CutSuffix(strings.TrimPrefix(o.Name, "Category"), ".Name")
		if _, err := strconv.Atoi(number); ok && err == nil && o.Value != "" {
			names = append(names, o.Value)
		}
	}
	return names, nil
}

func (n *nzbget) folder(ctx context.Context) (string, error) {
	all, err := n.config(ctx)
	for _, o := range all {
		if o.Name == "DestDir" {
			return o.Value, err
		}
	}
	return "", err
}

// ready doesn't look for the category: both programs make a folder for one
// they don't know.
func (n *nzbget) ready(ctx context.Context, _ string) error {
	_, err := n.version(ctx)
	return err
}

type nzbJob struct {
	Number   int64  `json:"NZBID"`
	Name     string `json:"NZBName"`
	Mark     string `json:"DupeKey"`
	Category string
	Status   string

	FileSizeHi   int64  // the upper half of a 64-bit number
	FileSizeLo   int64  // and the lower
	RemainingHi  int64  `json:"RemainingSizeHi"`
	RemainingLo  int64  `json:"RemainingSizeLo"`
	MaxPriority  int    // in the queue
	UnpackStatus string // in the history, as is the rest
	DestDir      string
	FinalDir     string // where a script put it
}

func (j nzbJob) id() string {
	mark, ok := strings.CutPrefix(j.Mark, markPrefix)
	if !ok {
		return "" // not Curator's
	}
	return strconv.FormatInt(j.Number, 10) + ":" + mark
}

func (j nzbJob) folder() string {
	if j.FinalDir != "" {
		return j.FinalDir
	}
	return j.DestDir
}

// jobs lists all there are; neither program can be asked for some only.
func (n *nzbget) jobs(ctx context.Context) (queue, history []nzbJob, err error) {
	// The queue first: a download that finishes in between is then in the
	// history, not missing from both.
	if err := n.call(ctx, "listgroups", &queue, 0); err != nil {
		return nil, nil, err
	}
	if err := n.call(ctx, "history", &history, false); err != nil {
		return nil, nil, err
	}
	return queue, history, nil
}

// jobName leaves out what neither program allows in a folder's name. Weaver
// would still list the job under the old one, and the folder wouldn't fit it.
var jobName = strings.NewReplacer("<", "_", ">", "_", ":", "_", `"`, "_", "|", "_", "?", "_", "*", "_")

func mark(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

// find is the ID of a job with the mark that isn't over without success.
func (n *nzbget) find(ctx context.Context, mark, category string) (string, error) {
	queue, history, err := n.jobs(ctx)
	if err != nil {
		return "", err
	}
	is := func(j nzbJob) bool { return j.Mark == markPrefix+mark && strings.EqualFold(j.Category, category) }
	for _, j := range queue {
		if is(j) {
			return j.id(), nil
		}
	}
	for _, j := range history {
		if state, _ := n.ended(j); is(j) && (state == Completed || state == Blocked) {
			return j.id(), nil
		}
	}
	return "", nil
}

func (n *nzbget) add(ctx context.Context, r Release, category string, _ bool) (Added, error) {
	m := mark(r.Data)
	had, err := n.find(ctx, m, category)
	var e *Error
	if errors.As(err, &e) {
		e.before = true
	}
	if err != nil {
		return Added{}, err
	}
	if had != "" {
		return Added{ID: had, Existed: true}, nil
	}
	// FORCE, because it's Curator that keeps from downloading twice: else
	// NZBGet would set aside a release that failed before.
	var number int64
	no, err := n.rpc(ctx, "append", &number, fileName(jobName.Replace(r.Name), ".nzb"), base64.StdEncoding.EncodeToString(r.Data), category,
		0, false, false, markPrefix+m, 0, "FORCE", []any{})
	switch {
	case errors.As(err, &e) && e.Kind == LoginRefused:
		e.before = true
		return Added{}, e
	case errors.As(err, &e): // it may have the NZB all the same
		return n.look(ctx, m, category, e.Reason)
	case err != nil:
		return Added{}, err
	case no != nil && no.Code == 413:
		return Added{}, n.fail(Rejected, "the NZB is too large for %s", n.program())
	case no != nil:
		e := n.fail(Misconfigured, "%s didn't take the call: %s", n.program(), n.said(no.Message))
		e.before = true
		return Added{}, e
	case number <= 0:
		return Added{}, n.fail(Rejected, "%s refused the NZB without saying why; its log does. It may be broken or empty", n.program())
	}
	return Added{ID: nzbJob{Number: number, Mark: markPrefix + m}.id()}, nil
}

// look finds a job after the answer to its append was lost.
func (n *nzbget) look(ctx context.Context, mark, category, why string) (Added, error) {
	for range looks {
		id, err := n.find(ctx, mark, category)
		if id != "" {
			return Added{ID: id}, nil
		}
		if ctx.Err() != nil {
			return Added{}, ctx.Err()
		}
		if err != nil {
			break
		}
		if err := pause(ctx, n.settle); err != nil {
			return Added{}, err
		}
	}
	return Added{}, n.fail(Unclear, "%s may have the NZB, but its answer was lost (%s); look there before trying again", n.program(), why)
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (n *nzbget) items(ctx context.Context, ids []string) (map[string]Item, error) {
	out := map[string]Item{}
	if len(ids) == 0 {
		return out, nil
	}
	if !n.asked.Load() { // the two name their folders differently
		if _, err := n.version(ctx); err != nil {
			return nil, err
		}
	}
	var all struct{ DownloadPaused, PostPaused bool }
	if err := n.call(ctx, "status", &all); err != nil {
		return nil, err
	}
	queue, history, err := n.jobs(ctx)
	if err != nil {
		return nil, err
	}
	item := func(j nzbJob) Item {
		return Item{ID: j.id(), Name: clean(j.Name), Size: j.FileSizeHi<<32 + j.FileSizeLo}
	}
	for _, j := range queue {
		if !slices.Contains(ids, j.id()) {
			continue
		}
		it := item(j)
		it.Left = j.RemainingHi<<32 + j.RemainingLo
		it.State, it.Reason = n.queued(j, all.DownloadPaused, all.PostPaused)
		out[it.ID] = it
	}
	for _, j := range history {
		if !slices.Contains(ids, j.id()) {
			continue
		}
		it := item(j)
		if it.State, it.Reason = n.ended(j); it.State == "" {
			delete(out, it.ID)
			continue
		}
		if it.State == Completed {
			it.Path, it.Shared = j.folder(), n.shared(j, queue, history)
		}
		out[it.ID] = it
	}
	return out, nil
}

// shared reports whether another job has files in j's folder, or around it, or
// will: NZBGet names the folder after the job, whether or not there is one.
// Weaver adds a number.
func (n *nzbget) shared(j nzbJob, queue, history []nzbJob) bool {
	return slices.ContainsFunc(history, func(o nzbJob) bool { return o.Number != j.Number && overlap(o.folder(), j.folder()) }) ||
		slices.ContainsFunc(queue, func(o nzbJob) bool {
			return o.Number != j.Number && (overlap(o.folder(), j.folder()) || !n.weaver.Load() && strings.EqualFold(o.Name, j.Name))
		})
}

// overlap reports whether two folders of a client are one, or one is in the
// other. One that isn't known counts as elsewhere.
func overlap(a, b string) bool {
	p, err := parseRemote(a)
	q, err2 := parseRemote(b)
	if err != nil || err2 != nil || p.windows != q.windows {
		return false
	}
	_, in := p.under(q)
	_, around := q.under(p)
	return in || around
}

func (n *nzbget) queued(j nzbJob, paused, postPaused bool) (State, string) {
	waits := paused && j.MaxPriority < forced
	switch j.Status {
	case "PAUSED":
		return Paused, "paused in " + n.program()
	case "QUEUED", "DOWNLOADING", "FETCHING":
		if waits {
			return Paused, "all of " + n.program() + " is paused"
		}
		if j.Status == "QUEUED" {
			return Queued, ""
		}
		return Downloading, ""
	case "PP_QUEUED":
		if postPaused {
			return Paused, n.program() + " doesn't check or unpack anything at the moment; it's paused there"
		}
		return Processing, "waiting to be checked and unpacked"
	case "LOADING_PARS", "VERIFYING_SOURCES", "VERIFYING_REPAIRED":
		return Processing, "checking the files"
	case "REPAIRING":
		return Processing, "repairing the files"
	case "UNPACKING":
		return Processing, "unpacking"
	case "MOVING":
		return Processing, "moving the files"
	}
	return Processing, "finishing up"
}

// ended says how a job in the history ended; "" if it was removed there. Only
// what proves the release bad is Failed, because it's never taken again then.
func (n *nzbget) ended(j nzbJob) (State, string) {
	how, why, _ := strings.Cut(j.Status, "/")
	switch {
	case how == "SUCCESS", j.Status == "WARNING/SCRIPT": // the user's script failed, not the download
		return Completed, ""
	case how != "WARNING" && how != "FAILURE" && how != "DELETED":
		return Blocked, n.program() + " reports a state Curator doesn't know: " + clean(j.Status)
	case why == "PASSWORD" || j.UnpackStatus == "PASSWORD":
		return Failed, "the archive needs a password"
	case why == "SPACE" || j.UnpackStatus == "SPACE":
		return Blocked, "the disk was full when " + n.program() + " unpacked it; make room and have it unpacked again there"
	case why == "HEALTH":
		return Failed, "too much of it is missing on the news servers"
	}
	switch j.Status {
	case "FAILURE/FETCH":
		return Blocked, n.program() + " couldn't fetch the NZB; its log says why"
	case "FAILURE/MOVE":
		return Blocked, n.program() + " couldn't move the files to its folder for finished downloads; its log says why"
	case "WARNING/DAMAGED", "WARNING/REPAIRABLE":
		return Blocked, "the files are damaged, and " + n.program() + " is set not to repair them; have it repair them there"
	case "WARNING/SKIPPED":
		return Blocked, "checking or unpacking was skipped in " + n.program() + "; have it done there"
	case "FAILURE/PAR":
		return Failed, "the files are damaged beyond repair"
	case "FAILURE/UNPACK":
		return Failed, "the archive can't be unpacked"
	case "FAILURE/SCAN":
		return Failed, n.program() + " can't read the NZB"
	case "FAILURE/BAD":
		return Failed, "it was marked as bad in " + n.program()
	case "DELETED/DUPE", "DELETED/COPY":
		return Blocked, n.program() + " set it aside as a duplicate of another download; download it again there, or remove it"
	}
	if how == "DELETED" {
		return "", ""
	}
	return Blocked, n.program() + " says " + clean(j.Status) + "; look there"
}

// remove never uses HistoryDelete: with it Weaver deletes the files of a
// finished download, which NZBGet keeps. HistoryFinalDelete keeps them in
// both, but deletes what is left of a failed one.
func (n *nzbget) remove(ctx context.Context, id string, files bool) error {
	if number, mark, ok := strings.Cut(id, ":"); !ok || mark == "" || !oneID(id) || !digits(number) {
		return n.fail(Rejected, "%q isn't one download", clean(id))
	}
	told := ""
	for range looks {
		queue, history, err := n.jobs(ctx)
		if err != nil {
			return err
		}
		is := func(j nzbJob) bool { return j.id() == id }
		command, all := "", queue
		at := slices.IndexFunc(queue, is)
		if at >= 0 {
			command = "GroupFinalDelete"
			if !files {
				command = "GroupParkDelete"
			}
		} else if at = slices.IndexFunc(history, is); at >= 0 {
			command, all = "HistoryFinalDelete", history
		}
		if at < 0 {
			return nil
		}
		if command == "HistoryFinalDelete" && !files {
			state, _ := n.ended(all[at])
			if state == "" { // parked, or removed there
				return nil
			}
			// GOOD and MARK are the user's word for a job that may have failed.
			if state != Completed || slices.Contains([]string{"SUCCESS/GOOD", "SUCCESS/MARK"}, all[at].Status) {
				return n.fail(Rejected, "%s deletes the files of an unsuccessful download along with its entry; remove it there once you have them, or let Curator delete the files too", n.program())
			}
		}
		// Weaver says yes even to an ID it doesn't have, so only the lists
		// tell whether it worked. It can take a moment, and a job can finish
		// just before and be in the history then.
		if told != command {
			told = command
			var ok bool
			if err := n.call(ctx, "editqueue", &ok, command, "", []int64{all[at].Number}); err != nil {
				return err
			}
			continue
		}
		if err := pause(ctx, n.settle); err != nil {
			return err
		}
	}
	return n.fail(Unavailable, "%s still has the download after being told to remove it", n.program())
}

func digits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
