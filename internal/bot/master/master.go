// Package master implements the platform master bot: it onboards owners,
// provisions child loyalty bots and serves as the owner's control center
// for catalogs, staff and stats of every venue.
package master

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	tele "gopkg.in/telebot.v3"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/loyalty"
	"github.com/Uikola/bonusly/internal/tenants"
	"github.com/Uikola/bonusly/internal/tgx"
)

// handlerTimeout bounds every DB/Telegram call made from handlers:
// telebot runs handlers in goroutines without a request context.
const handlerTimeout = 15 * time.Second

// Deps wires the master bot.
type Deps struct {
	// Client is the shared HTTP client (with SOCKS5 proxy if configured).
	Client *http.Client
	// Token is the master bot token.
	Token string
	// APIURL overrides the Telegram Bot API base URL (empty: public API).
	APIURL string
	// Queries is the sqlc query set over the pool.
	Queries *gen.Queries
	// Tenants provisions child tenants.
	Tenants *tenants.Service
	// AttachChild starts the child bot of a freshly created tenant.
	AttachChild func(ctx context.Context, tenantID int64) error
	// Loyalty serves venue management: rewards, members, stats.
	Loyalty *loyalty.Service
	// Billing serves /pay and the operator commands; nil disables them.
	Billing Billing
	// PaymentDetails tells owners how to pay (config PAYMENT_DETAILS).
	PaymentDetails string
	// PlatformAdminID is the Telegram id allowed to run operator commands.
	PlatformAdminID int64
	// LegalBaseURL is the public base URL of the offer and privacy pages.
	LegalBaseURL string
	// Logger receives handler and lifecycle logs.
	Logger *slog.Logger
}

// Service owns the master bot and its flows. It satisfies bot.Processor.
type Service struct {
	bot         *tele.Bot
	token       string
	q           *gen.Queries
	tenants     *tenants.Service
	attachChild func(ctx context.Context, tenantID int64) error
	loyalty     *loyalty.Service
	billing     Billing
	win         *windows

	paymentDetails  string
	platformAdminID int64
	legalBase       string
	logger          *slog.Logger
}

// New builds the master bot and registers its handlers.
func New(d Deps) (*Service, error) {
	b, err := tele.NewBot(tele.Settings{
		Token:  d.Token,
		URL:    d.APIURL,
		Client: d.Client,
		// User content (bot usernames, titles) must not be parsed as markup.
		ParseMode: tele.ModeDefault,
		OnError: func(err error, c tele.Context) {
			d.Logger.Error("master handler error", "err", bot.Redact(err, d.Token))
		},
	})
	if err != nil {
		return nil, bot.Redact(fmt.Errorf("create master bot: %w", err), d.Token)
	}

	s := &Service{
		bot:             b,
		token:           d.Token,
		q:               d.Queries,
		tenants:         d.Tenants,
		attachChild:     d.AttachChild,
		loyalty:         d.Loyalty,
		billing:         d.Billing,
		win:             newWindows(),
		paymentDetails:  d.PaymentDetails,
		platformAdminID: d.PlatformAdminID,
		legalBase:       d.LegalBaseURL,
		logger:          d.Logger,
	}

	b.Handle("/start", s.onStart)
	b.Handle("/cancel", s.onCancel)
	b.Handle("/help", s.onHelp)
	b.Handle("/pay", s.onPay)
	b.Handle(&btnConsent, s.onConsent)
	b.Handle(&btnNewBot, s.onNewBot)
	b.Handle(&btnOnboardSkip, s.onOnboardCancel)
	b.Handle(&btnOwnerPay, s.onPay)
	b.Handle(&btnPayClaim, s.onPayClaim)
	b.Handle(&btnPayDone, s.onPayDone)

	// Owner menus.
	b.Handle(&btnVenueOpen, s.onVenueOpen)
	b.Handle(&btnVenueBack, s.onOwnerMenu)
	b.Handle(&btnVenueCat, s.onVenueCatalog)
	b.Handle(&btnVenueStaf, s.onVenueStaff)
	b.Handle(&btnVenueStat, s.onVenueStats)
	b.Handle(&btnVenueLink, s.onVenueLink)
	b.Handle(&btnCatPage, s.onCatalogPage)
	b.Handle(&btnCatBack, s.onVenueOpen)
	b.Handle(&btnRewardOpen, s.onRewardOpen)
	b.Handle(&btnRewardAdd, s.onRewardAdd)
	b.Handle(&btnRewardName, s.onRewardName)
	b.Handle(&btnRewardCost, s.onRewardCost)
	b.Handle(&btnRewardDel, s.onRewardDelete)
	b.Handle(&btnRewardDelOK, s.onRewardDeleteOK)
	b.Handle(&btnStaffAdd, s.onStaffAdd)
	b.Handle(&btnStaffRm, s.onStaffRemove)
	b.Handle(&btnEditCancel, s.onEditCancel)

	// Operator menus.
	b.Handle(&btnAdminMenu, s.onAdminMenu)
	b.Handle(&btnAdminList, s.onAdminList)
	b.Handle(&btnAdminAct, s.onAdminActivate)
	b.Handle(&btnAdminSusp, s.onAdminSuspend)

	// Labels without action.
	b.Handle(&btnNoop, func(c tele.Context) error { return c.Respond() })

	if s.billing != nil && d.PlatformAdminID != 0 {
		b.Handle("/tenants", s.onTenants)
		b.Handle("/activate", s.onActivate)
		b.Handle("/suspend", s.onSuspend)
	}
	b.Handle(tele.OnText, s.onText)

	return s, nil
}

