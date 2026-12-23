// Package child implements the chat of one venue bot: the client's loyalty
// card, the reward catalog and purchases, and the staff menu to accrue
// and hand out rewards.
package child

import (
	"bytes"
	"context"
	"errors"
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
	Rewards(ctx context.Context, tenantID int64) ([]gen.Reward, error)
	Reward(ctx context.Context, tenantID, rewardID int64) (gen.Reward, error)
	Issue(ctx context.Context, tenantID, clientID, rewardID int64) (loyalty.Redemption, error)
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
	// WebhookBaseURL is the public base URL of this instance; it opens the
	// scanner Mini App and links the privacy policy.
	WebhookBaseURL string
	Logger         *slog.Logger
}

// Service owns one venue bot. It satisfies bot.Processor.
type Service struct {
	bot   *tele.Bot
	deps  Deps
	pend  *pending
	modes *modes
	win   *windows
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

	s := &Service{bot: b, deps: d, pend: newPending(), modes: newModes(), win: newWindows()}

	b.Handle("/start", s.onStart)
	b.Handle("/join", s.onJoin)

	// Navigation and screens.
	for _, btn := range []tele.Btn{
		btnCard, btnCatalog, btnBalance, btnHelp,
		btnStaffAdd, btnStaffRedeem, btnStaffClient, btnStaffMode, btnStaffHelp,
	} {
		b.Handle(&btn, s.onScreen)
	}
	b.Handle(&btnHome, s.onHome)
	b.Handle(&btnCancel, s.onCancelPending)
	b.Handle(&btnCatPage, s.onCatalogPage)
	b.Handle(&btnBuy, s.onBuyPrompt)
	b.Handle(&btnBuyOK, s.onBuyConfirm)
	b.Handle(&btnBuyNo, s.onBuyPrompt)

	// Free text serves the pending staff prompts.
	b.Handle(tele.OnText, s.onText)

	// The pager's "page / pages" button is a label: acknowledge silently.
	noop := tele.Btn{Unique: "noop"}
	b.Handle(&noop, func(c tele.Context) error { return c.Respond() })

	if err := b.SetCommands([]tele.Command{{Text: "start", Description: "Меню"}}); err != nil {
		d.Logger.Warn("set child bot commands", "tenant_id", d.TenantID, "err", bot.Redact(err, d.Token))
	}
	return s, nil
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

// reply is what a screen builder decided to show; show renders it.
// Photo screens are transient fresh messages; every text screen edits the
// single menu window of the chat.
type reply struct {
	Text  string
	KB    *tele.ReplyMarkup
	Photo []byte
}

// show renders a reply. Callbacks acknowledge the spinner first. Text
// screens edit the window in place; a callback on a transient screen
// removes it and reuses the window. Commands stay visible, typed input
// is consumed.
func (s *Service) show(c tele.Context, r reply, err error) error {
	if err != nil {
		return err
	}
	chat := c.Chat()
	if chat == nil {
		return nil
	}
	attrs := make([]interface{}, 0, 1)
	if r.KB != nil {
		attrs = append(attrs, r.KB)
	}

	// Photo screens never become the window.
	if len(r.Photo) > 0 {
		if c.Callback() != nil {
			if err := c.Respond(); err != nil {
				return err
			}
		}
		_, serr := s.bot.Send(chat, &tele.Photo{File: tele.FromReader(bytes.NewReader(r.Photo)), Caption: r.Text}, attrs...)
		return bot.Redact(serr, s.deps.Token)
	}

	isCommand := false
	if m := c.Message(); m != nil && strings.HasPrefix(m.Text, "/") {
		isCommand = true
	}

	if c.Callback() != nil {
		if err := c.Respond(); err != nil {
			return err
		}
		pressed := int64(0)
		if m := c.Message(); m != nil {
			pressed = int64(m.ID)
		}
		id, hasWin := s.win.get(chat.ID)
		if hasWin && pressed != 0 && pressed != id {
			_ = c.Delete() // the transient screen goes away
		} else if pressed != 0 {
			if eerr := c.Edit(r.Text, attrs...); eerr == nil {
				s.win.set(chat.ID, pressed)
				return nil
			} else if isNotModified(eerr) {
				return nil
			} else if !isGone(eerr) {
				return bot.Redact(eerr, s.deps.Token)
			}
		}
		if id, ok := s.win.get(chat.ID); ok && s.editWindow(chat.ID, id, r.Text, attrs) {
			return nil
		}
	} else {
		// A plain message: re-render the window in place when there is one.
		if id, ok := s.win.get(chat.ID); ok && s.editWindow(chat.ID, id, r.Text, attrs) {
			if !isCommand {
				_ = c.Delete() // consume typed input
			}
			return nil
		}
	}

	// No window (or it is gone): start a fresh one.
	if !isCommand {
		_ = c.Delete()
	}
	m, serr := s.bot.Send(chat, r.Text, attrs...)
	if serr == nil && m != nil {
		s.win.set(chat.ID, int64(m.ID))
	}
	return bot.Redact(serr, s.deps.Token)
}

// editWindow re-renders the chat's menu window in place. It reports whether
// the screen landed; the caller falls back to a fresh message otherwise.
func (s *Service) editWindow(chatID, id int64, text string, attrs []interface{}) bool {
	msg := tele.StoredMessage{MessageID: strconv.FormatInt(id, 10), ChatID: chatID}
	if _, eerr := s.bot.Edit(msg, text, attrs...); eerr == nil {
		return true
	} else if isNotModified(eerr) {
		return true
	} else if isGone(eerr) {
		return false
	}
	// Unexpected edit failure: a fresh message is still better than a broken chat.
	return false
}

// isNotModified reports a no-op edit: the screen is already on display.
func isNotModified(err error) bool {
	return strings.Contains(err.Error(), "message is not modified")
}

// isGone reports edit failures where the referenced message cannot become
// a text screen at all (a photo, deleted, too old): falling back to a
// fresh message is the right move.
func isGone(err error) bool {
	msg := err.Error()
	for _, frag := range []string{
		"message to edit not found",
		"there is no text in the message to edit",
		"message can't be edited",
		"MESSAGE_ID_INVALID",
	} {
		if strings.Contains(msg, frag) {
			return true
		}
	}
	return false
}

func handlerCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), handlerTimeout)
}

