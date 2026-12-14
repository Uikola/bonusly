//go:build integration

package e2e

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Uikola/bonusly/internal/app"
	"github.com/Uikola/bonusly/internal/billing"
	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/config"
	"github.com/Uikola/bonusly/internal/testutil"
	"github.com/Uikola/bonusly/internal/tgx"
)

// The scenario runs the real composition (internal/app) against the real
// database; only the Telegram Bot API is an in-process fake.
const (
	masterToken = "9022786679:MASTERMASTERMASTERMASTERMASTERMASTER"
	childToken  = "222222222:CHILDCHILDCHILDCHILDCHILDCHILDCHILD"

	ownerTg    = int64(1001)
	clientTg   = int64(2001)
	baristaTg  = int64(3001)
	operatorTg = int64(9001)
	strangerTg = int64(9999)

	apiHeader = "X-Telegram-Init-Data"
)

var (
	ctx    = context.Background()
	encKey = bytes.Repeat([]byte{3}, 32)
)

type env struct {
	t    *testing.T
	app  *app.App
	fake *fakeTelegram
	api  *httptest.Server
	pool *pgxpool.Pool
	dsn  string
	tg   string // URL of the fake Bot API
	seq  *atomic.Int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := testutil.DB(t)
	dsn := testutil.DSN(t)

	fake := newFakeTelegram(map[string]tgx.User{
		masterToken: {ID: 9022786679, IsBot: true, Username: "bonuslyrobot", FirstName: "Bonusly"},
		childToken:  {ID: 222222222, IsBot: true, Username: "coffeego_bot", FirstName: "Кофейня"},
	})
	tgAPI := httptest.NewServer(fake)
	t.Cleanup(tgAPI.Close)

	runCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a, err := app.Build(runCtx, testConfig(dsn, tgAPI.URL, t.TempDir()))
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	apiSrv := httptest.NewServer(a.Handler)
	t.Cleanup(apiSrv.Close)
	return &env{t: t, app: a, fake: fake, api: apiSrv, pool: pool, dsn: dsn, tg: tgAPI.URL, seq: &atomic.Int64{}}
}

// forTest binds the helpers to the running subtest, so failures are
// reported in the subtest that caused them.
func (e *env) forTest(t *testing.T) *env {
	c := *e
	c.t = t
	return &c
}

func testConfig(databaseURL, tgAPIURL, dataDir string) config.Config {
	return config.Config{
		Addr:              "127.0.0.1:0",
		Env:               config.EnvLocal,
		LogLevel:          "error",
		DatabaseURL:       databaseURL,
		MasterBotToken:    masterToken,
		WebhookBaseURL:    "https://bonusly.test",
		TokenEncKey:       hex.EncodeToString(encKey),
		TGAPIURL:          tgAPIURL,
		TrialDays:         14 * 24 * time.Hour,
		PlatformAdminTgID: operatorTg,
		BillingInterval:   time.Hour,
		PaymentDetails:    "СБП: тестовые реквизиты",
		DataDir:           dataDir,
		InitDataMaxAge:    24 * time.Hour,
	}
}

// say delivers a text message to a bot as Telegram would.
func (e *env) say(token string, from int64, username, text string) {
	e.t.Helper()
	id := e.seq.Add(1)
	e.post(e.api.URL, token, true, map[string]any{"update_id": id, "message": map[string]any{
		"message_id": id,
		"date":       time.Now().Unix(),
		"from":       map[string]any{"id": from, "is_bot": false, "first_name": "Тест", "username": username},
		"chat":       map[string]any{"id": from, "type": "private"},
		"text":       text,
	}})
}

// press taps the first callback button of msg whose data starts with prefix.
func (e *env) press(token string, from int64, username string, msg tgMessage, prefix string) {
	e.t.Helper()
	data := e.button(msg, prefix)
	id := e.seq.Add(1)
	e.post(e.api.URL, token, true, map[string]any{"update_id": id, "callback_query": map[string]any{
		"id":   "cb" + strconv.FormatInt(id, 10),
		"from": map[string]any{"id": from, "is_bot": false, "first_name": "Тест", "username": username},
		"message": map[string]any{
			"message_id": msg.MessageID, "date": time.Now().Unix(),
			"chat": map[string]any{"id": msg.ChatID, "type": "private"}, "text": msg.Text,
		},
		"data": data,
	}})
}

