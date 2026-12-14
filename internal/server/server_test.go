package server

import (
	"errors"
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

func (f *fakeProcessor) ProcessUpdate(_ tele.Update) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
}

func (f *fakeProcessor) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

var testKey = []byte("unit-test-key")

func newTestHandler(t *testing.T) (http.Handler, *bot.Registry) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := bot.NewRegistry(logger, testKey)
	return New(Opts{Logger: logger, Registry: reg, Pool: nil}), reg
}

// webhookRequest builds a webhook POST signed with the bot's secret.
func webhookRequest(token string, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/webhook/"+bot.WebhookPath(token), strings.NewReader(body))
	req.Header.Set(bot.SecretHeader, bot.WebhookSecret(testKey, token))
	return req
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

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, webhookRequest("111:AAA", `{"update_id":1}`))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if proc.callCount() != 1 {
			t.Fatalf("processor calls = %d, want 1", proc.callCount())
		}
	})

	t.Run("unsigned update is dropped, still 200", func(t *testing.T) {
		h, reg := newTestHandler(t)
		proc := &fakeProcessor{}
		reg.Register("111:CCC", proc)

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhook/"+bot.WebhookPath("111:CCC"), strings.NewReader(`{"update_id":1}`)))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if proc.callCount() != 0 {
			t.Fatalf("processor calls = %d, want 0", proc.callCount())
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
		h.ServeHTTP(rec, webhookRequest("111:BBB", `not-json`))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
	})
}

func TestReadyzExtraCheck(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(Opts{
		Logger:   logger,
		Registry: bot.NewRegistry(logger, testKey),
		Ready:    []func() error{func() error { return errors.New("child bots not loaded") }},
	})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "child bots not loaded") {
		t.Fatalf("readyz = %d %q, want 503 naming the failing check", rec.Code, rec.Body.String())
	}
}
