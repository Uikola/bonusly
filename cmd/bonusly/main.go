// Command bonusly is the single binary running the Bonusly platform:
// the master bot, all child loyalty bots, the webhook router and the
// Mini App REST API, in one process.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/bot/master"
	"github.com/Uikola/bonusly/internal/config"
	"github.com/Uikola/bonusly/internal/db"
	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/logging"
	"github.com/Uikola/bonusly/internal/server"
	"github.com/Uikola/bonusly/internal/tenants"
	"github.com/Uikola/bonusly/internal/tgx"
)

func main() {
	genKey := flag.Bool("genkey", false, "generate a TOKEN_ENC_KEY value and exit")
	flag.Parse()

	if *genKey {
		key, err := config.GenerateKey()
		if err != nil {
			fmt.Fprintln(os.Stderr, "fatal:", err)
			os.Exit(1)
		}
		fmt.Println(key)
		return
	}

	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	logger := logging.New(cfg.Env, cfg.LogLevel)
	logger.Info("starting bonusly",
		"env", cfg.Env,
		"addr", cfg.Addr,
		"proxy", cfg.TGProxy != "",
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := db.Migrate(cfg.DatabaseURL); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	logger.Info("database migrations applied")

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	hc, err := tgx.NewHTTPClient(cfg.TGProxy, 15*time.Second)
	if err != nil {
		return fmt.Errorf("build telegram http client: %w", err)
	}
	tg := tgx.NewClient(hc)

	cipher, err := tgx.NewCipher(cfg.TokenEncKey)
	if err != nil {
		return fmt.Errorf("init token cipher: %w", err)
	}

	tenantsSvc := tenants.NewService(pool, tg, cipher, cfg.WebhookBaseURL, cfg.TrialDays, logger)

	masterSvc, err := master.New(master.Deps{
		Client:  hc,
		Token:   cfg.MasterBotToken,
		Queries: gen.New(pool),
		Tenants: tenantsSvc,
		Logger:  logger,
	})
	if err != nil {
		return fmt.Errorf("create master bot: %w", err)
	}

	registry := bot.NewRegistry(logger)
	registry.Register(cfg.MasterBotToken, masterSvc)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.New(server.Opts{Logger: logger, Registry: registry, Pool: pool}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", cfg.Addr)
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

	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown http server: %w", err)
	}
	logger.Info("stopped")
	return nil
}
