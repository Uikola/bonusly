// Package billing runs the subscription lifecycle of child bots: trial
// reminders, suspension when the paid period ends, and reactivation.
package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/tgx"
)

// Subscription terms.
const (
	// PriceRub is the monthly subscription price per child bot.
	PriceRub = 990
	// ReminderWindow is how long before the trial ends the first reminder goes out.
	ReminderWindow = 72 * time.Hour
	// FinalWindow is how long before the trial ends the last reminder goes out.
	FinalWindow = 24 * time.Hour
	// DefaultPeriod is what one payment buys.
	DefaultPeriod = 30 * 24 * time.Hour
	// Tenant statuses.
	StatusTrial     = "trial"
	StatusActive    = "active"
	StatusSuspended = "suspended"
)

// BotControl starts and stops child bots; *bot.Manager satisfies it.
type BotControl interface {
	Attach(ctx context.Context, tenantID int64) error
	Detach(ctx context.Context, tenantID int64) error
}

// Deps wires the scheduler.
type Deps struct {
	Pool   *pgxpool.Pool
	TG     tgx.API
	Bots   BotControl
	Cipher *tgx.Cipher
	// NotifyOwner sends a message to an owner through the master bot.
	NotifyOwner func(ctx context.Context, ownerTgID int64, text string) error
	// NotifyOperator sends a message to the platform operator.
	NotifyOperator func(ctx context.Context, text string) error
	SecretKey      []byte
	WebhookBase    string
	// Interval is the pause between passes; Run falls back to an hour.
	Interval time.Duration
	Logger   *slog.Logger
}

// Report counts what one pass did.
type Report struct {
	Reminded  int
	Suspended int
}

// Scheduler advances every tenant through trial → active ⇄ suspended.
type Scheduler struct {
	deps Deps
	q    *gen.Queries
}

// New builds a scheduler.
func New(d Deps) *Scheduler {
	if d.Interval <= 0 {
		d.Interval = time.Hour
	}
	return &Scheduler{deps: d, q: gen.New(d.Pool)}
}

// Run performs a pass immediately, then every Interval until ctx ends.
func (s *Scheduler) Run(ctx context.Context) error {
	if _, err := s.Pass(ctx, time.Now()); err != nil {
		s.logPassError(err)
	}
	t := time.NewTicker(s.deps.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if _, err := s.Pass(ctx, time.Now()); err != nil {
				s.logPassError(err)
			}
		}
	}
}

// logPassError reports a failed pass; one cut short by shutdown is fine.
func (s *Scheduler) logPassError(err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	s.deps.Logger.Error("billing pass", "err", err)
}

// Pass suspends every tenant whose paid period is over and reminds the
// owners whose trial is about to end. It is idempotent for a given now.
func (s *Scheduler) Pass(ctx context.Context, now time.Time) (Report, error) {
	var rep Report

	overdue, err := s.q.ListOverdueTenants(ctx, ts(now))
	if err != nil {
		return rep, fmt.Errorf("list overdue tenants: %w", err)
	}
	for _, t := range overdue {
		reason := fmt.Sprintf(textExpiredTrial, t.TrialEndsAt.Time.In(msk).Format("02.01"))
		if t.Status == StatusActive {
			reason = fmt.Sprintf(textExpiredPaid, t.PaidUntil.Time.In(msk).Format("02.01"))
		}
		if err := s.suspend(ctx, t, now, reason); err != nil {
			s.deps.Logger.Error("suspend tenant", "tenant_id", t.ID, "err", err)
			continue
		}
		rep.Suspended++
	}

	trials, err := s.q.ListTrialsEndingBefore(ctx, ts(now.Add(ReminderWindow)))
	if err != nil {
		return rep, fmt.Errorf("list trials: %w", err)
	}
	for _, t := range trials {
		left := t.TrialEndsAt.Time.Sub(now)
		var text string
		switch {
		case left <= 0, t.Status != StatusTrial:
			continue
		case !t.TrialReminderSentAt.Valid:
			text = fmt.Sprintf(textTrialReminder, t.Title, t.TrialEndsAt.Time.In(msk).Format("02.01"), "через три дня")
		case left <= FinalWindow && t.TrialReminderSentAt.Time.Before(t.TrialEndsAt.Time.Add(-FinalWindow)):
			text = fmt.Sprintf(textTrialReminder, t.Title, t.TrialEndsAt.Time.In(msk).Format("02.01"), "завтра")
		default:
			continue
		}
		if err := s.tellOwner(ctx, t.ID, text); err != nil {
			s.deps.Logger.Warn("trial reminder not delivered", "tenant_id", t.ID, "err", err)
			continue
		}
		if err := s.q.SetTrialReminderSent(ctx, gen.SetTrialReminderSentParams{ID: t.ID, TrialReminderSentAt: ts(now)}); err != nil {
			return rep, fmt.Errorf("mark reminder: %w", err)
		}
		rep.Reminded++
	}
	return rep, nil
}

