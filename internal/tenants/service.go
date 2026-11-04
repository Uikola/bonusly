// Package tenants owns the tenant lifecycle: registering child bots,
// provisioning their webhooks and managing titles and statuses.
package tenants

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/tgx"
)

// ErrDuplicateBot is returned when a Telegram bot is already connected.
var ErrDuplicateBot = errors.New("bot already connected")

// Service wires tenant persistence with Telegram provisioning.
type Service struct {
	pool   *pgxpool.Pool
	tg     *tgx.Client
	cipher *tgx.Cipher
	logger *slog.Logger

	webhookBase string
	trial       time.Duration
}

// NewService builds a tenant service.
func NewService(
	pool *pgxpool.Pool,
	tg *tgx.Client,
	cipher *tgx.Cipher,
	webhookBase string,
	trial time.Duration,
	logger *slog.Logger,
) *Service {
	return &Service{
		pool:        pool,
		tg:          tg,
		cipher:      cipher,
		logger:      logger,
		webhookBase: webhookBase,
		trial:       trial,
	}
}

// CreateParams describes a child bot to connect.
type CreateParams struct {
	// Token is the raw bot token from BotFather.
	Token string
	// OwnerID is the Telegram id of the connecting owner.
	OwnerID int64
}

// Create validates the token, provisions the webhook and stores the tenant
// together with its owner member in one transaction. If storing fails,
// the webhook is removed as compensation.
func (s *Service) Create(ctx context.Context, p CreateParams) (gen.Tenant, error) {
	me, err := s.tg.GetMe(ctx, p.Token)
	if err != nil {
		return gen.Tenant{}, fmt.Errorf("validate token: %w", err)
	}

	_, err = s.poolQueries().GetTenantByBotID(ctx, me.ID)
	switch {
	case err == nil:
		return gen.Tenant{}, ErrDuplicateBot
	case !errors.Is(err, pgx.ErrNoRows):
		return gen.Tenant{}, fmt.Errorf("lookup tenant: %w", err)
	}

	encrypted, err := s.cipher.Encrypt([]byte(p.Token))
	if err != nil {
		return gen.Tenant{}, fmt.Errorf("encrypt token: %w", err)
	}
	path := bot.WebhookPath(p.Token)
	if err := s.tg.SetWebhook(ctx, p.Token, tgx.SetWebhookParams{
		URL:            s.webhookBase + "/webhook/" + path,
		AllowedUpdates: []string{"message", "callback_query"},
	}); err != nil {
		return gen.Tenant{}, fmt.Errorf("set webhook: %w", err)
	}

	var tenant gen.Tenant
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		qtx := gen.New(tx)

		title := me.FirstName
		if title == "" {
			title = me.Username
		}
		t, err := qtx.CreateTenant(ctx, gen.CreateTenantParams{
			BotID:          me.ID,
			Username:       me.Username,
			Title:          title,
			TokenEncrypted: encrypted,
			WebhookPath:    path,
			Status:         "trial",
			TrialEndsAt:    pgtype.Timestamptz{Time: time.Now().UTC().Add(s.trial), Valid: true},
		})
		if err != nil {
			return fmt.Errorf("create tenant: %w", err)
		}
		if err := qtx.CreateMember(ctx, gen.CreateMemberParams{
			TenantID: t.ID,
			TgID:     p.OwnerID,
			Role:     "owner",
		}); err != nil {
			return fmt.Errorf("create owner member: %w", err)
		}
		tenant = t
		return nil
	})
	if err != nil {
		// Compensate the provisioned webhook; ignore its own errors.
		if derr := s.tg.DeleteWebhook(ctx, p.Token); derr != nil {
			s.logger.Warn("delete webhook after failed create", "err", derr)
		}
		return gen.Tenant{}, fmt.Errorf("create tenant record: %w", err)
	}
	return tenant, nil
}

// UpdateTitle renames the tenant (business display name).
func (s *Service) UpdateTitle(ctx context.Context, tenantID int64, title string) error {
	if err := s.poolQueries().UpdateTenantTitle(ctx, gen.UpdateTenantTitleParams{
		ID:    tenantID,
		Title: title,
	}); err != nil {
		return fmt.Errorf("update tenant title: %w", err)
	}
	return nil
}

func (s *Service) poolQueries() *gen.Queries {
	return gen.New(s.pool)
}
