package bot

import (
	"encoding/hex"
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

var testKey = []byte("unit-test-key")

func tokenN(i int) string { return "111:token-" + string(rune('A'+i)) }

func testSecret(token string) string { return WebhookSecret(testKey, token) }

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

func TestWebhookSecret(t *testing.T) {
	t.Run("deterministic 64 hex", func(t *testing.T) {
		s := WebhookSecret(testKey, "111:AAA")
		if s != WebhookSecret(testKey, "111:AAA") {
			t.Fatal("same token and key must produce the same secret")
		}
		if len(s) != 64 {
			t.Fatalf("secret length = %d, want 64", len(s))
		}
		if _, err := hex.DecodeString(s); err != nil {
			t.Fatalf("secret is not hex: %v", err)
		}
	})
	t.Run("distinct per token and key", func(t *testing.T) {
		if WebhookSecret(testKey, "111:AAA") == WebhookSecret(testKey, "222:BBB") {
			t.Fatal("different tokens must produce different secrets")
		}
		if WebhookSecret(testKey, "111:AAA") == WebhookSecret([]byte("other"), "111:AAA") {
			t.Fatal("different keys must produce different secrets")
		}
	})
}

func TestRegistryRegisterDispatchRemove(t *testing.T) {
	reg := NewRegistry(newTestLogger(), testKey)
	if reg.Len() != 0 {
		t.Fatalf("fresh registry Len = %d, want 0", reg.Len())
	}

	proc := &fakeProcessor{}
	reg.Register("111:AAA", proc)
	if reg.Len() != 1 {
		t.Fatalf("Len = %d, want 1", reg.Len())
	}

	if err := reg.Dispatch(WebhookPath("111:AAA"), testSecret("111:AAA"), strings.NewReader(`{"update_id":42}`)); err != nil {
		t.Fatalf("Dispatch() error: %v", err)
	}
	if proc.callCount() != 1 {
		t.Fatalf("processor calls = %d, want 1", proc.callCount())
	}

	reg.Remove("111:AAA")
	if reg.Len() != 0 {
		t.Fatalf("Len after Remove = %d, want 0", reg.Len())
	}
	err := reg.Dispatch(WebhookPath("111:AAA"), testSecret("111:AAA"), strings.NewReader(`{"update_id":42}`))
	if !errors.Is(err, ErrUnknownPath) {
		t.Fatalf("Dispatch() error = %v, want ErrUnknownPath", err)
	}
}

func TestRegistrySecret(t *testing.T) {
	newReg := func(t *testing.T) (*Registry, *fakeProcessor) {
		t.Helper()
		reg := NewRegistry(newTestLogger(), testKey)
		proc := &fakeProcessor{}
		reg.Register("111:AAA", proc)
		return reg, proc
	}
	path, body := WebhookPath("111:AAA"), strings.NewReader(`{"update_id":1}`)

	t.Run("uppercase hex accepted", func(t *testing.T) {
		reg, proc := newReg(t)
		err := reg.Dispatch(path, strings.ToUpper(testSecret("111:AAA")), body)
		if err != nil {
			t.Fatalf("Dispatch() error: %v", err)
		}
		if proc.callCount() != 1 {
			t.Fatalf("processor calls = %d, want 1", proc.callCount())
		}
	})
	t.Run("wrong secret rejected", func(t *testing.T) {
		reg, proc := newReg(t)
		err := reg.Dispatch(path, testSecret("222:BBB"), body)
		if !errors.Is(err, ErrBadSecret) {
			t.Fatalf("Dispatch() error = %v, want ErrBadSecret", err)
		}
		if proc.callCount() != 0 {
			t.Fatalf("processor calls = %d, want 0", proc.callCount())
		}
	})
	t.Run("empty and malformed secret rejected", func(t *testing.T) {
		reg, proc := newReg(t)
		for _, secret := range []string{"", "nothex", testSecret("111:AAA")[:32]} {
			if err := reg.Dispatch(path, secret, body); !errors.Is(err, ErrBadSecret) {
				t.Fatalf("Dispatch(secret=%q) error = %v, want ErrBadSecret", secret, err)
			}
		}
		if proc.callCount() != 0 {
			t.Fatalf("processor calls = %d, want 0", proc.callCount())
		}
	})
}

func TestRegistryDispatchUnknownPath(t *testing.T) {
	reg := NewRegistry(newTestLogger(), testKey)
	err := reg.Dispatch("no-such-path", "any", strings.NewReader(`{}`))
	if !errors.Is(err, ErrUnknownPath) {
		t.Fatalf("Dispatch() error = %v, want ErrUnknownPath", err)
	}
}

func TestRegistryDispatchBadJSON(t *testing.T) {
	reg := NewRegistry(newTestLogger(), testKey)
	reg.Register("111:AAA", &fakeProcessor{})
	err := reg.Dispatch(WebhookPath("111:AAA"), testSecret("111:AAA"), strings.NewReader(`not-json`))
	if err == nil || errors.Is(err, ErrUnknownPath) || errors.Is(err, ErrBadSecret) {
		t.Fatalf("Dispatch() error = %v, want unmarshal error", err)
	}
}

func TestRegistryConcurrentAccess(t *testing.T) {
	reg := NewRegistry(newTestLogger(), testKey)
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
			_ = reg.Dispatch(WebhookPath(tokenN(i)), testSecret(tokenN(i)), strings.NewReader(`{"update_id":1}`))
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
