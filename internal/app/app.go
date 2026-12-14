// Package app composes the Bonusly services — database, bots, Mini App API
// and billing — in one process. cmd/bonusly only handles flags and signals;
// tests compose the same wiring through Build.
package app

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Uikola/bonusly/internal/api"
	"github.com/Uikola/bonusly/internal/billing"
	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/bot/child"
	"github.com/Uikola/bonusly/internal/bot/master"
	"github.com/Uikola/bonusly/internal/config"
	"github.com/Uikola/bonusly/internal/db"
	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/logging"
	"github.com/Uikola/bonusly/internal/loyalty"
	"github.com/Uikola/bonusly/internal/server"
	"github.com/Uikola/bonusly/internal/tenants"
	"github.com/Uikola/bonusly/internal/tgx"
	"github.com/Uikola/bonusly/web"
)

// App is a composed Bonusly instance.
type App struct {
	// Handler serves webhooks, the Mini Apps and the health probes.
	Handler http.Handler
	// Manager owns the child bots.
	Manager *bot.Manager
	// Billing advances subscriptions.
	Billing *billing.Scheduler
	// Registry routes webhook updates to bots.
	Registry *bot.Registry
	// Log is the application logger.
	Log *slog.Logger

	cfg  config.Config
	pool *pgxpool.Pool
}

// Build applies migrations and wires every service; nothing is served yet.
func Build(ctx context.Context, cfg config.Config) (a *App, err error) {
	logger := logging.New(cfg.Env, cfg.LogLevel)
	logger.Info("starting bonusly",
		"env", cfg.Env,
		"addr", cfg.Addr,
		"proxy", cfg.TGProxy != "",
	)

	if err = db.Migrate(cfg.DatabaseURL); err != nil {
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	logger.Info("database migrations applied")

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}
	// Any failed return must not leak the pool.
	defer func() {
		if err != nil {
			pool.Close()
		}
	}()

	hc, err := tgx.NewHTTPClient(cfg.TGProxy, 15*time.Second)
	if err != nil {
		return nil, fmt.Errorf("build telegram http client: %w", err)
	}
	tg := tgx.NewClient(hc, cfg.TGAPIURL)

	key, err := hex.DecodeString(cfg.TokenEncKey)
	if err != nil {
		return nil, fmt.Errorf("decode TOKEN_ENC_KEY: %w", err)
	}
	cipher, err := tgx.NewCipher(cfg.TokenEncKey)
	if err != nil {
		return nil, fmt.Errorf("init token cipher: %w", err)
	}
	masterBotID, err := tgx.BotID(cfg.MasterBotToken)
	if err != nil {
		return nil, fmt.Errorf("MASTER_BOT_TOKEN: %w", err)
	}

	tenantsSvc := tenants.NewService(tenants.Deps{
		Pool:        pool,
		TG:          tg,
		Cipher:      cipher,
		MasterBotID: masterBotID,
		SecretKey:   key,
		WebhookBase: cfg.WebhookBaseURL,
		Trial:       cfg.TrialDays,
		Logger:      logger,
	})

	queries := gen.New(pool)
	loyaltySvc := loyalty.NewService(pool)

	registry := bot.NewRegistry(logger, key)
	manager := bot.NewManager(bot.ManagerDeps{
		Registry: registry,
		Cipher:   cipher,
		Logger:   logger,
		Factory: func(rt bot.Runtime) (bot.Processor, error) {
			return child.New(child.Deps{
				TenantID:       rt.Tenant.ID,
				Token:          rt.Token,
				APIURL:         cfg.TGAPIURL,
				Client:         hc,
				Loyalty:        loyaltySvc,
				Store:          queries,
				WebhookBaseURL: cfg.WebhookBaseURL,
				Logger:         logger,
			})
		},
	}, queries)

	// The scheduler reaches owners through the master bot, which in turn
	// needs the scheduler for /pay: the closures run long after both exist.
	var masterSvc *master.Service
	billingDeps := billing.Deps{
		Pool:        pool,
		TG:          tg,
		Bots:        manager,
		Cipher:      cipher,
		NotifyOwner: func(_ context.Context, tgID int64, text string) error { return masterSvc.Notify(tgID, text) },
		SecretKey:   key,
		WebhookBase: cfg.WebhookBaseURL,
		Interval:    cfg.BillingInterval,
		Logger:      logger,
	}
	if cfg.PlatformAdminTgID != 0 {
		adminID := cfg.PlatformAdminTgID
		billingDeps.NotifyOperator = func(_ context.Context, text string) error { return masterSvc.Notify(adminID, text) }
	}
	scheduler := billing.New(billingDeps)

	masterSvc, err = master.New(master.Deps{
		Client:          hc,
		Token:           cfg.MasterBotToken,
		APIURL:          cfg.TGAPIURL,
		Queries:         queries,
		Tenants:         tenantsSvc,
		AttachChild:     manager.Attach,
		Billing:         scheduler,
		PaymentDetails:  cfg.PaymentDetails,
		PlatformAdminID: cfg.PlatformAdminTgID,
		LegalBaseURL:    cfg.WebhookBaseURL,
		Logger:          logger,
	})
	if err != nil {
		return nil, fmt.Errorf("create master bot: %w", err)
	}
	registry.Register(cfg.MasterBotToken, masterSvc)
	go func() {
		if err := scheduler.Run(ctx); err != nil {
			logger.Error("billing scheduler stopped", "err", err)
		}
	}()

	loaded, err := manager.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("load child bots: %w", err)
	}
	logger.Info("child bots loaded", "count", loaded)

	bootstrapCtx, cancelBootstrap := context.WithTimeout(ctx, 30*time.Second)
	defer cancelBootstrap()
	if err := provisionMaster(bootstrapCtx, tg, cfg, key, logger); err != nil {
		return nil, err
	}

	return &App{
		Handler: server.New(server.Opts{
			Logger:   logger,
			Registry: registry,
			Pool:     pool,
			API: &api.Opts{
				Store:          queries,
				Loyalty:        loyaltySvc,
				Cipher:         cipher,
				DataDir:        cfg.DataDir,
				MasterUsername: masterSvc.Bot().Me.Username,
				MaxInitDataAge: cfg.InitDataMaxAge,
				Logger:         logger,
			},
			Web: http.FS(web.FS),
			Ready: []func() error{func() error {
				if !manager.Loaded() {
					return errors.New("child bots not loaded")
				}
				return nil
			}},
		}),
		Manager:  manager,
		Billing:  scheduler,
		Registry: registry,
		Log:      logger,
		cfg:      cfg,
		pool:     pool,
	}, nil
}

