// Package child implements the chat of one venue bot: the client's loyalty
// card, the reward catalog and purchases, and the staff commands to accrue
// and hand out rewards.
package child

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/loyalty"
)

// handlerTimeout bounds every DB/Telegram call made from handlers:
// telebot runs handlers in goroutines without a request context.
const handlerTimeout = 15 * time.Second

// Loyalty is the domain surface the chat needs; *loyalty.Service satisfies it.
type Loyalty interface {
	Member(ctx context.Context, tenantID, tgID int64) (loyalty.Member, bool, error)
	RegisterClient(ctx context.Context, tenantID, tgID int64, username string) (gen.Client, error)
	ClientByTgID(ctx context.Context, tenantID, tgID int64) (gen.Client, error)
	Accrue(ctx context.Context, p loyalty.AccrueParams) (loyalty.Accrual, error)
	Rewards(ctx context.Context, tenantID int64) ([]gen.Reward, error)
	Reward(ctx context.Context, tenantID, rewardID int64) (gen.Reward, error)
	Issue(ctx context.Context, tenantID, clientID, rewardID int64) (loyalty.Redemption, error)
	Redeem(ctx context.Context, tenantID int64, code string, memberID int64) (loyalty.Redemption, error)
	Redemptions(ctx context.Context, tenantID, clientID int64) ([]loyalty.Redemption, error)
	History(ctx context.Context, tenantID, clientID int64, limit int32) ([]gen.PointEvent, error)
	Scan(ctx context.Context, tenantID int64, code string, memberID int64, source string) (loyalty.ScanResult, error)
	CreateInvite(ctx context.Context, tenantID, tgID int64, username string) (loyalty.Invite, error)
}

// Store reads tenant rows; *gen.Queries satisfies it.
type Store interface {
	GetTenant(ctx context.Context, id int64) (gen.Tenant, error)
}

// Deps wires one child bot.
type Deps struct {
	TenantID int64
	// Token is the bot token in clear; it is never logged.
	Token string
	// APIURL overrides the Telegram Bot API base URL (empty: public API).
	APIURL  string
	Client  *http.Client
	Loyalty Loyalty
	Store   Store
	// WebhookBaseURL is the public base URL of this instance; it links to
	// the privacy policy from the client greeting.
	WebhookBaseURL string
	Logger         *slog.Logger
}

// Service owns one venue bot. It satisfies bot.Processor.
type Service struct {
	bot  *tele.Bot
	deps Deps
}

// New builds the bot, registers its handlers and its command menu.
func New(d Deps) (*Service, error) {
	b, err := tele.NewBot(tele.Settings{
		Token:  d.Token,
		URL:    d.APIURL,
		Client: d.Client,
		// User content (usernames, reward titles) must not be parsed as markup.
		ParseMode: tele.ModeDefault,
		OnError: func(err error, _ tele.Context) {
			d.Logger.Error("child handler error", "tenant_id", d.TenantID, "err", bot.Redact(err, d.Token))
		},
	})
	if err != nil {
		return nil, bot.Redact(fmt.Errorf("create child bot: %w", err), d.Token)
	}

	s := &Service{bot: b, deps: d}

	b.Handle("/start", s.onStart)
	b.Handle("/help", s.onHelp)
	b.Handle("/card", s.onCard)
	b.Handle("/catalog", s.onCatalog)
	b.Handle("/balance", s.onBalance)
	b.Handle("/add", s.onAdd)
	b.Handle("/redeem", s.onRedeem)
	b.Handle("/join", s.onJoin)
	b.Handle("/panel", s.onPanel)

	for _, btn := range []tele.Btn{btnMenuCard, btnMenuCatalog, btnMenuBalance} {
		b.Handle(&btn, s.onMenu)
	}
	b.Handle(&btnHome, s.onHome)
	b.Handle(&btnBuy, s.onBuyPrompt)
	b.Handle(&btnBuyOK, s.onBuyConfirm)
	b.Handle(&btnBuyNo, s.onHome)

	if err := b.SetCommands(commands()); err != nil {
		d.Logger.Warn("set child bot commands", "tenant_id", d.TenantID, "err", bot.Redact(err, d.Token))
	}
	return s, nil
}

func commands() []tele.Command {
	return []tele.Command{
		{Text: "start", Description: "Меню"},
		{Text: "card", Description: "Моя карта с QR-кодом"},
		{Text: "catalog", Description: "Каталог наград"},
		{Text: "balance", Description: "Мои баллы"},
		{Text: "panel", Description: "Панель управления и сканер"},
		{Text: "help", Description: "Как пользоваться"},
	}
}

// ProcessUpdate satisfies bot.Processor.
func (s *Service) ProcessUpdate(upd tele.Update) { s.bot.ProcessUpdate(upd) }

