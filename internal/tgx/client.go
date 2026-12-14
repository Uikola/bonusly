package tgx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// DefaultAPIBase is the public Telegram Bot API endpoint.
const DefaultAPIBase = "https://api.telegram.org"

// maxResponseBytes caps API response bodies.
const maxResponseBytes = 1 << 20

// Client performs Telegram Bot API calls on behalf of bot tokens.
// Tokens are passed per call and never logged.
type Client struct {
	http *http.Client
	base string
}

// NewClient wraps an HTTP client built by NewHTTPClient. An empty base
// selects DefaultAPIBase; otherwise it must be a Bot API server root
// without a trailing slash.
func NewClient(hc *http.Client, base string) *Client {
	if base == "" {
		base = DefaultAPIBase
	}
	return &Client{http: hc, base: base}
}

// User describes a Telegram user or bot as returned by getMe.
type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
}

// SetWebhookParams carries fields for setWebhook.
type SetWebhookParams struct {
	URL            string   `json:"url"`
	AllowedUpdates []string `json:"allowed_updates,omitempty"`
	// SecretToken is echoed back by Telegram in every webhook call
	// (X-Telegram-Bot-Api-Secret-Token). A-Z, a-z, 0-9, _ and - only.
	SecretToken string `json:"secret_token,omitempty"`
	// DropPendingUpdates discards updates received before the webhook was set.
	DropPendingUpdates bool `json:"drop_pending_updates,omitempty"`
}

// BotCommand is an entry of the bot's command menu (setMyCommands).
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// GetUpdatesParams carries fields for getUpdates.
// Offset 0 returns all pending updates; Offset -1 only the latest one.
type GetUpdatesParams struct {
	Offset  int64 `json:"offset,omitempty"`
	Limit   int   `json:"limit,omitempty"`
	Timeout int   `json:"timeout,omitempty"`
}

// API is the provisioning subset of the Telegram Bot API. *Client
// satisfies it; services take the interface so tests can substitute fakes.
type API interface {
	GetMe(ctx context.Context, token string) (*User, error)
	SetWebhook(ctx context.Context, token string, p SetWebhookParams) error
	DeleteWebhook(ctx context.Context, token string) error
}

// WebhookInfo describes the current webhook state as returned by getWebhookInfo.
type WebhookInfo struct {
	URL                  string `json:"url"`
	PendingUpdateCount   int    `json:"pending_update_count"`
	IP                   string `json:"ip_address"`
	LastErrorDate        int64  `json:"last_error_date"`
	LastErrorMessage     string `json:"last_error_message"`
	HasCustomCertificate bool   `json:"has_custom_certificate"`
}

// APIError is a non-ok Telegram Bot API response.
type APIError struct {
	Method      string
	Code        int
	Description string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram api %s: http %d: %s", e.Method, e.Code, e.Description)
}

type envelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
	ErrorCode   int             `json:"error_code"`
}

// GetMe validates a bot token and returns basic bot info.
func (c *Client) GetMe(ctx context.Context, token string) (*User, error) {
	var u User
	if err := c.call(ctx, token, "getMe", struct{}{}, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// SetWebhook registers the webhook URL for a bot.
func (c *Client) SetWebhook(ctx context.Context, token string, p SetWebhookParams) error {
	return c.call(ctx, token, "setWebhook", p, nil)
}

// DeleteWebhook removes the webhook for a bot.
func (c *Client) DeleteWebhook(ctx context.Context, token string) error {
	return c.call(ctx, token, "deleteWebhook", struct{}{}, nil)
}

// SetMyCommands replaces the bot's command menu.
func (c *Client) SetMyCommands(ctx context.Context, token string, commands []BotCommand) error {
	if len(commands) == 0 {
		return nil
	}
	return c.call(ctx, token, "setMyCommands", map[string][]BotCommand{"commands": commands}, nil)
}

// BotID returns the numeric bot id encoded in a BotFather token:
// the digits before the colon.
func BotID(token string) (int64, error) {
	id, _, ok := strings.Cut(token, ":")
	if !ok {
		return 0, errors.New("token has no bot id")
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("token has an invalid bot id")
	}
	return n, nil
}

// GetWebhookInfo returns the current webhook state for a bot.
func (c *Client) GetWebhookInfo(ctx context.Context, token string) (*WebhookInfo, error) {
	var w WebhookInfo
	if err := c.call(ctx, token, "getWebhookInfo", struct{}{}, &w); err != nil {
		return nil, err
	}
	return &w, nil
}

// GetUpdates fetches pending updates as raw JSON (long polling when
// Timeout > 0). It fails with APIError code 409 while a webhook is set.
func (c *Client) GetUpdates(ctx context.Context, token string, p GetUpdatesParams) ([]json.RawMessage, error) {
	var raw []json.RawMessage
	if err := c.call(ctx, token, "getUpdates", p, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (c *Client) call(ctx context.Context, token, method string, params, out any) error {
	var body []byte
	if params != nil {
		var err error
		if body, err = json.Marshal(params); err != nil {
			return fmt.Errorf("marshal params: %w", err)
		}
	}

	endpoint := fmt.Sprintf("%s/bot%s/%s", c.base, token, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		// *url.Error embeds the request URL, which carries the bot token:
		// keep only the underlying failure.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("decode response (http %d): %w", resp.StatusCode, err)
	}
	if !env.OK {
		return &APIError{Method: method, Code: env.ErrorCode, Description: env.Description}
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("decode result: %w", err)
		}
	}
	return nil
}
