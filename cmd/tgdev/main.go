// Command tgdev is a local development tool for exercising Telegram flows
// without a public webhook endpoint.
//
// It validates bot tokens, inspects and manages webhooks, and relays updates
// fetched via getUpdates to a locally running bonusly instance, posting them
// to its webhook route exactly as Telegram would. Tokens are read from .env
// and are never printed.
package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/db"
	"github.com/Uikola/bonusly/internal/tgx"
)

const usage = `tgdev — local Telegram test tool

Usage:
  tgdev <command> [flags]

Commands:
  getme                   validate the token and print bot info
  webhook-info            show the current webhook state
  set-webhook -url URL    point the webhook at URL/webhook/<path>
  delete-webhook          remove the webhook (required before relay)
  updates                 print pending updates without confirming them
  relay                   long-poll getUpdates and post each update to -to
  inject -data JSON       post a raw update JSON to -to

Common flags:
  -token string   bot token (default MASTER_BOT_TOKEN from env/.env)
  -tenant int     take the token from this tenant id (decrypted from DB)
  -env string     env file to preload (default ".env"; real env wins)
  -to string      base URL of the local instance (default http://127.0.0.1:8080)`

// botTokenRx matches BotFather tokens, which must never reach the output.
var botTokenRx = regexp.MustCompile(`\d{6,}:[A-Za-z0-9_-]{30,}`)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", redact(err.Error()))
		os.Exit(1)
	}
}

type opts struct {
	token  string
	tenant int64
	env    string
	to     string
}

func (o *opts) addCommon(fs *flag.FlagSet) {
	fs.StringVar(&o.token, "token", "", "bot token (default MASTER_BOT_TOKEN)")
	fs.Int64Var(&o.tenant, "tenant", 0, "tenant id to take the token from")
	fs.StringVar(&o.env, "env", ".env", "env file to preload")
	fs.StringVar(&o.to, "to", "", "base URL of the local instance")
}

// resolve returns the bot token: -token, then -tenant, then MASTER_BOT_TOKEN.
func (o *opts) resolve(ctx context.Context) (string, error) {
	if err := loadDotEnv(o.env); err != nil {
		return "", err
	}
	if o.token != "" {
		return o.token, nil
	}
	if o.tenant != 0 {
		return tenantToken(ctx, o.tenant)
	}
	if t := strings.TrimSpace(os.Getenv("MASTER_BOT_TOKEN")); t != "" {
		return t, nil
	}
	return "", errors.New("no token: pass -token, -tenant or set MASTER_BOT_TOKEN")
}

func (o *opts) target() string {
	base := o.to
	if base == "" {
		addr := os.Getenv("HTTP_ADDR")
		if addr == "" {
			addr = ":8080"
		}
		base = "http://127.0.0.1" + addr
	}
	return strings.TrimRight(base, "/")
}

