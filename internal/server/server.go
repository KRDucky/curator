// Package server is Curator's HTTP front: the router, middleware and the
// handlers that parse requests and render responses. Rules live in the domain
// packages; handlers here only translate.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/health"
)

// ShutdownTimeout is how long Run waits for in-flight requests to finish
// after its context ends before closing their connections.
const ShutdownTimeout = 10 * time.Second

// HealthChecker is what the health endpoint needs.
type HealthChecker interface {
	Check(ctx context.Context) health.Report
}

// Deps are the parts of Curator the handlers call.
type Deps struct {
	App    *Application
	Log    *slog.Logger
	Health HealthChecker
	UI     http.Handler // the embedded web UI; nil serves no UI
}

// Handler returns the full handler chain: routes wrapped in middleware.
func Handler(d Deps) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/health", healthHandler(d.Health))
	if d.App != nil {
		d.App.routes(mux, d.Log)
	}
	mux.Handle("GET /", uiHandler(d.UI))
	return securityHeaders(recoverer(d.Log, mux))
}

// Run serves h on ln until ctx ends, then stops accepting connections and
// waits up to ShutdownTimeout for in-flight requests. It returns nil after a
// clean shutdown and closes ln in every case.
func Run(ctx context.Context, ln net.Listener, h http.Handler, log *slog.Logger) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout: server-sent events (/api/events) stream for as long
		// as a page is open. Handlers that need a deadline set their own.
		ErrorLog:    slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		BaseContext: func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	log.Info("listening", "addr", ln.Addr().String())

	select {
	case err := <-errc: // Serve failed before shutdown was asked for
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ShutdownTimeout)
	defer cancel()
	err := srv.Shutdown(sctx)
	if errors.Is(err, context.DeadlineExceeded) {
		log.Warn("requests still running at shutdown timeout; closing them", "timeout", ShutdownTimeout)
		err = srv.Close()
	}
	if serr := <-errc; !errors.Is(serr, http.ErrServerClosed) && err == nil {
		err = serr
	}
	if err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}
	log.Info("http server stopped")
	return nil
}

// healthHandler answers 200 when every check passes and 503 naming the
// failing checks otherwise. It is unauthenticated so the container
// HEALTHCHECK and reverse proxies can call it.
func healthHandler(c HealthChecker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep := c.Check(r.Context())
		code := http.StatusOK
		if rep.Status != health.OK {
			code = http.StatusServiceUnavailable
		}
		writeJSON(w, code, rep)
	})
}

// uiHandler serves the web UI, but answers unknown /api/ paths with a JSON
// 404 so API clients never receive an HTML page.
func uiHandler(ui http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ui == nil || r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such endpoint: " + r.URL.Path})
			return
		}
		ui.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		http.Error(w, `{"error":"could not encode the response"}`, http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write(append(body, '\n'))
}

// securityHeaders sets the headers every response carries (DESIGN.md,
// Security baseline). The UI handler replaces the CSP with its fuller one.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// recoverer turns a handler panic into a logged 500 instead of a dropped
// connection. http.ErrAbortHandler is re-panicked: it is the deliberate abort.
func recoverer(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			p := recover()
			if p == nil {
				return
			}
			if p == http.ErrAbortHandler {
				panic(p)
			}
			log.Error("handler panicked", "method", r.Method, "path", r.URL.Path, "panic", p, "stack", string(debug.Stack()))
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error; see the Curator log"})
		}()
		next.ServeHTTP(w, r)
	})
}