// Bot exposes the underlying telebot instance.
func (s *Service) Bot() *tele.Bot { return s.bot }

// Commands lists the master bot's command menu, in setMyCommands order.
func Commands() []tgx.BotCommand {
	return []tgx.BotCommand{
		{Command: "start", Description: "Меню"},
		{Command: "pay", Description: "Подписка и оплата"},
		{Command: "help", Description: "Как пользоваться"},
		{Command: "cancel", Description: "Прервать текущее действие"},
	}
}

// ProcessUpdate satisfies bot.Processor.
func (s *Service) ProcessUpdate(upd tele.Update) { s.bot.ProcessUpdate(upd) }

// show renders a screen through the single menu window of the chat:
// text screens edit it in place, callbacks on transient screens remove
// them and reuse the window. Commands stay visible, typed input is
// consumed.
func (s *Service) show(c tele.Context, text string, kb *tele.ReplyMarkup) error {
	chat := c.Chat()
	if chat == nil {
		return nil
	}
	attrs := make([]interface{}, 0, 1)
	if kb != nil {
		attrs = append(attrs, kb)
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
			if eerr := c.Edit(text, attrs...); eerr == nil {
				s.win.set(chat.ID, pressed)
				return nil
			} else if isNotModified(eerr) {
				return nil
			} else if !isGone(eerr) {
				return bot.Redact(eerr, s.token)
			}
		}
		if id, ok := s.win.get(chat.ID); ok && s.editWindow(chat.ID, id, text, attrs) {
			return nil
		}
	} else {
		// A plain message: re-render the window in place when there is one.
		if id, ok := s.win.get(chat.ID); ok && s.editWindow(chat.ID, id, text, attrs) {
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
	m, serr := s.bot.Send(chat, text, attrs...)
	if serr == nil && m != nil {
		s.win.set(chat.ID, int64(m.ID))
	}
	return bot.Redact(serr, s.token)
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

func (s *Service) onStart(c tele.Context) error {
	return s.ownerMenu(c)
}

// ownerMenu shows the venues of the sender, the new-bot button and, for
// the platform operator, the operator entry. An unfinished onboarding
// takes priority.
func (s *Service) ownerMenu(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	state, err := s.stateOf(ctx, uid)
	if err != nil {
		return err
	}
	if state != nil {
		return s.prompt(c, *state)
	}

	owned, err := s.q.ListTenantsByOwner(ctx, uid)
	if err != nil {
		return fmt.Errorf("list owner tenants: %w", err)
	}
	if len(owned) == 0 {
		if err := s.saveState(ctx, uid, State{Step: StepConsent}); err != nil {
			return err
		}
		return s.show(c, textOffer, consentKB(s.legalBase))
	}
	text := fmt.Sprintf(textOwnerMenu, len(owned))
	if len(owned) > maxOwnerRows {
		text += fmt.Sprintf(textOwnerMenuMore, maxOwnerRows)
	}
	return s.show(c, text, ownerMenuKB(owned, s.isOperator(uid)))
}

// onOwnerMenu is the "back" button of every management screen.
func (s *Service) onOwnerMenu(c tele.Context) error { return s.ownerMenu(c) }

func (s *Service) onHelp(c tele.Context) error {
	return s.show(c, textHelp, nil)
}

// onNewBot starts a fresh onboarding from the owner menu.
func (s *Service) onNewBot(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	state, err := s.stateOf(ctx, uid)
	if err != nil {
		return err
	}
	if err := c.Respond(); err != nil {
		return err
	}
	if state != nil {
		return s.prompt(c, *state)
	}
	if err := s.saveState(ctx, uid, State{Step: StepConsent}); err != nil {
		return err
	}
	return s.show(c, textOffer, consentKB(s.legalBase))
}

// onOnboardCancel aborts the onboarding and returns to the owner's menu
// (or a clean slate when there are no venues yet).
func (s *Service) onOnboardCancel(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	if err := c.Respond(); err != nil {
		return err
	}
	if err := s.q.DeleteOnboardingState(ctx, uid); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("delete onboarding state: %w", err)
	}
	owned, err := s.q.ListTenantsByOwner(ctx, uid)
	if err != nil {
		return fmt.Errorf("list owner tenants: %w", err)
	}
	if len(owned) == 0 {
		return s.show(c, textCancelDone, nil)
	}
	text := fmt.Sprintf(textOwnerMenu, len(owned))
	return s.show(c, text, ownerMenuKB(owned, s.isOperator(uid)))
}

func (s *Service) onCancel(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	if err := s.q.DeleteOnboardingState(ctx, uid); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("delete onboarding state: %w", err)
	}
	return s.show(c, textCancelDone, nil)
}

