package master

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/Uikola/bonusly/internal/billing"
	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/db/gen"
)

// Billing is the subscription surface the master bot needs;
// *billing.Scheduler satisfies it.
type Billing interface {
	Activate(ctx context.Context, tenantID int64, now time.Time, period time.Duration) error
	Suspend(ctx context.Context, tenantID int64, now time.Time, reason string) error
	NotifyPayment(ctx context.Context, tenantID int64) error
	Tenants(ctx context.Context, limit int32) ([]gen.Tenant, error)
}

// Notify sends a platform message to a user who has started this bot.
// It is what the billing scheduler uses to reach owners.
func (s *Service) Notify(tgID int64, text string) error {
	_, err := s.bot.Send(tele.ChatID(tgID), text)
	return bot.Redact(err, s.token)
}

var (
	btnOwnerPay = tele.Btn{Unique: "owner_pay", Text: "💳 Оплата"}
	btnPayClaim = tele.Btn{Unique: "pay_claim"}
	btnPayDone  = tele.Btn{Unique: "pay_done", Text: "✅ Я оплатил"}
)

// onPay shows the subscription of the sender's bots and how to pay.
func (s *Service) onPay(c tele.Context) error {
	sender := c.Sender()
	if sender == nil {
		return nil
	}
	if c.Callback() != nil {
		if err := c.Respond(); err != nil {
			return err
		}
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	owned, err := s.q.ListTenantsByOwner(ctx, sender.ID)
	if err != nil {
		return fmt.Errorf("list owner tenants: %w", err)
	}
	switch {
	case s.billing == nil || len(owned) == 0:
		return s.show(c, textPayNone, nil)
	case len(owned) == 1:
		return s.show(c, s.payText(owned[0]), payKB(owned[0].ID))
	}

	kb := &tele.ReplyMarkup{}
	rows := make([]tele.Row, 0, len(owned))
	for _, t := range owned {
		rows = append(rows, kb.Row(kb.Data(tenantLabel(t), btnPayClaim.Unique, strconv.FormatInt(t.ID, 10))))
	}
	kb.Inline(rows...)
	return s.show(c, textPayChoose, kb)
}

// onPayClaim shows the payment screen of one tenant chosen from a list.
func (s *Service) onPayClaim(c tele.Context) error {
	sender := c.Sender()
	if sender == nil {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, sender.ID, c.Data())
	if err != nil {
		return err
	}
	if err := c.Respond(); err != nil {
		return err
	}
	if !ok {
		return s.show(c, textPayNone, nil)
	}
	return s.show(c, s.payText(tenant), payKB(tenant.ID))
}

// onPayDone records the owner's payment claim and alerts the operator.
func (s *Service) onPayDone(c tele.Context) error {
	sender := c.Sender()
	if sender == nil {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, sender.ID, c.Data())
	if err != nil {
		return err
	}
	if !ok {
		return c.Respond(&tele.CallbackResponse{Text: textPayNone, ShowAlert: true})
	}
	if err := s.billing.NotifyPayment(ctx, tenant.ID); err != nil {
		return fmt.Errorf("notify payment: %w", err)
	}
	if err := c.Respond(&tele.CallbackResponse{Text: textClaimAccepted, ShowAlert: true}); err != nil {
		return err
	}
	return s.show(c, fmt.Sprintf(textClaimAcceptedFor, tenant.Title), nil)
}

func (s *Service) payText(t gen.Tenant) string {
	return fmt.Sprintf(textPay, t.Title, subscriptionLabel(t), billing.PriceRub, s.paymentDetails)
}

func payKB(tenantID int64) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(kb.Data(btnPayDone.Text, btnPayDone.Unique, strconv.FormatInt(tenantID, 10))))
	return kb
}

// ownedTenant resolves a tenant id coming from a button and makes sure it
// belongs to the sender.
func (s *Service) ownedTenant(ctx context.Context, ownerTgID int64, rawID string) (gen.Tenant, bool, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	if err != nil {
		return gen.Tenant{}, false, nil
	}
	owned, err := s.q.ListTenantsByOwner(ctx, ownerTgID)
	if err != nil {
		return gen.Tenant{}, false, fmt.Errorf("list owner tenants: %w", err)
	}
	for _, t := range owned {
		if t.ID == id {
			return t, true, nil
		}
	}
	return gen.Tenant{}, false, nil
}

// isOperator reports whether the sender may run operator commands.
func (s *Service) isOperator(tgID int64) bool {
	return s.billing != nil && s.platformAdminID != 0 && tgID == s.platformAdminID
}

// onTenants lists the newest tenants for the operator.
func (s *Service) onTenants(c tele.Context) error {
	sender := c.Sender()
	if sender == nil || !s.isOperator(sender.ID) {
		return nil
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	tenants, err := s.billing.Tenants(ctx, 25)
	if err != nil {
		return err
	}
	if len(tenants) == 0 {
		return s.show(c, textOperatorNoTenants, nil)
	}
	lines := make([]string, 0, len(tenants))
	for _, t := range tenants {
		lines = append(lines, fmt.Sprintf("#%d %s · %s", t.ID, t.Title, subscriptionLabel(t)))
	}
	return s.show(c, strings.Join(lines, "\n"), nil)
}

// onActivate records a verified payment: /activate <id> [days].
func (s *Service) onActivate(c tele.Context) error {
	sender := c.Sender()
	if sender == nil || !s.isOperator(sender.ID) {
		return nil
	}
	id, days, ok := parseIDAndNumber(c.Data(), 30)
	if !ok {
		return s.show(c, textOperatorUsage, nil)
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	if err := s.billing.Activate(ctx, id, time.Now(), time.Duration(days)*24*time.Hour); err != nil {
		s.logger.Error("activate tenant", "tenant_id", id, "err", err)
		return s.show(c, textGenericError, nil)
	}
	return s.show(c, fmt.Sprintf(textOperatorActivated, id, days), nil)
}

// onSuspend takes a tenant offline: /suspend <id> [причина].
func (s *Service) onSuspend(c tele.Context) error {
	sender := c.Sender()
	if sender == nil || !s.isOperator(sender.ID) {
		return nil
	}
	id, reason, ok := cutID(c.Data())
	if !ok {
		return s.show(c, textOperatorUsage, nil)
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	if err := s.billing.Suspend(ctx, id, time.Now(), reason); err != nil {
		s.logger.Error("suspend tenant", "tenant_id", id, "err", err)
		return s.show(c, textGenericError, nil)
	}
	return s.show(c, fmt.Sprintf(textOperatorSuspended, id), nil)
}

// parseIDAndNumber reads "<id> [number]" with a default for the number.
func parseIDAndNumber(args string, def int) (id int64, number int, ok bool) {
	id, rest, ok := cutID(args)
	if !ok {
		return 0, 0, false
	}
	number = def
	if rest != "" {
		n, err := strconv.Atoi(rest)
		if err != nil || n <= 0 || n > 365 {
			return 0, 0, false
		}
		number = n
	}
	return id, number, true
}

// cutID splits "<id> [text]" and returns the id with the remaining text.
func cutID(args string) (id int64, rest string, ok bool) {
	head, tail, _ := strings.Cut(strings.TrimSpace(args), " ")
	id, err := strconv.ParseInt(head, 10, 64)
	if err != nil || id <= 0 {
		return 0, "", false
	}
	return id, strings.TrimSpace(tail), true
}