// onStart greets by role and answers deep-link payloads (scanned QRs).
func (s *Service) onStart(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.startReply(ctx, u, strings.TrimSpace(c.Data()))
	return s.show(c, r, err)
}

// onHome rebuilds the role's main menu.
func (s *Service) onHome(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.homeReply(ctx, u)
	return s.show(c, r, err)
}

// onScreen dispatches the menu buttons that need no arguments.
func (s *Service) onScreen(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	var r reply
	var err error
	switch c.Callback().Unique {
	case btnCard.Unique:
		r, err = s.cardReply(ctx, u)
	case btnCatalog.Unique:
		r, err = s.catalogReply(ctx, 0)
	case btnBalance.Unique:
		r, err = s.balanceReply(ctx, u)
	case btnHelp.Unique:
		r = reply{Text: textHelp, KB: homeKB()}
	case btnStaffAdd.Unique:
		r, err = s.staffCodeReply(ctx, u, pendingAdd)
	case btnStaffRedeem.Unique:
		r, err = s.staffCodeReply(ctx, u, pendingRedeem)
	case btnStaffClient.Unique:
		tenant, terr := s.tenant(ctx)
		if terr != nil {
			return terr
		}
		s.modes.set(u.ID, true)
		r, err = s.clientHome(ctx, tenant, u, true)
	case btnStaffMode.Unique:
		s.modes.set(u.ID, false)
		tenant, terr := s.tenant(ctx)
		if terr != nil {
			return terr
		}
		r = s.staffHome(tenant)
	case btnStaffHelp.Unique:
		r = reply{Text: textStaffHelp, KB: homeKB()}
	default:
		return nil
	}
	return s.show(c, r, err)
}

// onCatalogPage renders a catalog page; it also serves the "back to
// catalog" buttons of the buy screens.
func (s *Service) onCatalogPage(c tele.Context) error {
	ctx, cancel := handlerCtx()
	defer cancel()
	page := 0
	if c.Data() != "" {
		if n, err := strconv.Atoi(c.Data()); err == nil {
			page = n
		}
	}
	r, err := s.catalogReply(ctx, page)
	return s.show(c, r, err)
}

// onBuyPrompt shows the confirmation for one reward.
func (s *Service) onBuyPrompt(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.buyPromptReply(ctx, u, c.Data())
	return s.show(c, r, err)
}

// onBuyConfirm withdraws the points and issues the redemption QR.
func (s *Service) onBuyConfirm(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.buyConfirmReply(ctx, u, c.Data())
	return s.show(c, r, err)
}

// onCancelPending disarms a pending code prompt.
func (s *Service) onCancelPending(c tele.Context) error {
	if u, ok := senderOf(c); ok {
		s.pend.clear(u.ID)
	}
	r := reply{Text: textPendingOff, KB: homeKB()}
	return s.show(c, r, nil)
}

// onText serves the pending code prompts; text without a pending action
// (and unknown commands) is ignored, as it was before the menus.
func (s *Service) onText(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	if s.pend.get(u.ID) == "" {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.staffTextReply(ctx, u, c.Message().Text)
	return s.show(c, r, err)
}

// onJoin issues the invite code for a staff candidate.
func (s *Service) onJoin(c tele.Context) error {
	u, ok := senderOf(c)
	if !ok {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()
	r, err := s.joinReply(ctx, u)
	return s.show(c, r, err)
}

func (s *Service) tenant(ctx context.Context) (gen.Tenant, error) {
	t, err := s.deps.Store.GetTenant(ctx, s.deps.TenantID)
	if err != nil {
		return gen.Tenant{}, fmt.Errorf("get tenant: %w", err)
	}
	return t, nil
}

// deepLink builds the URL printed in QR codes: scanning it with the phone
// camera opens this bot with the code as the /start payload.
func deepLink(tenant gen.Tenant, code string) string {
	return fmt.Sprintf("https://t.me/%s?start=%s", tenant.Username, code)
}

func parseID(s string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return id, err == nil && id > 0
}

// client returns the sender's client card, registering them if needed.
func (s *Service) client(ctx context.Context, u user) (gen.Client, error) {
	c, err := s.deps.Loyalty.ClientByTgID(ctx, s.deps.TenantID, u.ID)
	if errors.Is(err, loyalty.ErrNotFound) {
		c, err = s.deps.Loyalty.RegisterClient(ctx, s.deps.TenantID, u.ID, u.Username)
	}
	if err != nil {
		return gen.Client{}, fmt.Errorf("load client: %w", err)
	}
	return c, nil
}

// clientName renders a client for staff-facing messages: "@username",
// or an opaque id when the client has no username.
func clientName(c gen.Client) string {
	if c.Username != nil && *c.Username != "" {
		return "@" + *c.Username
	}
	return fmt.Sprintf("клиент #%d", c.ID)
}