// Serve runs the HTTP server until ctx is cancelled, then drains it.
func (a *App) Serve(ctx context.Context) error {
	srv := &http.Server{
		Addr:              a.cfg.Addr,
		Handler:           a.Handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		a.Log.Info("http server listening", "addr", a.cfg.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	select {
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("http server: %w", err)
		}
		return nil
	case <-ctx.Done():
	}

	a.Log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown http server: %w", err)
	}
	a.pool.Close()
	a.Log.Info("stopped")
	return nil
}

// Run builds the app and serves until ctx ends.
func Run(ctx context.Context, cfg config.Config) error {
	a, err := Build(ctx, cfg)
	if err != nil {
		return err
	}
	return a.Serve(ctx)
}

// provisionMaster registers the master bot's webhook and command menu.
// The webhook is only set in production: locally Telegram cannot reach the
// instance and updates arrive through `tgdev relay` instead.
func provisionMaster(ctx context.Context, tg *tgx.Client, cfg config.Config, key []byte, logger *slog.Logger) error {
	if cfg.Env == config.EnvProd {
		err := tg.SetWebhook(ctx, cfg.MasterBotToken, tgx.SetWebhookParams{
			URL:            cfg.WebhookBaseURL + "/webhook/" + bot.WebhookPath(cfg.MasterBotToken),
			AllowedUpdates: []string{"message", "callback_query"},
			SecretToken:    bot.WebhookSecret(key, cfg.MasterBotToken),
		})
		if err != nil {
			return fmt.Errorf("set master webhook: %w", err)
		}
		logger.Info("master webhook set")
	} else {
		logger.Info("master webhook is not set in local env; deliver updates with `go run ./cmd/tgdev relay`")
	}

	if err := tg.SetMyCommands(ctx, cfg.MasterBotToken, master.Commands()); err != nil {
		logger.Warn("set master bot commands", "err", err)
	}
	return nil
}
