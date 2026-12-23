//go:build integration

package e2e

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
// database; only the Telegram Bot API is an in-process fake. Clients and
// staff drive the child bot through inline menus; the owner manages the
// venue from the master bot's chat.
const (
	masterToken = "9022786679:MASTERMASTERMASTERMASTERMASTERMASTER"
	childToken  = "222222222:CHILDCHILDCHILDCHILDCHILDCHILDCHILD"

	ownerTg    = int64(1001)
	clientTg   = int64(2001)
	baristaTg  = int64(3001)
	operatorTg = int64(9001)
	strangerTg = int64(9999)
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

// hasButton reports whether any button of the message starts with prefix.
func (e *env) hasButton(msg tgMessage, prefix string) bool {
	for _, b := range msg.Buttons {
		if strings.HasPrefix(b.CallbackData, prefix) {
			return true
		}
	}
	return false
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
		if !strings.Contains(done.Text, "управление - здесь, в мастер-боте") {
			t.Fatalf("done message must point to the master bot: %q", done.Text)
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
		menu := e.expect(ownerTg, "Твои заведения", 1)
		var joined strings.Builder
		for _, b := range menu.Buttons {
			joined.WriteString(b.Text + "|" + b.CallbackData + "|" + b.URL + "\n")
		}
		for _, want := range []string{"Кофейня Утро · триал до", "\fv_open|", "\fowner_new_bot"} {
			if !strings.Contains(joined.String(), want) {
				t.Fatalf("owner menu lacks %q:\n%s", want, joined.String())
			}
		}
		if strings.Contains(joined.String(), "\fowner_pay") {
			t.Fatal("monetization must stay out of the owner menu")
		}
	})

	t.Run("client menus", func(t *testing.T) {
		e := e.forTest(t)
		e.say(childToken, clientTg, "maria", "/start")
		home := e.expect(clientTg, "Привет! Это Кофейня Утро.", 1)
		if !strings.Contains(home.Text, "/legal/privacy") {
			t.Fatalf("greeting must link the privacy policy: %q", home.Text)
		}
		for _, b := range home.Buttons {
			if b.WebApp != nil {
				t.Fatal("a client must not see staff screens")
			}
		}

		e.press(childToken, clientTg, "maria", home, "\fc_card")
		card := e.expect(clientTg, "Код карты: C-", 1)
		if card.Method != "sendPhoto" || card.Photo < 100 {
			t.Fatalf("the card must be a photo, got %+v", card)
		}
		if cardCode := codeIn(card.Text, `C-[A-Z0-9]{10}`); cardCode != e.scalar(`select card_code from clients where tg_id = $1`, clientTg) {
			t.Fatalf("card code in caption %q differs from the database", card.Text)
		}

		cookieID := e.scalar(`select id::text from rewards where tenant_id = $1 and title = 'Печенье'`, e.tenantID())
		e.say(childToken, clientTg, "maria", "/start")
		menu := e.expectButton(clientTg, "🎁 Каталог")
		e.press(childToken, clientTg, "maria", menu, "\fc_cat")
		catalog := e.expect(clientTg, "Выбери награду:", 1)
		if got := e.button(catalog, "\fc_buy|"); got != "\fc_buy|"+cookieID+"|0" {
			t.Fatalf("the cheapest reward must come first, got %q: %+v", got, catalog.Buttons)
		}

		e.press(childToken, clientTg, "maria", catalog, "\fc_buy|"+cookieID)
		confirm := e.expect(clientTg, "Взять «Печенье» за 5 баллов?", 1)
		e.button(confirm, "\fc_buy_ok|"+cookieID)
		e.press(childToken, clientTg, "maria", confirm, "\fc_buy_ok|")
		e.expect(clientTg, "Не хватает 5 баллов", 1)

		e.press(childToken, clientTg, "maria", menu, "\fc_bal")
		e.expect(clientTg, "На карте: 0 баллов", 1)
	})

	t.Run("staff scanning", func(t *testing.T) {
		e := e.forTest(t)
		cardCode := e.scalar(`select card_code from clients where tg_id = $1`, clientTg)

		// The owner of the venue is its staff: the child bot opens the
		// operations menu.
		e.say(childToken, ownerTg, "owner", "/start")
		staffHome := e.expect(ownerTg, "ты его сотрудник", 1)
		if !e.hasButton(staffHome, "\fs_add") || !e.hasButton(staffHome, "\fs_redeem") {
			t.Fatalf("staff menu lacks the operations buttons: %+v", staffHome.Buttons)
		}
		for _, b := range staffHome.Buttons {
			if b.WebApp != nil {
				t.Fatal("scanning happens with the phone camera, not a Mini App")
			}
		}

		// Scanning the client's QR with the phone camera opens the bot
		// with the code as the /start payload.
		e.say(childToken, ownerTg, "owner", "/start "+cardCode)
		e.expect(ownerTg, "+1 балл клиенту @maria. На карте: 1 балл", 1)

		e.say(childToken, ownerTg, "owner", "/start "+cardCode)
		e.expect(ownerTg, "уже получал балл", 1)

		// Manual entry: the menu button arms the prompt, the code is typed.
		e.press(childToken, ownerTg, "owner", staffHome, "\fs_add")
		e.expect(ownerTg, "Пришли код карты клиента", 1)
		e.say(childToken, ownerTg, "owner", strings.ToLower(cardCode))
		e.expect(ownerTg, "уже получал балл", 2)

		// A redemption code typed into the accrual prompt is refused.
		e.say(childToken, ownerTg, "owner", "/start")
		staffHome2 := e.expect(ownerTg, "ты его сотрудник", 2)
		e.press(childToken, ownerTg, "owner", staffHome2, "\fs_redeem")
		e.expect(ownerTg, "Пришли код выдачи", 1)
		e.say(childToken, ownerTg, "owner", cardCode)
		e.expect(ownerTg, "Не похоже на код выдачи", 1)

		// A client scanning somebody's QR gets a polite note, no points.
		e.say(childToken, clientTg, "maria", "/start "+cardCode)
		e.expect(clientTg, "Этот код - для сотрудника заведения", 1)
		if got := e.scalar(`select points::text from clients where tg_id = $1`, clientTg); got != "1" {
			t.Fatalf("a client's own scan changed the balance: %s", got)
		}
	})

	t.Run("redemption", func(t *testing.T) {
		e := e.forTest(t)
		cookieID := e.scalar(`select id::text from rewards where tenant_id = $1 and title = 'Печенье'`, e.tenantID())
		e.exec(`update clients set points = 5 where tg_id = $1`, clientTg)

		e.say(childToken, clientTg, "maria", "/start")
		menu := e.expectButton(clientTg, "🎁 Каталог")
		e.press(childToken, clientTg, "maria", menu, "\fc_cat")
		catalog := e.expect(clientTg, "Выбери награду:", 2)
		e.press(childToken, clientTg, "maria", catalog, "\fc_buy|"+cookieID)
		confirm := e.expect(clientTg, "Взять «Печенье» за 5 баллов?", 2)
		e.press(childToken, clientTg, "maria", confirm, "\fc_buy_ok|")
		voucher := e.expect(clientTg, "Награда «Печенье» оплачена баллами", 1)
		if voucher.Method != "sendPhoto" || voucher.Photo < 100 {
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
		e.say(childToken, ownerTg, "owner", "/start "+voucherCode)
		e.expect(ownerTg, "Эта награда уже выдана", 1)
		if got := e.scalar(`select status from redemptions`); got != "redeemed" {
			t.Fatalf("redemption status = %q", got)
		}
	})

	t.Run("staff join through the master bot", func(t *testing.T) {
		e := e.forTest(t)
		e.say(childToken, baristaTg, "barista", "/join")
		invite := e.expect(baristaTg, "Код для подключения:", 1)
		code := codeIn(invite.Text, `\d{6}`)
		if code == "" {
			t.Fatalf("invite message has no code: %q", invite.Text)
		}

		// The owner adds the staff member from the master bot's chat.
		e.say(masterToken, ownerTg, "owner", "/start")
		ownerMenu := e.expect(ownerTg, "Твои заведения", 2)
		e.press(masterToken, ownerTg, "owner", ownerMenu, "\fv_open|")
		venueMenu := e.expect(ownerTg, "Выбери раздел:", 1)
		e.press(masterToken, ownerTg, "owner", venueMenu, "\fv_staff")
		staff := e.expect(ownerTg, "Сотрудники «Кофейня Утро»", 1)
		if e.hasButton(staff, "\fv_s_rm|") {
			t.Fatal("the owner row must not offer removal")
		}
		e.press(masterToken, ownerTg, "owner", staff, "\fv_s_add")
		e.expect(ownerTg, "Попроси сотрудника отправить /join", 1)
		e.say(masterToken, ownerTg, "owner", code)
		added := e.expect(ownerTg, "теперь сотрудник", 1)
		if !strings.Contains(added.Text, "@barista") {
			t.Fatalf("approval must name the member: %q", added.Text)
		}

		// The list shows the new member; the code is single-use.
		e.say(masterToken, ownerTg, "owner", "/start")
		ownerMenu2 := e.expect(ownerTg, "Твои заведения", 3)
		e.press(masterToken, ownerTg, "owner", ownerMenu2, "\fv_open|")
		venueMenu2 := e.expect(ownerTg, "Выбери раздел:", 2)
		e.press(masterToken, ownerTg, "owner", venueMenu2, "\fv_staff")
		staff2 := e.expect(ownerTg, "Сотрудники «Кофейня Утро»", 2)
		if !e.hasButton(staff2, "\fv_s_rm|") {
			t.Fatal("the new member must offer removal")
		}
		found := false
		for _, b := range staff2.Buttons {
			if strings.Contains(b.Text, "@barista · admin") {
				found = true
			}
		}
		if !found {
			t.Fatalf("staff list lacks @barista: %+v", staff2.Buttons)
		}
		e.press(masterToken, ownerTg, "owner", staff2, "\fv_s_add")
		e.expect(ownerTg, "Попроси сотрудника отправить /join", 2)
		e.say(masterToken, ownerTg, "owner", code)
		e.expect(ownerTg, "Такого кода нет", 1)
		// The prompt stays armed for a retake; the owner bails out.
		e.say(masterToken, ownerTg, "owner", "/cancel")
		e.expect(ownerTg, "Готово, отменил", 1)

		// Barista is staff now: the child bot opens the operations menu.
		e.say(childToken, baristaTg, "barista", "/start")
		baristaMenu := e.expect(baristaTg, "ты его сотрудник", 1)
		if !e.hasButton(baristaMenu, "\fs_add") || !e.hasButton(baristaMenu, "\fs_redeem") {
			t.Fatalf("barista menu lacks the operations buttons: %+v", baristaMenu.Buttons)
		}
		for _, b := range baristaMenu.Buttons {
			if b.WebApp != nil {
				t.Fatal("the bot must not carry Mini App screens anymore")
			}
		}
	})

	t.Run("venue management through the master bot", func(t *testing.T) {
		e := e.forTest(t)

		// Add a reward through the master bot's menus.
		e.say(masterToken, ownerTg, "owner", "/start")
		ownerMenu := e.expect(ownerTg, "Твои заведения", 4)
		e.press(masterToken, ownerTg, "owner", ownerMenu, "\fv_open|")
		venueMenu := e.expect(ownerTg, "Выбери раздел:", 3)
		e.press(masterToken, ownerTg, "owner", venueMenu, "\fv_cat")
		catalog := e.expect(ownerTg, "Каталог «Кофейня Утро»", 1)
		if !e.hasButton(catalog, "\fv_reward|") {
			t.Fatal("the catalog screen must list rewards")
		}
		e.press(masterToken, ownerTg, "owner", catalog, "\fv_r_add")
		e.expect(ownerTg, "Как называется награда", 1)
		e.say(masterToken, ownerTg, "owner", "Раф")
		e.expect(ownerTg, "Сколько баллов стоит «Раф»", 1)
		e.say(masterToken, ownerTg, "owner", "40")
		e.expect(ownerTg, "Готово! «Раф» - 40 баллов", 1)
		if got := e.scalar(`select count(*)::text from rewards where tenant_id = $1 and title = 'Раф'`, e.tenantID()); got != "1" {
			t.Fatalf("reward was not created: %s", got)
		}

		// A reward opened from page 0 must be manageable: change its price.
		e.say(masterToken, ownerTg, "owner", "/start")
		ownerMenuR := e.expect(ownerTg, "Твои заведения", 5)
		e.press(masterToken, ownerTg, "owner", ownerMenuR, "\fv_open|")
		venueMenuR := e.expect(ownerTg, "Выбери раздел:", 4)
		e.press(masterToken, ownerTg, "owner", venueMenuR, "\fv_cat")
		catalog2 := e.expect(ownerTg, "Каталог «Кофейня Утро»", 2)
		e.press(masterToken, ownerTg, "owner", catalog2, "\fv_reward|")
		reward := e.expect(ownerTg, "Статус: активна", 1)
		e.press(masterToken, ownerTg, "owner", reward, "\fv_r_cost|")
		e.expect(ownerTg, "Новая цена для «Печенье»", 1)
		e.say(masterToken, ownerTg, "owner", "7")
		saved := e.expect(ownerTg, "Готово! «Печенье» - 7 баллов", 1)
		if got := e.scalar(`select cost_points::text from rewards where tenant_id = $1 and title = 'Печенье'`, e.tenantID()); got != "7" {
			t.Fatalf("cost edit did not stick: %s", got)
		}
		// Back to the catalog from the success screen, then to the venue.
		e.press(masterToken, ownerTg, "owner", saved, "\fv_cat_p|")
		catalog3 := e.expect(ownerTg, "Каталог «Кофейня Утро»", 3)
		marked := false
		for _, b := range catalog3.Buttons {
			if strings.Contains(b.Text, "Печенье · 7 баллов") {
				marked = true
			}
		}
		if !marked {
			t.Fatalf("the new price must show in the catalog: %+v", catalog3.Buttons)
		}
		e.press(masterToken, ownerTg, "owner", catalog3, "\fv_cat_back|")
		e.expect(ownerTg, "Выбери раздел:", 5)

		// Full deletion with confirmation: a reward nobody has bought yet.
		e.press(masterToken, ownerTg, "owner", venueMenuR, "\fv_cat")
		catalog4 := e.expect(ownerTg, "Каталог «Кофейня Утро»", 4)
		e.press(masterToken, ownerTg, "owner", catalog4, "\fv_r_add")
		e.expect(ownerTg, "Как называется награда", 2)
		e.say(masterToken, ownerTg, "owner", "Тест")
		e.expect(ownerTg, "Сколько баллов стоит «Тест»", 1)
		e.say(masterToken, ownerTg, "owner", "5")
		e.expect(ownerTg, "Готово! «Тест» - 5 баллов", 1)

		e.say(masterToken, ownerTg, "owner", "/start")
		ownerMenuD := e.expect(ownerTg, "Твои заведения", 6)
		e.press(masterToken, ownerTg, "owner", ownerMenuD, "\fv_open|")
		venueMenuD := e.expect(ownerTg, "Выбери раздел:", 6)
		e.press(masterToken, ownerTg, "owner", venueMenuD, "\fv_cat")
		catalog5 := e.expect(ownerTg, "Каталог «Кофейня Утро»", 5)
		e.press(masterToken, ownerTg, "owner", catalog5, "\fv_reward|") // the cheapest: Тест
		rewardD := e.expect(ownerTg, "Награда «Тест»", 1)
		e.press(masterToken, ownerTg, "owner", rewardD, "\fv_r_del|")
		confirm := e.expect(ownerTg, "Удалить награду «Тест»?", 1)
		e.press(masterToken, ownerTg, "owner", confirm, "\fv_r_del_ok|")
		e.expect(ownerTg, "Каталог «Кофейня Утро»", 6)
		if got := e.scalar(`select count(*)::text from rewards where tenant_id = $1 and title = 'Тест'`, e.tenantID()); got != "0" {
			t.Fatalf("reward was not deleted: %s", got)
		}

		// A reward clients already bought cannot be deleted.
		e.say(masterToken, ownerTg, "owner", "/start")
		ownerMenuI := e.expect(ownerTg, "Твои заведения", 7)
		e.press(masterToken, ownerTg, "owner", ownerMenuI, "\fv_open|")
		venueMenuI := e.expect(ownerTg, "Выбери раздел:", 7)
		e.press(masterToken, ownerTg, "owner", venueMenuI, "\fv_cat")
		catalog6 := e.expect(ownerTg, "Каталог «Кофейня Утро»", 7)
		e.press(masterToken, ownerTg, "owner", catalog6, "\fv_reward|") // the cheapest: Печенье
		rewardI := e.expect(ownerTg, "Награда «Печенье»", 1)
		e.press(masterToken, ownerTg, "owner", rewardI, "\fv_r_del|")
		confirmI := e.expect(ownerTg, "Удалить награду «Печенье»?", 1)
		e.press(masterToken, ownerTg, "owner", confirmI, "\fv_r_del_ok|")
		if got := e.scalar(`select count(*)::text from rewards where tenant_id = $1 and title = 'Печенье'`, e.tenantID()); got != "1" {
			t.Fatalf("an issued reward was deleted: %s", got)
		}

		// Stats through the master bot.
		e.say(masterToken, ownerTg, "owner", "/start")
		ownerMenu2 := e.expect(ownerTg, "Твои заведения", 8)
		e.press(masterToken, ownerTg, "owner", ownerMenu2, "\fv_open|")
		venueMenu2 := e.expect(ownerTg, "Выбери раздел:", 7)
		e.press(masterToken, ownerTg, "owner", venueMenu2, "\fv_stats")
		stats := e.expect(ownerTg, "Клиентов: 1", 1)
		if !strings.Contains(stats.Text, "Наград выдано за месяц: 1") {
			t.Fatalf("stats = %q", stats.Text)
		}

		// The new reward is visible to clients at once.
		e.say(childToken, clientTg, "maria", "/start")
		menu := e.expectButton(clientTg, "🎁 Каталог")
		e.press(childToken, clientTg, "maria", menu, "\fc_cat")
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
		e.say(childToken, clientTg, "maria", "/start")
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
		e.expectButton(clientTg, "🎁 Каталог")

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
