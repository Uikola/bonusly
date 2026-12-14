// Command bonusly is the single binary running the Bonusly platform:
// the master bot, all child loyalty bots, the webhook router and the
// Mini App REST API, in one process.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/Uikola/bonusly/internal/app"
	"github.com/Uikola/bonusly/internal/config"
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

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", fmt.Errorf("load config: %w", err))
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx, cfg); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}
