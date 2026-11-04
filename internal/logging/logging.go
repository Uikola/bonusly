// Package logging builds the application slog.Logger.
package logging

import (
	"log/slog"
	"os"
	"strings"

	"github.com/Uikola/bonusly/internal/config"
)

// New returns a slog.Logger: text output locally, JSON in prod.
func New(env, level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{Level: lvl}
	var h slog.Handler = slog.NewTextHandler(os.Stdout, opts)
	if env == config.EnvProd {
		h = slog.NewJSONHandler(os.Stdout, opts)
	}
	return slog.New(h)
}
