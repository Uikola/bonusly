// Package server assembles the HTTP surface: health probes,
// Telegram webhook routing and (later) the Mini App REST API.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Uikola/bonusly/internal/bot"
)

// Opts wires server dependencies.
type Opts struct {
	Logger   *slog.Logger
	Registry *bot.Registry
	Pool     *pgxpool.Pool
}

// New builds the root http.Handler.
func New(o Opts) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(o.requestLogger)
	r.Use(middleware.Recoverer)

	r.Get("/healthz", o.healthz)
	r.Get("/readyz", o.readyz)
	r.Post("/webhook/{path}", o.webhook)

	return r
}

func (o Opts) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz reports readiness: the database must answer a ping.
func (o Opts) readyz(w http.ResponseWriter, req *http.Request) {
	if o.Pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "database not configured"})
		return
	}

	ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
	defer cancel()

	if err := o.Pool.Ping(ctx); err != nil {
		o.Logger.Error("readiness check failed", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// webhook dispatches a Telegram update to the bot registered under {path}.
// It always responds 200: Telegram retries non-2xx aggressively, and
// handler errors are already logged inside bot handlers.
func (o Opts) webhook(w http.ResponseWriter, req *http.Request) {
	path := chi.URLParam(req, "path")

	ctx, cancel := context.WithTimeout(req.Context(), 10*time.Second)
	defer cancel()

	switch err := o.Registry.Dispatch(ctx, path, req.Body); {
	case err == nil:
	case errors.Is(err, bot.ErrUnknownPath):
		o.Logger.Warn("webhook for unknown bot", "path", path)
	default:
		o.Logger.Error("handle webhook update", "path", path, "err", err)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (o Opts) requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ww := middleware.NewWrapResponseWriter(w, req.ProtoMajor)
		start := time.Now()
		defer func() {
			o.Logger.Info("http request",
				"method", req.Method,
				"path", req.URL.Path,
				"status", ww.Status(),
				"bytes", ww.BytesWritten(),
				"duration", time.Since(start).String(),
			)
		}()
		next.ServeHTTP(ww, req)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		return
	}
}
