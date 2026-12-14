// Package child implements the chat of one venue bot: the client's loyalty
// card, the reward catalog, purchases, and the staff commands to accrue and
// hand out rewards.
package child

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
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
}

// Store reads tenant rows; *gen.Queries satisfies it.
type Store interface {
	GetTenant(ctx context.Context, id int64) (gen.Tenant, error)
}

// Deps wires one child bot.
type Deps struct {
	TenantID int64
	// Token is the bot token in clear; it is never logged.
	Token   string
	Client  *http.Client
	Loyalty Loyalty
	Store   Store
	Logger  *slog.Logger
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
		Client: d.Client,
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

	if err := b.SetCommands(commands()); err != nil {
		d.Logger.Warn("set child bot commands", "tenant_id", d.TenantID, "err", bot.Redact(err, d.Token))
	}
	return s, nil
}

func commands() []tele.Command {
	return []tele.Command{
		{Text: "start", Description: "Меню"},
		{Text: "help", Description: "Как пользоваться"},
	}
}

// ProcessUpdate satisfies bot.Processor.
func (s *Service) ProcessUpdate(upd tele.Update) { s.bot.ProcessUpdate(upd) }

func (s *Service) onStart(c tele.Context) error {
	sender := c.Sender()
	if sender == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), handlerTimeout)
	defer cancel()

	tenant, err := s.deps.Store.GetTenant(ctx, s.deps.TenantID)
	if err != nil {
		return fmt.Errorf("get tenant: %w", err)
	}

	if _, ok, err := s.deps.Loyalty.Member(ctx, s.deps.TenantID, sender.ID); err != nil {
		return fmt.Errorf("lookup member: %w", err)
	} else if ok {
		return c.Send(fmt.Sprintf(textStaffHello, tenant.Title))
	}

	if _, err := s.deps.Loyalty.RegisterClient(ctx, s.deps.TenantID, sender.ID, sender.Username); err != nil {
		return fmt.Errorf("register client: %w", err)
	}
	return c.Send(fmt.Sprintf(textClientHello, tenant.Title))
}

func (s *Service) onHelp(c tele.Context) error {
	return c.Send(textHelp)
}