func run(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	o := &opts{}
	o.addCommon(fs)
	var err error

	switch cmd {
	case "getme":
		if err = fs.Parse(args); err != nil {
			return err
		}
		token, err := o.resolve(context.Background())
		if err != nil {
			return err
		}
		c, err := o.client(20)
		if err != nil {
			return err
		}
		me, err := c.GetMe(context.Background(), token)
		if err != nil {
			return err
		}
		fmt.Printf("id=%d username=@%s name=%q is_bot=%v\n", me.ID, me.Username, me.FirstName, me.IsBot)
		return nil

	case "webhook-info":
		if err = fs.Parse(args); err != nil {
			return err
		}
		token, err := o.resolve(context.Background())
		if err != nil {
			return err
		}
		c, err := o.client(20)
		if err != nil {
			return err
		}
		w, err := c.GetWebhookInfo(context.Background(), token)
		if err != nil {
			return err
		}
		fmt.Printf("url=%q pending=%d ip=%s\n", w.URL, w.PendingUpdateCount, w.IP)
		if w.LastErrorMessage != "" {
			fmt.Printf("last_error=%q at %s\n", w.LastErrorMessage, unixTime(w.LastErrorDate))
		}
		return nil

	case "set-webhook":
		url := fs.String("url", "", "public base URL, e.g. https://bonusly.example.com")
		if err = fs.Parse(args); err != nil {
			return err
		}
		if *url == "" {
			return errors.New("-url is required")
		}
		token, err := o.resolve(context.Background())
		if err != nil {
			return err
		}
		c, err := o.client(20)
		if err != nil {
			return err
		}
		full := strings.TrimRight(*url, "/") + "/webhook/" + bot.WebhookPath(token)
		if err := c.SetWebhook(context.Background(), token, tgx.SetWebhookParams{
			URL:            full,
			AllowedUpdates: []string{"message", "callback_query"},
			SecretToken:    webhookSecret(token),
		}); err != nil {
			return err
		}
		fmt.Println("webhook set to", full)
		return nil

	case "delete-webhook":
		if err = fs.Parse(args); err != nil {
			return err
		}
		token, err := o.resolve(context.Background())
		if err != nil {
			return err
		}
		c, err := o.client(20)
		if err != nil {
			return err
		}
		if err := c.DeleteWebhook(context.Background(), token); err != nil {
			return err
		}
		fmt.Println("webhook deleted")
		return nil

	case "updates":
		if err = fs.Parse(args); err != nil {
			return err
		}
		token, err := o.resolve(context.Background())
		if err != nil {
			return err
		}
		c, err := o.client(20)
		if err != nil {
			return err
		}
		raws, err := c.GetUpdates(context.Background(), token, tgx.GetUpdatesParams{Limit: 100})
		if err != nil {
			return err
		}
		for _, raw := range raws {
			fmt.Println(summarize(raw))
		}
		fmt.Printf("%d pending update(s)\n", len(raws))
		return nil

	case "relay":
		idle := fs.Duration("timeout", 0, "exit after this much idle time (0 = until Ctrl-C)")
		poll := fs.Int("poll", 25, "long polling seconds per getUpdates call")
		skipOld := fs.Bool("skip-old", false, "drop updates received before start")
		if err = fs.Parse(args); err != nil {
			return err
		}
		token, err := o.resolve(context.Background())
		if err != nil {
			return err
		}
		c, err := o.client(*poll + 20)
		if err != nil {
			return err
		}
		return relay(context.Background(), c, token, o.target(), webhookSecret(token), *poll, *idle, *skipOld)

	case "inject":
		data := fs.String("data", "", "update JSON")
		file := fs.String("file", "", "path to a file with update JSON")
		if err = fs.Parse(args); err != nil {
			return err
		}
		raw, err := readInput(*data, *file)
		if err != nil {
			return err
		}
		token, err := o.resolve(context.Background())
		if err != nil {
			return err
		}
		if !json.Valid(raw) {
			return errors.New("update is not valid JSON")
		}
		if err := post(context.Background(), o.target()+"/webhook/"+bot.WebhookPath(token), raw, webhookSecret(token)); err != nil {
			return err
		}
		fmt.Println("accepted:", summarize(raw))
		return nil

	case "help", "-h", "--help":
		fmt.Println(usage)
		return nil
	default:
		return fmt.Errorf("unknown command %q\n\n%s", cmd, usage)
	}
}

// client builds a Telegram client using TG_PROXY when configured.
func (o *opts) client(timeoutSec int) (*tgx.Client, error) {
	if err := loadDotEnv(o.env); err != nil {
		return nil, err
	}
	hc, err := tgx.NewHTTPClient(os.Getenv("TG_PROXY"), time.Duration(timeoutSec)*time.Second)
	if err != nil {
		return nil, err
	}
	return tgx.NewClient(hc, os.Getenv("TG_API_URL")), nil
}

// relay long-polls getUpdates and forwards every update to the local webhook.
// An update is confirmed (offset advanced) only after the local instance
// accepted it, so nothing is lost while the app is down.
func relay(ctx context.Context, c *tgx.Client, token, target, secret string, pollSec int, idle time.Duration, skipOld bool) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	target += "/webhook/" + bot.WebhookPath(token)
	var offset int64
	if skipOld {
		offset = -1
	}
	var queue []json.RawMessage
	last := time.Now()
	logf("relay started; press Ctrl-C to stop")

	for {
		if ctx.Err() != nil {
			return nil
		}
		if idle > 0 && time.Since(last) > idle {
			logf("idle for %s, exiting", idle)
			return nil
		}

		if len(queue) == 0 {
			raws, err := c.GetUpdates(ctx, token, tgx.GetUpdatesParams{Offset: offset, Timeout: pollSec})
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				var apiErr *tgx.APIError
				if errors.As(err, &apiErr) && apiErr.Code == 409 {
					return errors.New("a webhook is set for this bot: run `tgdev delete-webhook` before relaying")
				}
				logf("getUpdates failed: %v (retry in 3s)", redact(err.Error()))
				if !sleep(ctx, 3*time.Second) {
					return nil
				}
				continue
			}
			if len(raws) > 0 {
				queue = raws
			}
			if skipOld {
				offset = 0
			}
			continue
		}

		raw := queue[0]
		if err := post(ctx, target, raw, secret); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			logf("local instance unreachable: %v (retry in 1s)", err)
			if !sleep(ctx, time.Second) {
				return nil
			}
			continue
		}
		queue = queue[1:]
		last = time.Now()
		var u struct {
			UpdateID int64 `json:"update_id"`
		}
		_ = json.Unmarshal(raw, &u)
		offset = u.UpdateID + 1
		logf("-> %s", summarize(raw))
	}
}