func (s *Service) onConsent(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	state, err := s.stateOf(ctx, uid)
	if err != nil {
		return err
	}
	if state == nil || state.Step != StepConsent {
		// Stale button: silently acknowledge.
		return c.Respond()
	}

	if err := s.q.UpsertOwnerConsent(ctx, gen.UpsertOwnerConsentParams{TgID: uid, OfferVersion: OfferVersion}); err != nil {
		s.logger.Error("record consent", "err", err)
		return s.show(c, textGenericError, nil)
	}

	state.Step = StepAwaitToken
	if err := s.saveState(ctx, uid, *state); err != nil {
		return err
	}
	if err := c.Respond(); err != nil {
		return err
	}
	return c.Edit(textTokenIntro, botfatherKB())
}

func (s *Service) onText(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	state, err := s.stateOf(ctx, uid)
	if err != nil {
		return err
	}
	if state == nil {
		return s.show(c, textNoStart, nil)
	}

	switch state.Step {
	case StepConsent:
		return s.show(c, textOfferReminder, consentKB(s.legalBase))
	case StepAwaitToken:
		return s.handleToken(ctx, c, uid, *state)
	case StepAwaitTitle:
		return s.handleTitle(ctx, c, uid, *state)
	case StepAwaitRewards:
		return s.handleReward(ctx, c, uid, *state)
	case StepRewardTitle:
		return s.handleRewardTitle(ctx, c, uid, *state)
	case StepRewardCost:
		return s.handleRewardCost(ctx, c, uid, *state)
	case StepStaffCode:
		return s.handleStaffCode(ctx, c, uid, *state)
	default:
		return s.show(c, textUnknown, nil)
	}
}

