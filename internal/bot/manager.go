package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/tgx"
)

// Runtime is a decrypted tenant handed to a Factory: the row plus the
// bot token in clear, never to be logged.
type Runtime struct {
	Tenant gen.Tenant
	Token  string
}

// ManagerDeps wires the manager. The manager itself never imports a child
// bot implementation: Factory builds one, which keeps it testable.
type ManagerDeps struct {
	Registry *Registry
	Cipher   *tgx.Cipher
	Logger   *slog.Logger
	// Factory builds the processor for a decrypted tenant.
	Factory func(Runtime) (Processor, error)
}

// tenantStore is the persistence the manager needs; *gen.Queries satisfies it.
type tenantStore interface {
	ListRunningTenants(ctx context.Context) ([]gen.Tenant, error)
	GetTenant(ctx context.Context, id int64) (gen.Tenant, error)
}

// Manager keeps the child bots of every running tenant alive: it loads
// them at startup, attaches a freshly created one and detaches suspended
// ones. One failing bot never stops the others.
type Manager struct {
	deps  ManagerDeps
	store tenantStore
	mu    sync.RWMutex
	// tokens maps tenant id to its bot token, for registry removal.
	tokens map[int64]string
	loaded bool
}

// NewManager builds a manager over the store.
func NewManager(d ManagerDeps, store tenantStore) *Manager {
	return &Manager{deps: d, store: store, tokens: make(map[int64]string)}
}

// Load attaches every tenant in status trial or active and reports how
// many of them came up. Failures are logged per tenant.
func (m *Manager) Load(ctx context.Context) (int, error) {
	tenants, err := m.store.ListRunningTenants(ctx)
	if err != nil {
		return 0, fmt.Errorf("list running tenants: %w", err)
	}
	loaded := 0
	for _, t := range tenants {
		if err := m.Attach(ctx, t.ID); err != nil {
			m.deps.Logger.Error("load child bot", "tenant_id", t.ID, "err", err)
			continue
		}
		loaded++
	}
	m.mu.Lock()
	m.loaded = true
	m.mu.Unlock()
	return loaded, nil
}

// Loaded reports whether the initial Load has completed.
func (m *Manager) Loaded() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.loaded
}

// Attach builds the child bot of a tenant and registers it for webhooks.
// The caller decides whether a tenant should run: Load only loads running
// tenants, billing attaches a tenant it has just reactivated.
func (m *Manager) Attach(ctx context.Context, tenantID int64) error {
	tenant, err := m.store.GetTenant(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("get tenant: %w", err)
	}
	token, err := m.token(tenant)
	if err != nil {
		return err
	}
	p, err := m.deps.Factory(Runtime{Tenant: tenant, Token: token})
	if err != nil {
		return fmt.Errorf("build child bot: %w", Redact(err, token))
	}

	m.deps.Registry.Register(token, p)
	m.mu.Lock()
	m.tokens[tenantID] = token
	m.mu.Unlock()
	return nil
}

// Detach stops routing updates to the child bot of a tenant.
func (m *Manager) Detach(ctx context.Context, tenantID int64) error {
	m.mu.RLock()
	token, ok := m.tokens[tenantID]
	m.mu.RUnlock()

	if !ok {
		tenant, err := m.store.GetTenant(ctx, tenantID)
		if err != nil {
			return fmt.Errorf("get tenant: %w", err)
		}
		if token, err = m.token(tenant); err != nil {
			return err
		}
	}
	m.deps.Registry.Remove(token)

	m.mu.Lock()
	delete(m.tokens, tenantID)
	m.mu.Unlock()
	return nil
}

// Len returns the number of attached child bots.
func (m *Manager) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.tokens)
}

func (m *Manager) token(t gen.Tenant) (string, error) {
	plain, err := m.deps.Cipher.Decrypt(t.TokenEncrypted)
	if err != nil {
		return "", fmt.Errorf("decrypt token (tenant %d): %w", t.ID, err)
	}
	return string(plain), nil
}

// Redact strips a bot token out of an error so the error can be logged.
func Redact(err error, token string) error {
	if err == nil || token == "" || !strings.Contains(err.Error(), token) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), token, "<token>"))
}