func post(ctx context.Context, url string, raw []byte, secret string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(bot.SecretHeader, secret)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d", resp.StatusCode)
	}
	return nil
}

// webhookSecret derives the webhook secret from TOKEN_ENC_KEY in the
// environment. Without a valid key it returns "" and the local server
// rejects every relayed update, so the caller is warned once.
func webhookSecret(token string) string {
	hexKey := strings.TrimSpace(os.Getenv("TOKEN_ENC_KEY"))
	if hexKey == "" {
		logf("warning: TOKEN_ENC_KEY is not set, the server will reject updates")
		return ""
	}
	key, err := hex.DecodeString(hexKey)
	if err != nil {
		logf("warning: TOKEN_ENC_KEY is invalid, the server will reject updates")
		return ""
	}
	return bot.WebhookSecret(key, token)
}

// summarize renders one update as a single redacted line.
func summarize(raw []byte) string {
	var u struct {
		UpdateID int64 `json:"update_id"`
		Message  *struct {
			MessageID int64              `json:"message_id"`
			From      struct{ ID int64 } `json:"from"`
			Chat      struct{ ID int64 } `json:"chat"`
			Text      string             `json:"text"`
		} `json:"message"`
		CallbackQuery *struct {
			From struct{ ID int64 } `json:"from"`
			Data string             `json:"data"`
		} `json:"callback_query"`
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		return fmt.Sprintf("update #%d (undecodable)", u.UpdateID)
	}
	switch {
	case u.Message != nil:
		return fmt.Sprintf("[%d] message chat=%d from=%d text=%q",
			u.UpdateID, u.Message.Chat.ID, u.Message.From.ID, truncate(redact(u.Message.Text)))
	case u.CallbackQuery != nil:
		return fmt.Sprintf("[%d] callback from=%d data=%q", u.UpdateID, u.CallbackQuery.From.ID, u.CallbackQuery.Data)
	default:
		return fmt.Sprintf("[%d] update of another type", u.UpdateID)
	}
}

func truncate(s string) string {
	r := []rune(s)
	if len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return s
}

func redact(s string) string {
	return botTokenRx.ReplaceAllString(s, "<token redacted>")
}

func logf(format string, args ...any) {
	fmt.Printf(time.Now().Format("15:04:05")+" "+format+"\n", args...)
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func unixTime(sec int64) string {
	if sec == 0 {
		return "-"
	}
	return time.Unix(sec, 0).Format(time.RFC3339)
}

func readInput(data, file string) ([]byte, error) {
	switch {
	case data != "":
		return []byte(data), nil
	case file != "":
		return os.ReadFile(file)
	default:
		return nil, errors.New("pass -data or -file")
	}
}

// tenantToken decrypts the bot token of a tenant stored in the database.
func tenantToken(ctx context.Context, id int64) (string, error) {
	url := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if url == "" {
		return "", errors.New("DATABASE_URL is required for -tenant")
	}
	pool, err := db.NewPool(ctx, url)
	if err != nil {
		return "", err
	}
	defer pool.Close()

	var enc []byte
	err = pool.QueryRow(ctx, `SELECT token_encrypted FROM tenants WHERE id = $1`, id).Scan(&enc)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("tenant %d not found", id)
	}
	if err != nil {
		return "", err
	}
	cipher, err := tgx.NewCipher(strings.TrimSpace(os.Getenv("TOKEN_ENC_KEY")))
	if err != nil {
		return "", err
	}
	plain, err := cipher.Decrypt(enc)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// loadDotEnv sets KEY=VALUE pairs from file into the environment.
// Variables already set in the real environment take precedence.
func loadDotEnv(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	return nil
}