func (s *Service) handleToken(ctx context.Context, c tele.Context, uid int64, state State) error {
	token, ok := parseToken(c.Message().Text)
	if !ok {
		return s.show(c, textTokenInvalid, nil)
	}

	tenant, err := s.tenants.Create(ctx, tenants.CreateParams{
		Token:         token,
		OwnerID:       uid,
		OwnerUsername: c.Sender().Username,
	})
	switch {
	case errors.Is(err, tenants.ErrMasterToken):
		return s.show(c, textTokenMaster, nil)
	case errors.Is(err, tenants.ErrDuplicateBot):
		return s.show(c, textTokenDuplicate, nil)
	case err != nil:
		s.logger.Error("create tenant", "err", err)
		return s.show(c, textTokenFailed, nil)
	}

	if err := s.attach(ctx, tenant.ID); err != nil {
		s.logger.Error("attach child bot", "tenant_id", tenant.ID, "err", err)
		if derr := s.tenants.Delete(ctx, tenant.ID); derr != nil {
			s.logger.Error("roll back tenant", "tenant_id", tenant.ID, "err", derr)
		}
		return s.show(c, textTokenFailed, nil)
	}

	state.TenantID = tenant.ID
	state.Username = tenant.Username
	state.Step = StepAwaitTitle
	if err := s.saveState(ctx, uid, state); err != nil {
		return err
	}
	return s.show(c, fmt.Sprintf(textTitleIntro, tenant.Username), onboardCancelKB())
}

func (s *Service) handleTitle(ctx context.Context, c tele.Context, uid int64, state State) error {
	title, ok := validateTitle(c.Message().Text)
	if !ok {
		return s.show(c, textTitleInvalid, nil)
	}
	if err := s.tenants.UpdateTitle(ctx, state.TenantID, title); err != nil {
		s.logger.Error("update tenant title", "err", err)
		return s.show(c, textGenericError, nil)
	}

	state.Step = StepAwaitRewards
	if err := s.saveState(ctx, uid, state); err != nil {
		return err
	}
	return s.show(c, textRewardIntro, onboardCancelKB())
}

func (s *Service) handleReward(ctx context.Context, c tele.Context, uid int64, state State) error {
	text := c.Message().Text
	if isDone(text) {
		if state.Collected == 0 {
			return s.show(c, textRewardsEmpty, nil)
		}
		if err := s.q.DeleteOnboardingState(ctx, uid); err != nil {
			s.logger.Error("delete onboarding state", "err", err)
			return s.show(c, textGenericError, nil)
		}
		return s.show(c, fmt.Sprintf(textDone, state.Username, state.Collected), nil)
	}

	if state.Collected >= maxRewards {
		return s.show(c, textRewardsLimit, nil)
	}
	title, cost, ok := parseRewardLine(text)
	if !ok {
		return s.show(c, textRewardInvalid, nil)
	}
	if _, err := s.q.CreateReward(ctx, gen.CreateRewardParams{
		TenantID:   state.TenantID,
		Title:      title,
		CostPoints: cost,
	}); err != nil {
		s.logger.Error("create reward", "err", err)
		return s.show(c, textGenericError, nil)
	}

	state.Collected++
	state.Step = StepAwaitRewards
	if err := s.saveState(ctx, uid, state); err != nil {
		return err
	}
	if state.Collected >= maxRewards {
		return s.show(c, fmt.Sprintf(textRewardAcceptedLast, state.Collected, maxRewards), nil)
	}
	return s.show(c, fmt.Sprintf(textRewardAccepted, state.Collected, maxRewards), nil)
}

// handleRewardTitle stores the title of a new or edited reward and moves
// on to its cost.
func (s *Service) handleRewardTitle(ctx context.Context, c tele.Context, uid int64, state State) error {
	title, ok := validateTitle(c.Message().Text)
	if !ok {
		return s.show(c, textTitleInvalid, nil)
	}
	state.RewardT = title
	state.Step = StepRewardCost
	if err := s.saveState(ctx, uid, state); err != nil {
		return err
	}
	if state.RewardID == 0 {
		return s.show(c, fmt.Sprintf(textRewardCostIntro, title), nil)
	}
	return s.show(c, fmt.Sprintf(textRewardCostEdit, title), nil)
}

