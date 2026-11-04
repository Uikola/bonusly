package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	tele "gopkg.in/telebot.v3"

	"github.com/Uikola/bonusly/internal/bot"
)

type fakeProcessor struct {
	mu    sync.Mutex
	calls int
}

func (f *fakeProcessor) ProcessUpdate(_ context.Context, _ tele.Update) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return nil
}

func (f *fakeProcessor) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newTestHandler(t *testing.T) (http.Handler, *bot.Registry) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := bot.NewRegistry(logger)
	return New(Opts{Logger: logger, Registry: reg, Pool: nil}), reg
}

func TestHealthz(t *testing.T) {
	h, _ := newTestHandler(t)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("body = %q, want it to contain ok", rec.Body.String())
	}
}

func TestReadyzWithoutPool(t *testing.T) {
	h, _ := newTestHandler(t)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestWebhook(t *testing.T) {
	t.Run("routes update to registered bot", func(t *testing.T) {
		h, reg := newTestHandler(t)
		proc := &fakeProcessor{}
		reg.Register("111:AAA", proc)

		path := bot.WebhookPath("111:AAA")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhook/"+path, strings.NewReader(`{"update_id":1}`)))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if proc.callCount() != 1 {
			t.Fatalf("processor calls = %d, want 1", proc.callCount())
		}
	})

	t.Run("unknown path still returns 200", func(t *testing.T) {
		h, _ := newTestHandler(t)

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhook/unknown", strings.NewReader(`{}`)))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
	})

	t.Run("malformed body still returns 200", func(t *testing.T) {
		h, reg := newTestHandler(t)
		reg.Register("111:BBB", &fakeProcessor{})

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhook/"+bot.WebhookPath("111:BBB"), strings.NewReader(`not-json`)))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
	})
}
