// Package bot keeps live bot instances and routes Telegram updates.
package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"

	tele "gopkg.in/telebot.v3"
)

// maxUpdateBody caps webhook payload size.
const maxUpdateBody = 1 << 20

// ErrUnknownPath is returned when no bot is registered under a webhook path.
var ErrUnknownPath = errors.New("no bot registered for webhook path")

// Processor handles decoded Telegram updates. *tele.Bot implements it;
// the narrow interface keeps Registry testable without real bots.
type Processor interface {
	ProcessUpdate(ctx context.Context, upd tele.Update) error
}

// Registry holds running bots and dispatches webhook updates by secret path.
// The master bot and every child bot live here, in one process.
type Registry struct {
	logger *slog.Logger

	mu   sync.RWMutex
	bots map[string]Processor
}

// NewRegistry creates an empty registry.
func NewRegistry(logger *slog.Logger) *Registry {
	return &Registry{
		logger: logger,
		bots:   make(map[string]Processor),
	}
}

// Register puts a bot under the webhook path derived from its token.
func (r *Registry) Register(botToken string, p Processor) {
	path := WebhookPath(botToken)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bots[path] = p
}

// Remove drops the bot registered under the token's webhook path.
func (r *Registry) Remove(botToken string) {
	path := WebhookPath(botToken)
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.bots, path)
}

// Len returns the number of registered bots.
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.bots)
}

// Dispatch reads a Telegram update from body and hands it to the bot
// registered under path. Returns ErrUnknownPath if path is not registered.
func (r *Registry) Dispatch(ctx context.Context, path string, body io.Reader) error {
	r.mu.RLock()
	p, ok := r.bots[path]
	r.mu.RUnlock()
	if !ok {
		return ErrUnknownPath
	}

	raw, err := io.ReadAll(io.LimitReader(body, maxUpdateBody))
	if err != nil {
		return fmt.Errorf("read update: %w", err)
	}
	var upd tele.Update
	if err := json.Unmarshal(raw, &upd); err != nil {
		return fmt.Errorf("unmarshal update: %w", err)
	}
	if err := p.ProcessUpdate(ctx, upd); err != nil {
		return fmt.Errorf("process update: %w", err)
	}
	return nil
}

// WebhookPath derives the secret webhook URL path from a bot token.
// The token never appears in the URL.
func WebhookPath(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])[:32]
}
