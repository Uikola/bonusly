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

var (
	// ErrDuplicateBot is returned when a Telegram bot is already connected.
	ErrDuplicateBot = errors.New("bot already connected")
	// ErrMasterToken is returned when the token belongs to the master bot.
	ErrMasterToken = errors.New("token belongs to the master bot")
)

// tgAPI is the subset of the Telegram Bot API needed to provision a bot.
// *tgx.Client satisfies it; tests substitute a fake.
type tgAPI interface {
	GetMe(ctx context.Context, token string) (*tgx.User, error)
	SetWebhook(ctx context.Context, token string, p tgx.SetWebhookParams) error
	DeleteWebhook(ctx context.Context, token string) error
}

// Deps wires the tenant service.
type Deps struct {
	// Pool is the application connection pool.
	Pool *pgxpool.Pool
	// TG provisions webhooks and validates tokens.
	TG tgAPI
	// Cipher encrypts child bot tokens at rest.
	Cipher *tgx.Cipher
	// MasterBotID is the id of the platform master bot, which must never
	// be connected as a child.
	MasterBotID int64
	// SecretKey derives per-bot webhook secrets (bot.WebhookSecret).
	SecretKey []byte
	// WebhookBase is the public base URL of this instance.
	WebhookBase string
	// Trial is the child bot trial period.
	Trial time.Duration
	// Logger receives provisioning logs.
	Logger *slog.Logger
}

// Service wires tenant persistence with Telegram provisioning.
type Service struct {
	pool        *pgxpool.Pool
	tg          tgAPI
	cipher      *tgx.Cipher
	logger      *slog.Logger
	masterBotID int64
	secretKey   []byte
	webhookBase string
	trial       time.Duration
}

// NewService builds a tenant service.
func NewService(d Deps) *Service {
	return &Service{
		pool:        d.Pool,
		tg:          d.TG,
		cipher:      d.Cipher,
		logger:      d.Logger,
		masterBotID: d.MasterBotID,
		secretKey:   d.SecretKey,
		webhookBase: d.WebhookBase,
		trial:       d.Trial,
	}
}

// CreateParams describes a child bot to connect.
type CreateParams struct {
	// Token is the raw bot token from BotFather.
	Token string
	// OwnerID is the Telegram id of the connecting owner.
	OwnerID int64
	// OwnerUsername is the owner's Telegram username, for staff listings.
	OwnerUsername string
}

// Create validates the token, provisions the webhook and stores the tenant
// together with its owner member in one transaction. If storing fails,
// the webhook is removed as compensation.
func (s *Service) Create(ctx context.Context, p CreateParams) (gen.Tenant, error) {
	me, err := s.tg.GetMe(ctx, p.Token)
	if err != nil {
		return gen.Tenant{}, fmt.Errorf("validate token: %w", err)
	}
	if me.ID == s.masterBotID {
		return gen.Tenant{}, ErrMasterToken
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
	err = s.tg.SetWebhook(ctx, p.Token, tgx.SetWebhookParams{
		URL:                s.webhookBase + "/webhook/" + path,
		AllowedUpdates:     []string{"message", "callback_query"},
		SecretToken:        bot.WebhookSecret(s.secretKey, p.Token),
		DropPendingUpdates: true,
	})
	if err != nil {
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
			Username: optionalString(p.OwnerUsername),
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

// Delete removes a tenant together with everything that belongs to it
// (members, clients, rewards, …) and takes down its webhook. It is the
// compensation when a freshly created bot cannot be started, and the
// owner's way out; the row always goes, even if Telegram is unreachable.
func (s *Service) Delete(ctx context.Context, tenantID int64) error {
	tenant, err := s.poolQueries().GetTenant(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("get tenant: %w", err)
	}
	if plain, err := s.cipher.Decrypt(tenant.TokenEncrypted); err != nil {
		s.logger.Warn("decrypt token before delete", "tenant_id", tenantID, "err", err)
	} else if err := s.tg.DeleteWebhook(ctx, string(plain)); err != nil {
		s.logger.Warn("delete webhook before delete", "tenant_id", tenantID, "err", err)
	}
	if err := s.poolQueries().DeleteTenant(ctx, tenantID); err != nil {
		return fmt.Errorf("delete tenant: %w", err)
	}
	return nil
}

func (s *Service) poolQueries() *gen.Queries {
	return gen.New(s.pool)
}

// optionalString maps "" to a NULL text column.
func optionalString(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}
