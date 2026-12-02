package main

import (
	"os"

	clientcli "github.com/highcard-dev/daemon/apps/druid-client/cli"
	"github.com/highcard-dev/daemon/internal/utils/logger"
)

func main() {
	logger.Log(logger.WithStructuredLogging())
	if err := clientcli.RootCmd.Execute(); err != nil {
		os.Exit(23)
	}
}