// Activate records a payment: the paid period grows by period from the
// later of now and the current paid_until, the webhook is provisioned
// again and the child bot is started.
func (s *Scheduler) Activate(ctx context.Context, tenantID int64, now time.Time, period time.Duration) error {
	t, err := s.q.GetTenant(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("get tenant: %w", err)
	}
	base := now
	if t.PaidUntil.Valid && t.PaidUntil.Time.After(base) {
		base = t.PaidUntil.Time
	}
	until := base.Add(period)

	token, err := s.token(t)
	if err != nil {
		return err
	}
	err = s.deps.TG.SetWebhook(ctx, token, tgx.SetWebhookParams{
		URL:            s.deps.WebhookBase + "/webhook/" + t.WebhookPath,
		AllowedUpdates: []string{"message", "callback_query"},
		SecretToken:    bot.WebhookSecret(s.deps.SecretKey, token),
	})
	if err != nil {
		return fmt.Errorf("provision webhook: %w", err)
	}
	if err := s.deps.Bots.Attach(ctx, t.ID); err != nil {
		return fmt.Errorf("start child bot: %w", err)
	}
	if err := s.q.SetPaidUntil(ctx, gen.SetPaidUntilParams{ID: t.ID, PaidUntil: ts(until), Status: StatusActive}); err != nil {
		return fmt.Errorf("record payment: %w", err)
	}

	text := fmt.Sprintf(textActivated, t.Title, until.In(msk).Format("02.01.2006"))
	if err := s.tellOwner(ctx, t.ID, text); err != nil {
		s.deps.Logger.Warn("activation notice not delivered", "tenant_id", t.ID, "err", err)
	}
	return nil
}

// Suspend takes a tenant offline by the operator's decision.
func (s *Scheduler) Suspend(ctx context.Context, tenantID int64, now time.Time, reason string) error {
	t, err := s.q.GetTenant(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("get tenant: %w", err)
	}
	if reason == "" {
		reason = textNoReason
	}
	return s.suspend(ctx, t, now, fmt.Sprintf(textByOperator, reason))
}

// NotifyPayment records that the owner claims to have paid and tells the
// operator, who verifies and activates.
func (s *Scheduler) NotifyPayment(ctx context.Context, tenantID int64) error {
	t, err := s.q.GetTenant(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("get tenant: %w", err)
	}
	if err := s.q.SetPaymentNotified(ctx, tenantID); err != nil {
		return fmt.Errorf("record payment claim: %w", err)
	}
	if s.deps.NotifyOperator == nil {
		return nil
	}
	owner, err := s.q.GetOwnerTgID(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("get owner: %w", err)
	}
	text := fmt.Sprintf(textPaymentClaim, t.ID, t.Title, t.Username, owner, t.Status, t.ID)
	if err := s.deps.NotifyOperator(ctx, text); err != nil {
		return fmt.Errorf("notify operator: %w", err)
	}
	return nil
}

// Tenants lists the newest tenants for the operator.
func (s *Scheduler) Tenants(ctx context.Context, limit int32) ([]gen.Tenant, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	tenants, err := s.q.ListTenants(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("list tenants: %w", err)
	}
	return tenants, nil
}

// suspend stops the bot first and records the status afterwards, so a
// Telegram outage delays nothing: a detached bot receives no updates
// either way.
func (s *Scheduler) suspend(ctx context.Context, t gen.Tenant, now time.Time, reason string) error {
	if err := s.deps.Bots.Detach(ctx, t.ID); err != nil {
		s.deps.Logger.Warn("detach before suspend", "tenant_id", t.ID, "err", err)
	}
	if token, err := s.token(t); err != nil {
		s.deps.Logger.Warn("decrypt before suspend", "tenant_id", t.ID, "err", err)
	} else if err := s.deps.TG.DeleteWebhook(ctx, token); err != nil {
		s.deps.Logger.Warn("delete webhook before suspend", "tenant_id", t.ID, "err", bot.Redact(err, token))
	}
	if err := s.q.SetTenantStatus(ctx, gen.SetTenantStatusParams{ID: t.ID, Status: StatusSuspended, SuspendedAt: ts(now)}); err != nil {
		return fmt.Errorf("record suspension: %w", err)
	}

	text := fmt.Sprintf(textSuspended, t.Title, reason)
	if err := s.tellOwner(ctx, t.ID, text); err != nil {
		s.deps.Logger.Warn("suspension notice not delivered", "tenant_id", t.ID, "err", err)
	}
	return nil
}

func (s *Scheduler) tellOwner(ctx context.Context, tenantID int64, text string) error {
	if s.deps.NotifyOwner == nil {
		return nil
	}
	owner, err := s.q.GetOwnerTgID(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("get owner: %w", err)
	}
	return s.deps.NotifyOwner(ctx, owner, text)
}

func (s *Scheduler) token(t gen.Tenant) (string, error) {
	plain, err := s.deps.Cipher.Decrypt(t.TokenEncrypted)
	if err != nil {
		return "", fmt.Errorf("decrypt token (tenant %d): %w", t.ID, err)
	}
	return string(plain), nil
}

var msk = time.FixedZone("MSK", 3*60*60)

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