// user is the Telegram account behind an update.
type user struct {
	ID       int64
	Username string
}

func senderOf(c tele.Context) (user, bool) {
	s := c.Sender()
	if s == nil || s.ID == 0 {
		return user{}, false
	}
	return user{ID: s.ID, Username: s.Username}, true
}

// reply is what a flow decided to send; handlers only deliver it.
type reply struct {
	Text  string
	KB    *tele.ReplyMarkup
	Photo []byte // PNG with a QR code, sent with Text as caption
}

// deliver sends a reply. Button presses are acknowledged first so the
// client stops showing the spinner.
func deliver(c tele.Context, r reply, err error) error {
	if err != nil {
		return err
	}
	if c.Callback() != nil {
		if err := c.Respond(); err != nil {
			return err
		}
	}
	attrs := make([]interface{}, 0, 1)
	if r.KB != nil {
		attrs = append(attrs, r.KB)
	}
	if len(r.Photo) > 0 {
		return c.Send(&tele.Photo{File: tele.FromReader(bytes.NewReader(r.Photo)), Caption: r.Text}, attrs...)
	}
	return c.Send(r.Text, attrs...)
}

func handlerCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), handlerTimeout)
}

func (s *Service) onStart(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.start(ctx, u, c.Data())
	return deliver(c, r, err)
}

func (s *Service) onHelp(c tele.Context) error {
	return c.Send(textHelp)
}

func (s *Service) onCard(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.card(ctx, u)
	return deliver(c, r, err)
}

func (s *Service) onCatalog(c tele.Context) error {
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.catalog(ctx)
	return deliver(c, r, err)
}

func (s *Service) onBalance(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.balance(ctx, u)
	return deliver(c, r, err)
}

// onAdd accrues a point to the client behind the typed card code.
func (s *Service) onAdd(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.staffScan(ctx, u, c.Data(), loyalty.CardPrefix, loyalty.SourceManual)
	return deliver(c, r, err)
}

// onRedeem confirms the reward behind the typed redemption code.
func (s *Service) onRedeem(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.staffScan(ctx, u, c.Data(), loyalty.RedemptionPrefix, loyalty.SourceManual)
	return deliver(c, r, err)
}

func (s *Service) onJoin(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.join(ctx, u)
	return deliver(c, r, err)
}

func (s *Service) onMenu(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	var r reply
	var err error
	switch c.Callback().Unique {
	case btnMenuCard.Unique:
		r, err = s.card(ctx, u)
	case btnMenuBalance.Unique:
		r, err = s.balance(ctx, u)
	default:
		r, err = s.catalog(ctx)
	}
	return deliver(c, r, err)
}

// onHome returns a client to the main menu.
func (s *Service) onHome(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	tenant, err := s.tenant(ctx)
	if err != nil {
		return err
	}
	r, err := s.home(ctx, tenant, u)
	return deliver(c, r, err)
}

func (s *Service) onBuyPrompt(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.buyPrompt(ctx, u, c.Data())
	return deliver(c, r, err)
}

func (s *Service) onBuyConfirm(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.buyConfirm(ctx, u, c.Data())
	return deliver(c, r, err)
}

// onPanel opens the Mini Apps: the owner gets the panel and the scanner,
// other staff the scanner alone.
func (s *Service) onPanel(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	member, isStaff, err := s.deps.Loyalty.Member(ctx, s.deps.TenantID, u.ID)
	if err != nil {
		return fmt.Errorf("lookup member: %w", err)
	}
	if !isStaff {
		return c.Send(textPanelForClients)
	}
	tenant, err := s.tenant(ctx)
	if err != nil {
		return err
	}

	base := s.deps.WebhookBaseURL + "/app/" + tenant.WebhookPath
	kb := &tele.ReplyMarkup{}
	scanner := tele.Btn{Text: "Сканер QR-кодов", WebApp: &tele.WebApp{URL: base + "/scanner/"}}
	if member.Role == loyalty.RoleOwner {
		kb.Inline(kb.Row(tele.Btn{Text: "Панель управления", WebApp: &tele.WebApp{URL: base + "/admin/"}}, scanner))
	} else {
		kb.Inline(kb.Row(scanner))
	}
	return c.Send(textPanel, kb)
}

// deepLink builds the URL printed in QR codes: opening it sends
// "/start <code>" to this bot.
func deepLink(tenant gen.Tenant, code string) string {
	return fmt.Sprintf("https://t.me/%s?start=%s", tenant.Username, code)
}

func parseID(s string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return id, err == nil && id > 0
}

// clientName renders a client for staff-facing messages: "@username",
// or an opaque id when the client has no username.
func clientName(c gen.Client) string {
	if c.Username != nil && *c.Username != "" {
		return "@" + *c.Username
	}
	return fmt.Sprintf("клиент #%d", c.ID)
}
