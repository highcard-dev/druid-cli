package cli

import (
	"reflect"
	"testing"

	"github.com/highcard-dev/daemon/internal/uipackage"
	"github.com/spf13/cobra"
)

func TestUIPackageConfigurationUsesDaemonFlagsAndEnvironment(t *testing.T) {
	for _, flags := range []bool{false, true} {
		t.Run(map[bool]string{false: "environment", true: "flags override environment"}[flags], func(t *testing.T) {
			config := uipackage.Config{}
			cmd := &cobra.Command{Use: "daemon"}
			registerUIPackageFlags(cmd, &config)
			for name, value := range map[string]string{
				"BUCKET": "bucket", "PUBLIC_BASE_URL": "public-base-url", "REGION": "region",
				"ENDPOINT": "endpoint", "PREFIX": "prefix", "ACCESS_KEY": "access-key",
				"SECRET_KEY": "secret-key", "SESSION_TOKEN": "session-token",
			} {
				t.Setenv("DRUID_UI_S3_"+name, "env-"+value)
			}
			prefix := "env-"
			var args []string
			if flags {
				prefix = "flag-"
				args = []string{
					"--ui-s3-bucket", "flag-bucket", "--ui-s3-public-base-url", "flag-public-base-url",
					"--ui-s3-region", "flag-region", "--ui-s3-endpoint", "flag-endpoint",
					"--ui-s3-prefix", "flag-prefix", "--ui-s3-access-key", "flag-access-key",
					"--ui-s3-secret-key", "flag-secret-key", "--ui-s3-session-token", "flag-session-token",
				}
			}
			want := uipackage.Config{
				S3Config: uipackage.S3Config{
					Bucket: prefix + "bucket", Region: prefix + "region", Endpoint: prefix + "endpoint",
					KeyPrefix: prefix + "prefix", AccessKey: prefix + "access-key", SecretKey: prefix + "secret-key", SessionToken: prefix + "session-token",
				},
				PublicBaseURL: prefix + "public-base-url",
			}
			if err := cmd.ParseFlags(args); err != nil {
				t.Fatal(err)
			}
			if got := resolveUIPackageConfig(config); !reflect.DeepEqual(got, want) {
				t.Fatal("UI package configuration did not honor flags and environment")
			}
		})
	}
}
