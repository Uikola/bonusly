package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/web"
)

func newWebHandler(t *testing.T) http.Handler {
	t.Helper()
	fsys := fstest.MapFS{
		"legal/offer.html": {Data: []byte("<h1>offer</h1>")},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Opts{Logger: logger, Registry: bot.NewRegistry(logger, testKey), Web: http.FS(fsys)})
}

func TestWebRoutes(t *testing.T) {
	h := newWebHandler(t)
	slug := strings.Repeat("a", 32)

	cases := []struct {
		path, body, contentType string
	}{
		{"/legal/offer", "offer", "text/html"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.body) {
			t.Errorf("GET %s = %d %q, want 200 with %q", tc.path, rec.Code, rec.Body.String(), tc.body)
			continue
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tc.contentType) {
			t.Errorf("GET %s Content-Type = %q, want %q", tc.path, ct, tc.contentType)
		}
	}

	for _, path := range []string{"/legal/unknown", "/legal/Offer", "/app/" + slug + "/scanner/", "/app/assets/app.css"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
}

func TestWebDisabled(t *testing.T) {
	h, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app/assets/app.css", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("without Web FS GET /app/assets/app.css = %d, want 404", rec.Code)
	}
}

// TestEmbeddedLegal makes sure the real legal pages are embedded and served.
func TestEmbeddedLegal(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(Opts{Logger: logger, Registry: bot.NewRegistry(logger, testKey), Web: http.FS(web.FS)})

	for path, want := range map[string]string{
		"/legal/offer":   "оферта",
		"/legal/privacy": "персональн",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || !strings.Contains(strings.ToLower(rec.Body.String()), want) {
			t.Errorf("GET %s = %d, want 200 containing %q", path, rec.Code, want)
		}
	}
}
