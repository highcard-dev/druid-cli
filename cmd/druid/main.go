package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	clientcli "github.com/highcard-dev/druid-cli/internal/cli"
	"github.com/highcard-dev/druid-cli/internal/utils/logger"
)

func main() {
	logger.Log(logger.WithStructuredLogging())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := clientcli.RootCmd.ExecuteContext(ctx); err != nil {
		os.Exit(23)
	}
}
