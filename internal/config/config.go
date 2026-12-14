// Package config loads application configuration from environment variables.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Runtime environment names.
const (
	EnvLocal = "local"
	EnvProd  = "prod"
)

// Config holds all application settings sourced from the environment.
type Config struct {
	// Addr is the HTTP listen address (HTTP_ADDR, default ":8080").
	Addr string

	// Env selects runtime behaviour, "local" or "prod" (ENV).
	Env string

	// LogLevel is a slog level name: debug, info, warn, error (LOG_LEVEL).
	LogLevel string

	// DatabaseURL is the PostgreSQL connection string (DATABASE_URL, required).
	DatabaseURL string

	// MasterBotToken is the platform master bot token (MASTER_BOT_TOKEN, required).
	MasterBotToken string

	// WebhookBaseURL is the public base URL Telegram calls webhooks on,
	// without a path, e.g. "https://bonusly.example.com" (WEBHOOK_BASE_URL, required).
	WebhookBaseURL string

	// TokenEncKey is a hex-encoded 32-byte AES key used to encrypt
	// child bot tokens at rest (TOKEN_ENC_KEY, required).
	TokenEncKey string

	// TGProxy is an optional SOCKS5 proxy URL for Telegram API calls (TG_PROXY).
	TGProxy string

	// TGAPIURL overrides the Telegram Bot API base URL (TG_API_URL, optional):
	// a self-hosted Bot API server, or a test double.
	TGAPIURL string

	// TrialDays is the child bot trial period in days (TRIAL_DAYS, default 14).
	TrialDays time.Duration

	// PlatformAdminTgID is the Telegram id of the platform operator: the
	// recipient of payment claims and the only account allowed to run the
	// operator commands (PLATFORM_ADMIN_TG_ID, optional).
	PlatformAdminTgID int64

	// BillingInterval is the pause between subscription checks
	// (BILLING_INTERVAL, default 1h).
	BillingInterval time.Duration

	// PaymentDetails tells owners how to pay; shown by /pay (PAYMENT_DETAILS).
	PaymentDetails string

	// DataDir stores uploaded reward photos (DATA_DIR, default "./data").
	DataDir string

	// InitDataMaxAge is how long a signed Mini App session is accepted
	// (INITDATA_MAX_AGE, default 24h).
	InitDataMaxAge time.Duration
}

// DefaultPaymentDetails is used until PAYMENT_DETAILS is configured.
const DefaultPaymentDetails = "Реквизиты для оплаты пока не настроены — напиши платформе."

// Load reads the environment and validates the result.
func Load() (Config, error) {
	c := Config{
		Addr:           envDefault("HTTP_ADDR", ":8080"),
		Env:            envDefault("ENV", EnvLocal),
		LogLevel:       envDefault("LOG_LEVEL", "info"),
		DatabaseURL:    strings.TrimSpace(os.Getenv("DATABASE_URL")),
		MasterBotToken: strings.TrimSpace(os.Getenv("MASTER_BOT_TOKEN")),
		WebhookBaseURL: strings.TrimSpace(os.Getenv("WEBHOOK_BASE_URL")),
		TokenEncKey:    strings.TrimSpace(os.Getenv("TOKEN_ENC_KEY")),
		TGProxy:        strings.TrimSpace(os.Getenv("TG_PROXY")),
		TGAPIURL:       strings.TrimSpace(os.Getenv("TG_API_URL")),
	}

	if c.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}
	if c.MasterBotToken == "" {
		return Config{}, fmt.Errorf("MASTER_BOT_TOKEN is required")
	}
	if c.WebhookBaseURL == "" {
		return Config{}, fmt.Errorf("WEBHOOK_BASE_URL is required")
	}
	u, err := url.Parse(c.WebhookBaseURL)
	switch {
	case err != nil, u.Host == "", u.Scheme != "http" && u.Scheme != "https":
		return Config{}, fmt.Errorf("WEBHOOK_BASE_URL must be an absolute http(s) URL, got %q", c.WebhookBaseURL)
	case u.Path != "" && u.Path != "/":
		return Config{}, fmt.Errorf("WEBHOOK_BASE_URL must not include a path, got %q", c.WebhookBaseURL)
	}
	c.WebhookBaseURL = strings.TrimRight(c.WebhookBaseURL, "/")

	if key, err := hex.DecodeString(c.TokenEncKey); err != nil || len(key) != 32 {
		return Config{}, fmt.Errorf("TOKEN_ENC_KEY must be 64 hex chars (32 bytes), run `make key` to generate")
	}
	if c.TGProxy != "" {
		pu, err := url.Parse(c.TGProxy)
		if err != nil || pu.Host == "" || (pu.Scheme != "socks5" && pu.Scheme != "socks5h") {
			return Config{}, fmt.Errorf("TG_PROXY must be a socks5 URL, got %q", c.TGProxy)
		}
	}
	if c.Env != EnvLocal && c.Env != EnvProd {
		return Config{}, fmt.Errorf("ENV must be %q or %q, got %q", EnvLocal, EnvProd, c.Env)
	}

	if c.TGAPIURL != "" {
		u, err := url.Parse(c.TGAPIURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return Config{}, fmt.Errorf("TG_API_URL must be an absolute http(s) URL, got %q", c.TGAPIURL)
		}
		c.TGAPIURL = strings.TrimRight(c.TGAPIURL, "/")
	}

	days, err := strconv.Atoi(envDefault("TRIAL_DAYS", "14"))
	if err != nil || days <= 0 {
		return Config{}, fmt.Errorf("TRIAL_DAYS must be a positive integer, got %q", os.Getenv("TRIAL_DAYS"))
	}
	c.TrialDays = time.Duration(days) * 24 * time.Hour

	if raw := strings.TrimSpace(os.Getenv("PLATFORM_ADMIN_TG_ID")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return Config{}, fmt.Errorf("PLATFORM_ADMIN_TG_ID must be a positive integer, got %q", raw)
		}
		c.PlatformAdminTgID = id
	}

	interval, err := time.ParseDuration(envDefault("BILLING_INTERVAL", "1h"))
	if err != nil || interval <= 0 {
		return Config{}, fmt.Errorf("BILLING_INTERVAL must be a positive duration like 1h or 10s, got %q", os.Getenv("BILLING_INTERVAL"))
	}
	c.BillingInterval = interval

	c.PaymentDetails = envDefault("PAYMENT_DETAILS", DefaultPaymentDetails)
	c.DataDir = envDefault("DATA_DIR", "./data")

	age, err := time.ParseDuration(envDefault("INITDATA_MAX_AGE", "24h"))
	if err != nil || age <= 0 {
		return Config{}, fmt.Errorf("INITDATA_MAX_AGE must be a positive duration like 24h, got %q", os.Getenv("INITDATA_MAX_AGE"))
	}
	c.InitDataMaxAge = age

	return c, nil
}

// GenerateKey returns a fresh hex-encoded 256-bit key for TOKEN_ENC_KEY.
func GenerateKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("read random key: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func envDefault(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}
