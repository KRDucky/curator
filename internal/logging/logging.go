// Package logging writes Curator's log in a format that can change while it
// runs.
package logging

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
)

// Format is the format in force, "text" or "json". A nil Format is fixed to
// text.
type Format struct {
	json  atomic.Bool
	fixed bool
}

// New returns a logger and its format. With fixed the environment sets it.
func New(w io.Writer, format string, fixed bool) (*slog.Logger, *Format) {
	f := &Format{fixed: fixed}
	f.Set(format)
	w = &turns{w: w}
	return slog.New(handler{f, slog.NewTextHandler(w, nil), slog.NewJSONHandler(w, nil)}), f
}

// turns keeps records apart: each handler locks only its own writes.
type turns struct {
	mu sync.Mutex
	w  io.Writer
}

func (t *turns) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.w.Write(b)
}

// Valid reports whether there is such a format.
func Valid(format string) bool { return format == "text" || format == "json" }

// Set changes the format of every logger that came from New's.
func (f *Format) Set(format string) { f.json.Store(format == "json") }

func (f *Format) String() string {
	if f != nil && f.json.Load() {
		return "json"
	}
	return "text"
}

// Fixed reports whether the environment sets the format.
func (f *Format) Fixed() bool { return f == nil || f.fixed }

type handler struct {
	format     *Format
	text, json slog.Handler
}

func (h handler) now() slog.Handler {
	if h.format.json.Load() {
		return h.json
	}
	return h.text
}

func (h handler) Enabled(ctx context.Context, l slog.Level) bool { return h.now().Enabled(ctx, l) }

func (h handler) Handle(ctx context.Context, r slog.Record) error { return h.now().Handle(ctx, r) }

func (h handler) WithAttrs(a []slog.Attr) slog.Handler {
	return handler{h.format, h.text.WithAttrs(a), h.json.WithAttrs(a)}
}

func (h handler) WithGroup(name string) slog.Handler {
	return handler{h.format, h.text.WithGroup(name), h.json.WithGroup(name)}
}
