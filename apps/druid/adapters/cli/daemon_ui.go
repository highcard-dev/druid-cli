package cli

import (
	"os"

	"github.com/highcard-dev/daemon/internal/uipackage"
	"github.com/spf13/cobra"
)

var uiPackageConfig uipackage.Config

type uiPackageConfigField struct {
	flag  string
	env   string
	value *string
}

func uiPackageConfigFields(config *uipackage.Config) []uiPackageConfigField {
	return []uiPackageConfigField{
		{"bucket", "BUCKET", &config.Bucket},
		{"public-base-url", "PUBLIC_BASE_URL", &config.PublicBaseURL},
		{"region", "REGION", &config.Region},
		{"endpoint", "ENDPOINT", &config.Endpoint},
		{"prefix", "PREFIX", &config.KeyPrefix},
		{"access-key", "ACCESS_KEY", &config.AccessKey},
		{"secret-key", "SECRET_KEY", &config.SecretKey},
		{"session-token", "SESSION_TOKEN", &config.SessionToken},
	}
}

func registerUIPackageFlags(cmd *cobra.Command, config *uipackage.Config) {
	for _, field := range uiPackageConfigFields(config) {
		cmd.Flags().StringVar(field.value, "ui-s3-"+field.flag, "", "UI package S3 "+field.flag+" (default: DRUID_UI_S3_"+field.env+")")
	}
}

func resolveUIPackageConfig(config uipackage.Config) uipackage.Config {
	for _, field := range uiPackageConfigFields(&config) {
		if *field.value == "" {
			*field.value = os.Getenv("DRUID_UI_S3_" + field.env)
		}
	}
	return config
}
