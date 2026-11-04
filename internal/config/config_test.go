package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	validEnv := map[string]string{
		"DATABASE_URL":     "postgres://u:p@localhost:5432/bonusly",
		"MASTER_BOT_TOKEN": "111111:AA-test-token",
		"WEBHOOK_BASE_URL": "https://bonusly.example.com/",
		"TOKEN_ENC_KEY":    "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
	}

	set := func(t *testing.T, env map[string]string) {
		t.Helper()
		for k, v := range env {
			t.Setenv(k, v)
		}
	}

	tests := []struct {
		name    string
		env     map[string]string
		check   func(t *testing.T, c Config)
		wantErr string
	}{
		{
			name: "valid full config",
			env: map[string]string{
				"HTTP_ADDR":        ":9090",
				"ENV":              EnvProd,
				"LOG_LEVEL":        "debug",
				"TG_PROXY":         "socks5://user:pass@1.2.3.4:1080",
				"TRIAL_DAYS":       "7",
				"DATABASE_URL":     validEnv["DATABASE_URL"],
				"MASTER_BOT_TOKEN": validEnv["MASTER_BOT_TOKEN"],
				"WEBHOOK_BASE_URL": "https://bonusly.example.com",
				"TOKEN_ENC_KEY":    validEnv["TOKEN_ENC_KEY"],
			},
			check: func(t *testing.T, c Config) {
				if c.Addr != ":9090" {
					t.Errorf("Addr = %q, want :9090", c.Addr)
				}
				if c.Env != EnvProd {
					t.Errorf("Env = %q, want %q", c.Env, EnvProd)
				}
				if c.TGProxy != "socks5://user:pass@1.2.3.4:1080" {
					t.Errorf("TGProxy = %q", c.TGProxy)
				}
				if c.WebhookBaseURL != "https://bonusly.example.com" {
					t.Errorf("WebhookBaseURL = %q, trailing slash should be trimmed", c.WebhookBaseURL)
				}
				if c.TrialDays != 7*24*time.Hour {
					t.Errorf("TrialDays = %v, want 168h", c.TrialDays)
				}
			},
		},
		{
			name: "defaults applied",
			env:  validEnv,
			check: func(t *testing.T, c Config) {
				if c.Addr != ":8080" {
					t.Errorf("Addr = %q, want :8080", c.Addr)
				}
				if c.Env != EnvLocal {
					t.Errorf("Env = %q, want %q", c.Env, EnvLocal)
				}
				if c.LogLevel != "info" {
					t.Errorf("LogLevel = %q, want info", c.LogLevel)
				}
				if c.TGProxy != "" {
					t.Errorf("TGProxy = %q, want empty", c.TGProxy)
				}
				if c.TrialDays != 14*24*time.Hour {
					t.Errorf("TrialDays = %v, want 336h", c.TrialDays)
				}
			},
		},
		{
			name:    "missing database url",
			env:     map[string]string{},
			wantErr: "DATABASE_URL is required",
		},
		{
			name: "missing master token",
			env: map[string]string{
				"DATABASE_URL": validEnv["DATABASE_URL"],
			},
			wantErr: "MASTER_BOT_TOKEN is required",
		},
		{
			name: "webhook base url with path",
			env: func() map[string]string {
				m := map[string]string{}
				for k, v := range validEnv {
					m[k] = v
				}
				m["WEBHOOK_BASE_URL"] = "https://bonusly.example.com/api"
				return m
			}(),
			wantErr: "must not include a path",
		},
		{
			name: "webhook base url bad scheme",
			env: func() map[string]string {
				m := map[string]string{}
				for k, v := range validEnv {
					m[k] = v
				}
				m["WEBHOOK_BASE_URL"] = "ftp://bonusly.example.com"
				return m
			}(),
			wantErr: "must be an absolute http(s) URL",
		},
		{
			name: "encryption key wrong length",
			env: func() map[string]string {
				m := map[string]string{}
				for k, v := range validEnv {
					m[k] = v
				}
				m["TOKEN_ENC_KEY"] = "aabbcc"
				return m
			}(),
			wantErr: "TOKEN_ENC_KEY must be 64 hex chars",
		},
		{
			name: "encryption key not hex",
			env: func() map[string]string {
				m := map[string]string{}
				for k, v := range validEnv {
					m[k] = v
				}
				m["TOKEN_ENC_KEY"] = "zz112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
				return m
			}(),
			wantErr: "TOKEN_ENC_KEY must be 64 hex chars",
		},
		{
			name: "bad proxy scheme",
			env: func() map[string]string {
				m := map[string]string{}
				for k, v := range validEnv {
					m[k] = v
				}
				m["TG_PROXY"] = "http://1.2.3.4:8080"
				return m
			}(),
			wantErr: "TG_PROXY must be a socks5 URL",
		},
		{
			name: "invalid env name",
			env: func() map[string]string {
				m := map[string]string{}
				for k, v := range validEnv {
					m[k] = v
				}
				m["ENV"] = "staging"
				return m
			}(),
			wantErr: `ENV must be "local" or "prod"`,
		},
		{
			name: "trial days zero",
			env: func() map[string]string {
				m := map[string]string{}
				for k, v := range validEnv {
					m[k] = v
				}
				m["TRIAL_DAYS"] = "0"
				return m
			}(),
			wantErr: "TRIAL_DAYS must be a positive integer",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set(t, tt.env)
			c, err := Load()
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Load() error = nil, want %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Load() error = %q, want it to contain %q", err.Error(), tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			if tt.check != nil {
				tt.check(t, c)
			}
		})
	}
}

func TestGenerateKey(t *testing.T) {
	k1, err := GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	if len(k1) != 64 {
		t.Fatalf("GenerateKey() length = %d, want 64 hex chars", len(k1))
	}
	k2, err := GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	if k1 == k2 {
		t.Fatal("GenerateKey() returned identical keys twice")
	}
}
