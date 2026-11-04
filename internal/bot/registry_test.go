package bot

import (
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	tele "gopkg.in/telebot.v3"
)

type fakeProcessor struct {
	mu    sync.Mutex
	calls []tele.Update
}

func (f *fakeProcessor) ProcessUpdate(upd tele.Update) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, upd)
}

func (f *fakeProcessor) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func newTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func tokenN(i int) string { return "111:token-" + string(rune('A'+i)) }

func TestWebhookPath(t *testing.T) {
	t.Run("deterministic", func(t *testing.T) {
		if WebhookPath("111:AAA") != WebhookPath("111:AAA") {
			t.Fatal("same token must produce the same path")
		}
	})
	t.Run("distinct tokens", func(t *testing.T) {
		if WebhookPath("111:AAA") == WebhookPath("222:BBB") {
			t.Fatal("different tokens must produce different paths")
		}
	})
	t.Run("length and alphabet", func(t *testing.T) {
		p := WebhookPath("111:AAA")
		if len(p) != 32 {
			t.Fatalf("path length = %d, want 32", len(p))
		}
		if strings.ToLower(p) != p {
			t.Fatal("path must be lowercase hex")
		}
	})
	t.Run("token not recoverable", func(t *testing.T) {
		if strings.Contains(WebhookPath("super-secret-token"), "super-secret-token") {
			t.Fatal("path must not contain the token")
		}
	})
}

func TestRegistryRegisterDispatchRemove(t *testing.T) {
	reg := NewRegistry(newTestLogger())
	if reg.Len() != 0 {
		t.Fatalf("fresh registry Len = %d, want 0", reg.Len())
	}

	proc := &fakeProcessor{}
	reg.Register("111:AAA", proc)
	if reg.Len() != 1 {
		t.Fatalf("Len = %d, want 1", reg.Len())
	}

	if err := reg.Dispatch(WebhookPath("111:AAA"), strings.NewReader(`{"update_id":42}`)); err != nil {
		t.Fatalf("Dispatch() error: %v", err)
	}
	if proc.callCount() != 1 {
		t.Fatalf("processor calls = %d, want 1", proc.callCount())
	}

	reg.Remove("111:AAA")
	if reg.Len() != 0 {
		t.Fatalf("Len after Remove = %d, want 0", reg.Len())
	}
	err := reg.Dispatch(WebhookPath("111:AAA"), strings.NewReader(`{"update_id":42}`))
	if !errors.Is(err, ErrUnknownPath) {
		t.Fatalf("Dispatch() error = %v, want ErrUnknownPath", err)
	}
}

func TestRegistryDispatchUnknownPath(t *testing.T) {
	reg := NewRegistry(newTestLogger())
	err := reg.Dispatch("no-such-path", strings.NewReader(`{}`))
	if !errors.Is(err, ErrUnknownPath) {
		t.Fatalf("Dispatch() error = %v, want ErrUnknownPath", err)
	}
}

func TestRegistryDispatchBadJSON(t *testing.T) {
	reg := NewRegistry(newTestLogger())
	reg.Register("111:AAA", &fakeProcessor{})
	err := reg.Dispatch(WebhookPath("111:AAA"), strings.NewReader(`not-json`))
	if err == nil || errors.Is(err, ErrUnknownPath) {
		t.Fatalf("Dispatch() error = %v, want unmarshal error", err)
	}
}

func TestRegistryConcurrentAccess(t *testing.T) {
	reg := NewRegistry(newTestLogger())
	procs := make([]*fakeProcessor, 8)
	for i := range procs {
		procs[i] = &fakeProcessor{}
		reg.Register(tokenN(i), procs[i])
	}

	var wg sync.WaitGroup
	for i := range procs {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_ = reg.Dispatch(WebhookPath(tokenN(i)), strings.NewReader(`{"update_id":1}`))
		}(i)
		go func(i int) {
			defer wg.Done()
			_ = reg.Len()
		}(i)
	}
	wg.Wait()

	// Dispatch is asynchronous by contract (telebot spawns handler goroutines),
	// but the fake processor records synchronously.
	for i, p := range procs {
		if p.callCount() != 1 {
			t.Fatalf("processor %d calls = %d, want 1", i, p.callCount())
		}
	}
}
