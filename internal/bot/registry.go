// Package bot keeps live bot instances and routes Telegram updates.
package bot

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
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

// SecretHeader is the header Telegram signs every webhook delivery with.
const SecretHeader = "X-Telegram-Bot-Api-Secret-Token"

var (
	// ErrUnknownPath is returned when no bot is registered under a webhook path.
	ErrUnknownPath = errors.New("no bot registered for webhook path")
	// ErrBadSecret is returned when the webhook secret header does not match.
	ErrBadSecret = errors.New("webhook secret mismatch")
)

// Processor handles decoded Telegram updates. *tele.Bot implements it;
// the narrow interface keeps Registry testable without real bots.
// Handlers run asynchronously inside telebot; their errors surface
// through telebot Settings.OnError.
type Processor interface {
	ProcessUpdate(upd tele.Update)
}

// Registry holds running bots and dispatches webhook updates by secret path.
// The master bot and every child bot live here, in one process.
type Registry struct {
	logger *slog.Logger
	key    []byte

	mu   sync.RWMutex
	bots map[string]botEntry
}

type botEntry struct {
	processor Processor
	secret    []byte
}

// NewRegistry creates an empty registry. key derives the per-bot webhook
// secrets (see WebhookSecret); the registry keeps its own copy.
func NewRegistry(logger *slog.Logger, key []byte) *Registry {
	return &Registry{
		logger: logger,
		key:    bytes.Clone(key),
		bots:   make(map[string]botEntry),
	}
}

// Register puts a bot under the webhook path derived from its token.
func (r *Registry) Register(botToken string, p Processor) {
	path := WebhookPath(botToken)
	secret, _ := hex.DecodeString(WebhookSecret(r.key, botToken))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bots[path] = botEntry{processor: p, secret: secret}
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
// registered under path. The secret is the SecretHeader value; a mismatch
// yields ErrBadSecret and the body is not read. ErrUnknownPath is returned
// for a path without a bot.
func (r *Registry) Dispatch(path, secret string, body io.Reader) error {
	r.mu.RLock()
	e, ok := r.bots[path]
	r.mu.RUnlock()
	if !ok {
		return ErrUnknownPath
	}
	if !e.secretMatches(secret) {
		return ErrBadSecret
	}

	raw, err := io.ReadAll(io.LimitReader(body, maxUpdateBody))
	if err != nil {
		return fmt.Errorf("read update: %w", err)
	}
	var upd tele.Update
	if err := json.Unmarshal(raw, &upd); err != nil {
		return fmt.Errorf("unmarshal update: %w", err)
	}
	e.processor.ProcessUpdate(upd)
	return nil
}

// secretMatches compares the hex-encoded header against the stored secret
// in constant time. Hex digits are case-insensitive.
func (e botEntry) secretMatches(header string) bool {
	got, err := hex.DecodeString(header)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, e.secret) == 1
}

// WebhookPath derives the secret webhook URL path from a bot token.
// The token never appears in the URL.
func WebhookPath(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])[:32]
}

// WebhookSecret derives the Telegram setWebhook secret_token for a bot:
// HMAC-SHA256 over the token keyed with the platform encryption key.
// It is deterministic, so it survives restarts without being stored,
// and distinct per bot.
func WebhookSecret(key []byte, token string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("webhook:" + token))
	return hex.EncodeToString(m.Sum(nil))
}