// button returns the callback data of the first button with the prefix.
func (e *env) button(msg tgMessage, prefix string) string {
	e.t.Helper()
	for _, b := range msg.Buttons {
		if strings.HasPrefix(b.CallbackData, prefix) {
			return b.CallbackData
		}
	}
	e.t.Fatalf("no button %q in message %q; buttons = %+v", prefix, msg.Text, msg.Buttons)
	return ""
}

// post delivers an update to the webhook of the bot behind token.
func (e *env) post(baseURL, token string, signed bool, update map[string]any) {
	e.t.Helper()
	body, _ := json.Marshal(update)
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/webhook/"+bot.WebhookPath(token), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if signed {
		req.Header.Set(bot.SecretHeader, bot.WebhookSecret(encKey, token))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("post update: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("webhook status = %d", resp.StatusCode)
	}
}

// expect waits until at least n messages to the chat contain want and
// returns the last of them.
func (e *env) expect(chatID int64, want string, n int) tgMessage {
	e.t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		var found int
		var last tgMessage
		for _, m := range e.fake.to(chatID) {
			if strings.Contains(m.Text, want) {
				found++
				last = m
			}
		}
		if found >= n {
			return last
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("chat %d: want %d message(s) with %q, got %d. Messages:\n%s", chatID, n, want, found, e.dump(chatID))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// expectButton waits until the chat receives a message with a button text.
func (e *env) expectButton(chatID int64, text string) tgMessage {
	e.t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		for _, m := range e.fake.to(chatID) {
			for _, b := range m.Buttons {
				if b.Text == text {
					return m
				}
			}
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("chat %d: no message with button %q. Messages:\n%s", chatID, text, e.dump(chatID))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (e *env) dump(chatID int64) string {
	var b strings.Builder
	for _, m := range e.fake.to(chatID) {
		fmt.Fprintf(&b, "  [%s #%d] %q buttons=%+v\n", m.Method, m.MessageID, m.Text, m.Buttons)
	}
	return b.String()
}

// quiet asserts that no further message reaches the chat.
func (e *env) quiet(chatID int64) {
	e.t.Helper()
	before := e.fake.count(chatID)
	time.Sleep(500 * time.Millisecond)
	if after := e.fake.count(chatID); after != before {
		e.t.Fatalf("chat %d received %d unexpected message(s):\n%s", chatID, after-before, e.dump(chatID))
	}
}

func (e *env) scalar(query string, args ...any) string {
	e.t.Helper()
	var out string
	if err := e.pool.QueryRow(ctx, query, args...).Scan(&out); err != nil {
		e.t.Fatalf("query %q: %v", query, err)
	}
	return out
}

func (e *env) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(ctx, query, args...); err != nil {
		e.t.Fatalf("exec %q: %v", query, err)
	}
}

// tenantID is the single venue of the scenario.
func (e *env) tenantID() string {
	return e.scalar(`select id::text from tenants where bot_id = 222222222`)
}

// apiRequest calls the Mini App API of the venue as one of its people.
func (e *env) apiRequest(method, path string, userID int64, username, body string) (int, string) {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, e.api.URL+path, rd)
	req.Header.Set(apiHeader, testutil.SignInitData(childToken, userID, username, time.Now()))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(raw)
}

func codeIn(text, pattern string) string {
	re := regexp.MustCompile(pattern)
	return re.FindString(text)
}

func TestEndToEnd(t *testing.T) {
	e := newEnv(t)
	slug := bot.WebhookPath(childToken)

	t.Run("onboarding", func(t *testing.T) {
		e := e.forTest(t)
		e.say(masterToken, ownerTg, "owner", "/start")
		offer := e.expect(ownerTg, "Принимай условия", 1)
		e.button(offer, "\fconsent_accept")

		var links int
		for _, b := range offer.Buttons {
			if b.URL == "https://bonusly.test/legal/offer" || b.URL == "https://bonusly.test/legal/privacy" {
				links++
			}
		}
		if links != 2 {
			t.Fatalf("the offer must link the offer and the privacy policy, links = %d", links)
		}

		e.press(masterToken, ownerTg, "owner", offer, "\fconsent_accept")
		e.expect(ownerTg, "Теперь создадим твоего бота", 1)
		if got := e.scalar(`select offer_version from owner_consents where tg_id = $1`, ownerTg); got == "" {
			t.Fatal("consent was not recorded")
		}

		e.say(masterToken, ownerTg, "owner", masterToken)
		e.expect(ownerTg, "Это токен мастер-бота", 1)

		e.say(masterToken, ownerTg, "owner", childToken)
		e.expect(ownerTg, "Бот @coffeego_bot подключён", 1)

		tenantID := e.scalar(`select id from tenants where bot_id = 222222222`)
		hook, ok := e.fake.webhook(childToken)
		if !ok || hook.SecretToken != bot.WebhookSecret(encKey, childToken) || !hook.DropPendingUpdates {
			t.Fatalf("child webhook = %+v (set %v)", hook, ok)
		}
		if hook.URL != "https://bonusly.test/webhook/"+slug {
			t.Fatalf("child webhook url = %q", hook.URL)
		}
		if got := e.scalar(`select role || '/' || coalesce(username, '') from members where tenant_id = $1 and tg_id = $2`, tenantID, ownerTg); got != "owner/owner" {
			t.Fatalf("owner member = %q", got)
		}
		if e.fake.callCount(childToken, "setMyCommands") != 1 {
			t.Fatalf("child bot must register its command menu once")
		}

		e.say(masterToken, ownerTg, "owner", "Кофейня Утро")
		e.expect(ownerTg, "Добавь до 3 наград", 1)
		e.say(masterToken, ownerTg, "owner", "Капучино 30")
		e.expect(ownerTg, "Наград: 1 из 3", 1)
		e.say(masterToken, ownerTg, "owner", "мусор")
		e.expect(ownerTg, "Не понял награду", 1)
		e.say(masterToken, ownerTg, "owner", "Печенье 5")
		e.expect(ownerTg, "Наград: 2 из 3", 1)
		e.say(masterToken, ownerTg, "owner", "готово")
		done := e.expect(ownerTg, "Всё готово!", 1)
		if !strings.Contains(done.Text, "Твой бот: @coffeego_bot") {
			t.Fatalf("done message must name the bot: %q", done.Text)
		}
		if got := e.scalar(`select count(*)::text from rewards where tenant_id = $1`, tenantID); got != "2" {
			t.Fatalf("rewards = %s", got)
		}
		if got := e.scalar(`select title from tenants where id = $1`, tenantID); got != "Кофейня Утро" {
			t.Fatalf("tenant title = %q", got)
		}
		if got := e.scalar(`select count(*)::text from onboarding_states`); got != "0" {
			t.Fatal("onboarding state was not cleaned up")
		}

		e.say(masterToken, ownerTg, "owner", "/start")
		menu := e.expect(ownerTg, "Твои боты", 1)
		var joined strings.Builder
		for _, b := range menu.Buttons {
			joined.WriteString(b.Text + "|" + b.CallbackData + "|" + b.URL + "\n")
		}
		for _, want := range []string{"Кофейня Утро · триал до", "\fowner_new_bot", "\fowner_pay", "https://t.me/coffeego_bot"} {
			if !strings.Contains(joined.String(), want) {
				t.Fatalf("owner menu lacks %q:\n%s", want, joined.String())
			}
		}
	})

	t.Run("client card catalog and purchase", func(t *testing.T) {
		e := e.forTest(t)
		e.say(childToken, clientTg, "maria", "/start")
		home := e.expect(clientTg, "Привет! Это Кофейня Утро.", 1)
		e.button(home, "\fmenu_card")
		if !strings.Contains(home.Text, "/legal/privacy") {
			t.Fatalf("greeting must link the privacy policy: %q", home.Text)
		}

		e.say(childToken, clientTg, "maria", "/card")
		card := e.expect(clientTg, "Код карты: C-", 1)
		if card.Method != "sendPhoto" || card.Photo < 500 {
			t.Fatalf("the card must be a photo, got %+v", card)
		}
		if cardCode := codeIn(card.Text, `C-[A-Z0-9]{10}`); cardCode != e.scalar(`select card_code from clients where tg_id = $1`, clientTg) {
			t.Fatalf("card code in caption %q differs from the database", card.Text)
		}

		cookieID := e.scalar(`select id::text from rewards where tenant_id = $1 and title = 'Печенье'`, e.tenantID())
		e.press(childToken, clientTg, "maria", home, "\fmenu_catalog")
		catalog := e.expect(clientTg, "Выбери награду:", 1)
		if got := e.button(catalog, "\fbuy|"); got != "\fbuy|"+cookieID {
			t.Fatalf("the cheapest reward must come first, got %q: %+v", got, catalog.Buttons)
		}

		e.press(childToken, clientTg, "maria", catalog, "\fbuy|"+cookieID)
		confirm := e.expect(clientTg, "Взять «Печенье» за 5 баллов?", 1)
		e.button(confirm, "\fbuy_ok|"+cookieID)
		e.press(childToken, clientTg, "maria", confirm, "\fbuy_ok|")
		e.expect(clientTg, "Не хватает 5 баллов", 1)

		e.say(childToken, clientTg, "maria", "/balance")
		e.expect(clientTg, "На карте: 0 баллов", 1)
	})

	t.Run("staff scanning", func(t *testing.T) {
		e := e.forTest(t)
		cardCode := e.scalar(`select card_code from clients where tg_id = $1`, clientTg)

		e.say(childToken, ownerTg, "owner", "/start "+cardCode)
		e.expect(ownerTg, "+1 балл клиенту @maria. На карте: 1 балл", 1)

		e.say(childToken, ownerTg, "owner", "/start "+cardCode)
		e.expect(ownerTg, "уже получал балл", 1)
		e.say(childToken, ownerTg, "owner", "/add "+strings.ToLower(cardCode))
		e.expect(ownerTg, "уже получал балл", 2)
		e.say(childToken, ownerTg, "owner", "/redeem "+cardCode)
		e.expect(ownerTg, "Не тот тип кода", 1)
		e.say(childToken, ownerTg, "owner", "/add")
		e.expect(ownerTg, "Формат: /add C-КОД", 1)

		e.say(childToken, clientTg, "maria", "/add "+cardCode)
		e.expect(clientTg, "Эта команда — для сотрудников", 1)
		e.say(childToken, clientTg, "maria", "/start "+cardCode)
		e.expect(clientTg, "Этот код — для сотрудника заведения", 1)
		if got := e.scalar(`select points::text from clients where tg_id = $1`, clientTg); got != "1" {
			t.Fatalf("a client's own scan changed the balance: %s", got)
		}
	})

	t.Run("redemption", func(t *testing.T) {
		e := e.forTest(t)
		cookieID := e.scalar(`select id::text from rewards where tenant_id = $1 and title = 'Печенье'`, e.tenantID())
		e.exec(`update clients set points = 5 where tg_id = $1`, clientTg)
		e.say(childToken, clientTg, "maria", "/catalog")
		catalog := e.expect(clientTg, "Выбери награду:", 2)
		e.press(childToken, clientTg, "maria", catalog, "\fbuy|"+cookieID)
		confirm := e.expect(clientTg, "Взять «Печенье» за 5 баллов?", 2)
		e.press(childToken, clientTg, "maria", confirm, "\fbuy_ok|")
		voucher := e.expect(clientTg, "Награда «Печенье» оплачена баллами", 1)
		if voucher.Method != "sendPhoto" || voucher.Photo < 500 {
			t.Fatalf("the voucher must be a photo, got %+v", voucher)
		}
		voucherCode := codeIn(voucher.Text, `R-[A-Z0-9]{10}`)
		if voucherCode == "" || voucherCode != e.scalar(`select code_secret from redemptions`) {
			t.Fatalf("voucher code %q differs from the database", voucher.Text)
		}
		if got := e.scalar(`select points::text from clients where tg_id = $1`, clientTg); got != "0" {
			t.Fatalf("points after the purchase = %s", got)
		}

		e.say(childToken, ownerTg, "owner", "/start "+voucherCode)
		e.expect(ownerTg, "Выдача «Печенье» клиенту @maria подтверждена.", 1)
		e.say(childToken, ownerTg, "owner", "/redeem "+voucherCode)
		e.expect(ownerTg, "Эта награда уже выдана", 1)
		if got := e.scalar(`select status from redemptions`); got != "redeemed" {
			t.Fatalf("redemption status = %q", got)
		}
	})

	t.Run("staff join and panel", func(t *testing.T) {
		e := e.forTest(t)
		e.say(childToken, baristaTg, "barista", "/join")
		invite := e.expect(baristaTg, "Код для подключения:", 1)
		code := codeIn(invite.Text, `\d{6}`)
		if code == "" {
			t.Fatalf("invite message has no code: %q", invite.Text)
		}

		status, body := e.apiRequest(http.MethodPost, "/api/"+slug+"/members", ownerTg, "owner", `{"code":"`+code+`"}`)
		if status != http.StatusCreated || !strings.Contains(body, `"role":"admin"`) || !strings.Contains(body, `"username":"barista"`) {
			t.Fatalf("add staff = %d %s", status, body)
		}
		status, body = e.apiRequest(http.MethodPost, "/api/"+slug+"/members", ownerTg, "owner", `{"code":"`+code+`"}`)
		if status != http.StatusBadRequest || !strings.Contains(body, `"invite_invalid"`) {
			t.Fatalf("reusing the invite = %d %s", status, body)
		}
		if status, _ = e.apiRequest(http.MethodPost, "/api/"+slug+"/members", clientTg, "maria", `{"code":"123456"}`); status != http.StatusForbidden {
			t.Fatalf("a client must not add staff, status = %d", status)
		}

		e.say(childToken, baristaTg, "barista", "/start")
		e.expect(baristaTg, "ты его сотрудник", 1)
		e.say(childToken, baristaTg, "barista", "/panel")
		panel := e.expect(baristaTg, "Открой сканер", 1)
		if len(panel.Buttons) != 1 || panel.Buttons[0].WebApp == nil || panel.Buttons[0].WebApp.URL != "https://bonusly.test/app/"+slug+"/scanner/" {
			t.Fatalf("staff panel buttons = %+v", panel.Buttons)
		}

		e.say(childToken, ownerTg, "owner", "/panel")
		panel = e.expect(ownerTg, "Открой сканер", 1)
		if len(panel.Buttons) != 2 || panel.Buttons[0].WebApp == nil || panel.Buttons[0].WebApp.URL != "https://bonusly.test/app/"+slug+"/admin/" {
			t.Fatalf("owner panel buttons = %+v", panel.Buttons)
		}

		e.say(childToken, clientTg, "maria", "/panel")
		e.expect(clientTg, "Панель управления — для сотрудников", 1)
	})

	t.Run("owner panel API", func(t *testing.T) {
		e := e.forTest(t)
		status, body := e.apiRequest(http.MethodGet, "/api/"+slug+"/rewards", ownerTg, "owner", "")
		if status != http.StatusOK || !strings.Contains(body, `"Капучино"`) {
			t.Fatalf("rewards = %d %s", status, body)
		}
		if status, body = e.apiRequest(http.MethodPost, "/api/"+slug+"/rewards", ownerTg, "owner", `{"title":"Раф","cost_points":40}`); status != http.StatusCreated {
			t.Fatalf("create reward = %d %s", status, body)
		}
		status, body = e.apiRequest(http.MethodGet, "/api/"+slug+"/stats", ownerTg, "owner", "")
		if status != http.StatusOK || !strings.Contains(body, `"clients":1`) || !strings.Contains(body, `"redemptions_30d":1`) {
			t.Fatalf("stats = %d %s", status, body)
		}
		status, body = e.apiRequest(http.MethodGet, "/api/"+slug+"/subscription", ownerTg, "owner", "")
		if status != http.StatusOK || !strings.Contains(body, `"status":"trial"`) || !strings.Contains(body, `"price_rub":990`) {
			t.Fatalf("subscription = %d %s", status, body)
		}

		e.say(childToken, clientTg, "maria", "/catalog")
		e.expectButton(clientTg, "Раф · 40 баллов")
	})

	t.Run("unsigned updates are dropped", func(t *testing.T) {
		e := e.forTest(t)
		before := e.fake.count(clientTg)
		e.post(e.api.URL, childToken, false, map[string]any{"update_id": e.seq.Add(1), "message": map[string]any{
			"message_id": 1, "date": time.Now().Unix(),
			"from": map[string]any{"id": clientTg, "is_bot": false}, "chat": map[string]any{"id": clientTg, "type": "private"},
			"text": "/balance",
		}})
		e.quiet(clientTg)
		if got := e.fake.count(clientTg); got != before {
			t.Fatalf("an unsigned update produced %d message(s)", got-before)
		}
	})

	t.Run("billing", func(t *testing.T) {
		e := e.forTest(t)
		tenantID := e.scalar(`select id from tenants`)
		e.exec(`update tenants set trial_ends_at = now() - interval '1 minute' where id = $1`, tenantID)

		rep, err := e.app.Billing.Pass(ctx, time.Now())
		if err != nil || rep.Suspended != 1 {
			t.Fatalf("Pass() = %+v (err %v)", rep, err)
		}
		e.expect(ownerTg, "Бот «Кофейня Утро» приостановлен", 1)
		if _, set := e.fake.webhook(childToken); set {
			t.Fatal("the webhook of a suspended bot must be removed")
		}
		if got := e.scalar(`select status from tenants where id = $1`, tenantID); got != billing.StatusSuspended {
			t.Fatalf("status = %q", got)
		}
		e.say(childToken, clientTg, "maria", "/balance")
		e.quiet(clientTg)

		e.say(masterToken, strangerTg, "stranger", "/activate "+tenantID)
		e.quiet(strangerTg)
		e.say(masterToken, strangerTg, "stranger", "/tenants")
		e.quiet(strangerTg)

		e.say(masterToken, operatorTg, "operator", "/activate "+tenantID)
		e.expect(operatorTg, "Заведение #"+tenantID+" активировано на 30 дн.", 1)
		e.expect(ownerTg, "Подписка бота «Кофейня Утро» оплачена до", 1)
		if got := e.scalar(`select status from tenants where id = $1`, tenantID); got != billing.StatusActive {
			t.Fatalf("status after activation = %q", got)
		}
		if hook, set := e.fake.webhook(childToken); !set || hook.SecretToken != bot.WebhookSecret(encKey, childToken) {
			t.Fatalf("webhook after activation = %+v (set %v)", hook, set)
		}

		e.say(childToken, clientTg, "maria", "/start")
		e.expect(clientTg, "Привет! Это Кофейня Утро.", 3)

		e.say(masterToken, operatorTg, "operator", "/tenants")
		e.expect(operatorTg, "#"+tenantID+" Кофейня Утро · оплачен до", 1)
	})

	t.Run("payment claim", func(t *testing.T) {
		e := e.forTest(t)
		tenantID := e.scalar(`select id from tenants`)
		e.say(masterToken, ownerTg, "owner", "/pay")
		pay := e.expect(ownerTg, "Тариф: 990", 1)
		if !strings.Contains(pay.Text, "СБП: тестовые реквизиты") {
			t.Fatalf("payment details are missing: %q", pay.Text)
		}
		e.press(masterToken, ownerTg, "owner", pay, "\fpay_done|"+tenantID)
		e.expect(ownerTg, "Заявка на оплату «Кофейня Утро» принята", 1)
		claim := e.expect(operatorTg, "Заявка на оплату", 1)
		if !strings.Contains(claim.Text, "/activate "+tenantID) {
			t.Fatalf("operator claim = %q", claim.Text)
		}
	})

	t.Run("restart restores child bots", func(t *testing.T) {
		e := e.forTest(t)
		runCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		second, err := app.Build(runCtx, testConfig(e.dsn, e.tg, t.TempDir()))
		if err != nil {
			t.Fatalf("second Build() error = %v", err)
		}
		srv := httptest.NewServer(second.Handler)
		defer srv.Close()
		if second.Manager.Len() != 1 {
			t.Fatalf("child bots after restart = %d, want 1", second.Manager.Len())
		}

		e.post(srv.URL, childToken, true, map[string]any{"update_id": e.seq.Add(1), "message": map[string]any{
			"message_id": 1, "date": time.Now().Unix(),
			"from": map[string]any{"id": baristaTg, "is_bot": false, "first_name": "Тест", "username": "barista"},
			"chat": map[string]any{"id": baristaTg, "type": "private"}, "text": "/start",
		}})
		e.expect(baristaTg, "ты его сотрудник", 2)
	})
}