// handleRewardCost parses the cost and applies the whole edit.
func (s *Service) handleRewardCost(ctx context.Context, c tele.Context, uid int64, state State) error {
	cost, err := parseCost(c.Message().Text)
	if err != nil {
		return s.show(c, textCostInvalid, nil)
	}

	var reward gen.Reward
	if state.RewardID == 0 {
		reward, err = s.loyalty.CreateReward(ctx, state.TenantID, state.RewardT, cost)
	} else {
		reward, err = s.loyalty.UpdateReward(ctx, state.TenantID, state.RewardID,
			loyalty.RewardInput{Title: &state.RewardT, CostPoints: &cost})
	}
	if err != nil {
		s.logger.Error("apply reward", "tenant_id", state.TenantID, "err", err)
		return s.show(c, textGenericError, nil)
	}

	if err := s.q.DeleteOnboardingState(ctx, uid); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.logger.Error("delete onboarding state", "err", err)
		return s.show(c, textGenericError, nil)
	}
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(kb.Data("◀️ К каталогу", btnCatPage.Unique, argID(state.TenantID), "0")))
	return s.show(c, fmt.Sprintf(textRewardSaved, reward.Title, points(reward.CostPoints)), kb)
}

// handleStaffCode approves an invite shown by the candidate.
func (s *Service) handleStaffCode(ctx context.Context, c tele.Context, uid int64, state State) error {
	code := normalizeCode(c.Message().Text)
	member, err := s.loyalty.ApproveInvite(ctx, state.TenantID, code)
	if err != nil {
		switch {
		case errors.Is(err, loyalty.ErrInviteInvalid):
			return s.show(c, textStaffCodeInvalid, nil)
		}
		s.logger.Error("approve invite", "tenant_id", state.TenantID, "err", err)
		return s.show(c, textGenericError, nil)
	}
	if err := s.q.DeleteOnboardingState(ctx, uid); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.logger.Error("delete onboarding state", "err", err)
		return s.show(c, textGenericError, nil)
	}
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(kb.Data("◀️ К сотрудникам", btnVenueStaf.Unique, argID(state.TenantID))))
	return s.show(c, fmt.Sprintf(textStaffAdded, memberLabel(member)), kb)
}

// attach starts the child bot of a new tenant. When the wiring provides
// no attacher (tools and tests) the tenant stays registered for webhooks
// and is picked up at the next start.
func (s *Service) attach(ctx context.Context, tenantID int64) error {
	if s.attachChild == nil {
		return nil
	}
	return s.attachChild(ctx, tenantID)
}

// prompt repeats the instruction for the step the chat is stuck in.
func (s *Service) prompt(c tele.Context, state State) error {
	switch state.Step {
	case StepConsent:
		return s.show(c, textOfferReminder, consentKB(s.legalBase))
	case StepAwaitToken:
		return s.show(c, textTokenIntro, botfatherKB())
	case StepAwaitTitle:
		return s.show(c, fmt.Sprintf(textTitleIntro, state.Username), onboardCancelKB())
	case StepAwaitRewards:
		return s.show(c, textRewardIntro, onboardCancelKB())
	case StepRewardTitle:
		return s.show(c, textRewardTitlePrompt, cancelKB(state.TenantID))
	case StepRewardCost:
		return s.show(c, textRewardCostPrompt, cancelKB(state.TenantID))
	case StepStaffCode:
		return s.show(c, textStaffCodePrompt, cancelKB(state.TenantID))
	default:
		return s.show(c, textUnknown, nil)
	}
}

func handlerCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), handlerTimeout)
}

func (s *Service) stateOf(ctx context.Context, chatID int64) (*State, error) {
	row, err := s.q.GetOnboardingState(ctx, chatID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get onboarding state: %w", err)
	}
	payload, err := decodeState(row.Payload)
	if err != nil {
		return nil, err
	}
	payload.Step = Step(row.Step)
	return &payload, nil
}

func (s *Service) saveState(ctx context.Context, chatID int64, state State) error {
	payload, err := state.encode()
	if err != nil {
		return err
	}
	if err := s.q.UpsertOnboardingState(ctx, gen.UpsertOnboardingStateParams{
		ChatID:  chatID,
		Step:    string(state.Step),
		Payload: payload,
	}); err != nil {
		return fmt.Errorf("save onboarding state: %w", err)
	}
	return nil
}
