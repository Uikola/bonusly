package bot

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/tgx"
)

var managerKey = []byte("manager-test-key-32-bytes-long!!")

type fakeStore struct {
	tenants map[int64]gen.Tenant
}

func (s *fakeStore) ListRunningTenants(context.Context) ([]gen.Tenant, error) {
	var out []gen.Tenant
	for _, t := range s.tenants {
		if t.Status != "suspended" {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b gen.Tenant) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

func (s *fakeStore) GetTenant(_ context.Context, id int64) (gen.Tenant, error) {
	t, ok := s.tenants[id]
	if !ok {
		return gen.Tenant{}, pgx.ErrNoRows
	}
	return t, nil
}

func encryptedToken(t *testing.T, token string) []byte {
	t.Helper()
	c, err := tgx.NewCipher("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	enc, err := c.Encrypt([]byte(token))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	return enc
}

func encrypted(t *testing.T, tokens ...string) map[int64]gen.Tenant {
	t.Helper()
	out := make(map[int64]gen.Tenant, len(tokens))
	for i, token := range tokens {
		out[int64(i+1)] = gen.Tenant{
			ID:             int64(i + 1),
			Username:       "bot",
			Title:          "Venue",
			TokenEncrypted: encryptedToken(t, token),
			WebhookPath:    WebhookPath(token),
			Status:         "trial",
			TrialEndsAt:    pgtype.Timestamptz{Valid: true},
		}
	}
	return out
}

func setStatus(tenants map[int64]gen.Tenant, id int64, status string) {
	t := tenants[id]
	t.Status = status
	tenants[id] = t
}

// fakeFactory builds processors and records what it was asked for.
type fakeFactory struct {
	built []Runtime
	fail  map[string]error
}

func (f *fakeFactory) build(rt Runtime) (Processor, error) {
	if err, ok := f.fail[rt.Token]; ok {
		return nil, err
	}
	f.built = append(f.built, rt)
	return &fakeProcessor{}, nil
}

func newTestManager(t *testing.T, tenants map[int64]gen.Tenant) (*Manager, *Registry, *fakeFactory) {
	t.Helper()
	cipher, err := tgx.NewCipher("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := NewRegistry(logger, managerKey)
	factory := &fakeFactory{}
	m := NewManager(ManagerDeps{Registry: reg, Cipher: cipher, Logger: logger, Factory: factory.build}, &fakeStore{tenants: tenants})
	return m, reg, factory
}

func TestManagerLoad(t *testing.T) {
	tokens := []string{"111:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "222:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB", "333:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"}
	tenants := encrypted(t, tokens...)
	setStatus(tenants, 2, "suspended")

	m, reg, factory := newTestManager(t, tenants)
	if m.Loaded() {
		t.Fatal("Loaded() before Load must be false")
	}

	loaded, err := m.Load(context.Background())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded != 2 || m.Len() != 2 || reg.Len() != 2 {
		t.Fatalf("loaded = %d, Len = %d, registry = %d, want 2", loaded, m.Len(), reg.Len())
	}
	if !m.Loaded() {
		t.Fatal("Loaded() after Load must be true")
	}
	if len(factory.built) != 2 || factory.built[0].Token != tokens[0] || factory.built[0].Tenant.ID != 1 {
		t.Fatalf("factory built = %+v", factory.built)
	}
	if err := dispatchAs(reg, tokens[1]); !errors.Is(err, ErrUnknownPath) {
		t.Fatalf("suspended tenant must not be registered, got %v", err)
	}
	if err := dispatchAs(reg, tokens[2]); err != nil {
		t.Fatalf("third tenant must be registered: %v", err)
	}
}

func TestManagerLoadSurvivesFailures(t *testing.T) {
	tokens := []string{"111:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "222:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB", "333:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"}
	m, reg, factory := newTestManager(t, encrypted(t, tokens...))
	factory.fail = map[string]error{tokens[1]: errors.New("telegram: " + tokens[1] + " rejected")}

	loaded, err := m.Load(context.Background())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded != 2 || reg.Len() != 2 {
		t.Fatalf("loaded = %d, registry = %d, want 2", loaded, reg.Len())
	}
}

func TestManagerAttachDetach(t *testing.T) {
	token := "111:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	m, reg, _ := newTestManager(t, encrypted(t, token))

	if err := m.Detach(context.Background(), 1); err != nil {
		t.Fatalf("Detach() of an unattached tenant error = %v", err)
	}
	if err := m.Detach(context.Background(), 99); err == nil {
		t.Fatal("Detach() of an unknown tenant must fail")
	}

	if err := m.Attach(context.Background(), 1); err != nil {
		t.Fatalf("Attach() error = %v", err)
	}
	if err := m.Attach(context.Background(), 1); err != nil {
		t.Fatalf("second Attach() error = %v", err)
	}
	if m.Len() != 1 || reg.Len() != 1 {
		t.Fatalf("Len = %d, registry = %d, want 1", m.Len(), reg.Len())
	}
	if err := dispatchAs(reg, token); err != nil {
		t.Fatalf("attached bot must receive updates: %v", err)
	}

	if err := m.Detach(context.Background(), 1); err != nil {
		t.Fatalf("Detach() error = %v", err)
	}
	if m.Len() != 0 || reg.Len() != 0 {
		t.Fatalf("Len = %d, registry = %d, want 0", m.Len(), reg.Len())
	}
	if err := dispatchAs(reg, token); !errors.Is(err, ErrUnknownPath) {
		t.Fatalf("dispatch after Detach = %v, want ErrUnknownPath", err)
	}
}

func TestManagerAttachAnyStatus(t *testing.T) {
	// Load skips suspended tenants; Attach itself does not judge the status,
	// because billing attaches a tenant it has just reactivated.
	tenants := encrypted(t, "111:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	setStatus(tenants, 1, "suspended")
	m, reg, _ := newTestManager(t, tenants)

	if err := m.Attach(context.Background(), 1); err != nil {
		t.Fatalf("Attach() error = %v", err)
	}
	if reg.Len() != 1 {
		t.Fatalf("registry = %d, want 1", reg.Len())
	}
}

func TestRedact(t *testing.T) {
	token := "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	err := errors.New(`Post "https://api.telegram.org/bot` + token + `/getMe": dial tcp: refused`)

	got := Redact(err, token)
	if strings.Contains(got.Error(), token) {
		t.Fatalf("Redact() leaked the token: %v", got)
	}
	if !strings.Contains(got.Error(), "<token>") {
		t.Fatalf("Redact() = %q, want a placeholder", got)
	}
	if Redact(err, "other-token") != err {
		t.Fatal("an error without the token must be returned as is")
	}
	if Redact(nil, token) != nil {
		t.Fatal("Redact(nil) must stay nil")
	}
}

// dispatchAs posts an update to the bot's webhook path as Telegram would.
func dispatchAs(reg *Registry, token string) error {
	return reg.Dispatch(WebhookPath(token), WebhookSecret(managerKey, token), strings.NewReader(`{"update_id":1}`))
}
