// Package master implements the platform master bot: it onboards owners,
// collects BotFather tokens and provisions child loyalty bots.
package master

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	tele "gopkg.in/telebot.v3"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/db/gen"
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

// Service owns the master bot and its onboarding flow.
// It satisfies bot.Processor.
type Service struct {
	bot         *tele.Bot
	token       string
	q           *gen.Queries
	tenants     *tenants.Service
	attachChild func(ctx context.Context, tenantID int64) error
	billing     Billing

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
		// User content (bot usernames) must not be parsed as markup.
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
		billing:         d.Billing,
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
	b.Handle(&btnOwnerPay, s.onPay)
	b.Handle(&btnPayClaim, s.onPayClaim)
	b.Handle(&btnPayDone, s.onPayDone)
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
		{Command: "start", Description: "Мои боты и создание нового"},
		{Command: "pay", Description: "Подписка и оплата"},
		{Command: "help", Description: "Как пользоваться"},
		{Command: "cancel", Description: "Прервать настройку"},
	}
}

// ProcessUpdate satisfies bot.Processor.
func (s *Service) ProcessUpdate(upd tele.Update) { s.bot.ProcessUpdate(upd) }

func (s *Service) onStart(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	state, err := s.stateOf(ctx, uid)
	if err != nil {
		return err
	}
	if state == nil {
		owned, err := s.q.ListTenantsByOwner(ctx, uid)
		if err != nil {
			return fmt.Errorf("list owner tenants: %w", err)
		}
		if len(owned) > 0 {
			return c.Send(textOwnerMenu, ownerKB(owned))
		}
		if err := s.saveState(ctx, uid, State{Step: StepConsent}); err != nil {
			return err
		}
		return c.Send(textOffer, consentKB(s.legalBase))
	}
	return s.prompt(c, *state)
}

func (s *Service) onHelp(c tele.Context) error {
	return c.Send(textHelp)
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
	return c.Send(textOffer, consentKB(s.legalBase))
}

func (s *Service) onCancel(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	if err := s.q.DeleteOnboardingState(ctx, uid); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("delete onboarding state: %w", err)
	}
	return c.Send(textCancelDone)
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
		return c.Send(textGenericError)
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
		return c.Send(textNoStart)
	}

	switch state.Step {
	case StepConsent:
		return c.Send(textOfferReminder, consentKB(s.legalBase))
	case StepAwaitToken:
		return s.handleToken(ctx, c, uid, *state)
	case StepAwaitTitle:
		return s.handleTitle(ctx, c, uid, *state)
	case StepAwaitRewards:
		return s.handleReward(ctx, c, uid, *state)
	default:
		return c.Send(textUnknown)
	}
}

func (s *Service) handleToken(ctx context.Context, c tele.Context, uid int64, state State) error {
	token, ok := parseToken(c.Message().Text)
	if !ok {
		return c.Send(textTokenInvalid)
	}

	tenant, err := s.tenants.Create(ctx, tenants.CreateParams{
		Token:         token,
		OwnerID:       uid,
		OwnerUsername: c.Sender().Username,
	})
	switch {
	case errors.Is(err, tenants.ErrMasterToken):
		return c.Send(textTokenMaster)
	case errors.Is(err, tenants.ErrDuplicateBot):
		return c.Send(textTokenDuplicate)
	case err != nil:
		s.logger.Error("create tenant", "err", err)
		return c.Send(textTokenFailed)
	}

	if err := s.attach(ctx, tenant.ID); err != nil {
		s.logger.Error("attach child bot", "tenant_id", tenant.ID, "err", err)
		if derr := s.tenants.Delete(ctx, tenant.ID); derr != nil {
			s.logger.Error("roll back tenant", "tenant_id", tenant.ID, "err", derr)
		}
		return c.Send(textTokenFailed)
	}

	state.TenantID = tenant.ID
	state.Username = tenant.Username
	state.Step = StepAwaitTitle
	if err := s.saveState(ctx, uid, state); err != nil {
		return err
	}
	return c.Send(fmt.Sprintf(textTitleIntro, tenant.Username))
}

func (s *Service) handleTitle(ctx context.Context, c tele.Context, uid int64, state State) error {
	title, ok := validateTitle(c.Message().Text)
	if !ok {
		return c.Send(textTitleInvalid)
	}
	if err := s.tenants.UpdateTitle(ctx, state.TenantID, title); err != nil {
		s.logger.Error("update tenant title", "err", err)
		return c.Send(textGenericError)
	}

	state.Step = StepAwaitRewards
	if err := s.saveState(ctx, uid, state); err != nil {
		return err
	}
	return c.Send(textRewardIntro)
}

func (s *Service) handleReward(ctx context.Context, c tele.Context, uid int64, state State) error {
	text := c.Message().Text
	if isDone(text) {
		if state.Collected == 0 {
			return c.Send(textRewardsEmpty)
		}
		if err := s.q.DeleteOnboardingState(ctx, uid); err != nil {
			s.logger.Error("delete onboarding state", "err", err)
			return c.Send(textGenericError)
		}
		return c.Send(fmt.Sprintf(textDone, state.Username, state.Collected))
	}

	if state.Collected >= maxRewards {
		return c.Send(textRewardsLimit)
	}
	title, cost, ok := parseRewardLine(text)
	if !ok {
		return c.Send(textRewardInvalid)
	}
	if _, err := s.q.CreateReward(ctx, gen.CreateRewardParams{
		TenantID:   state.TenantID,
		Title:      title,
		CostPoints: cost,
	}); err != nil {
		s.logger.Error("create reward", "err", err)
		return c.Send(textGenericError)
	}

	state.Collected++
	state.Step = StepAwaitRewards
	if err := s.saveState(ctx, uid, state); err != nil {
		return err
	}
	if state.Collected >= maxRewards {
		return c.Send(fmt.Sprintf(textRewardAcceptedLast, state.Collected, maxRewards))
	}
	return c.Send(fmt.Sprintf(textRewardAccepted, state.Collected, maxRewards))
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
		return c.Send(textOfferReminder, consentKB(s.legalBase))
	case StepAwaitToken:
		return c.Send(textTokenIntro, botfatherKB())
	case StepAwaitTitle:
		return c.Send(fmt.Sprintf(textTitleIntro, state.Username))
	case StepAwaitRewards:
		return c.Send(textRewardIntro)
	default:
		return c.Send(textUnknown)
	}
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

func handlerCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), handlerTimeout)
}
