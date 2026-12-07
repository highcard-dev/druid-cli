package cli

import (
	"fmt"
	"strings"

	"github.com/highcard-dev/druid-cli/internal/core/domain"
	"github.com/highcard-dev/druid-cli/internal/core/services/registry"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var registryHost string
var registryUser string
var registryPassword string

var LoginCommand = &cobra.Command{
	Use:   "login",
	Short: "Log in to a third-party OCI registry",
	Long: `Add or update registry credentials in the configuration.
Supports multiple registries with path-based credential matching.

Examples:
  druid login  # Sign in with your Druid account
  druid registry login --host registry-1.docker.io -u user -p pass`,
	RunE: func(cmd *cobra.Command, args []string) error {
		host, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(registryHost), "https://"), "http://"), "/")
		if strings.EqualFold(host, managedRegistryHost()) || strings.EqualFold(host, defaultManagedRegistryHost) {
			return fmt.Errorf("use druid login for %s", host)
		}
		if err := registry.ValidateCredentials(registryHost, registryUser, registryPassword); err != nil {
			return fmt.Errorf("login failed: %w", err)
		}

		cmd.Println("Login succeeded")

		var registries []domain.RegistryCredential
		viper.UnmarshalKey("registries", &registries)

		newCred := domain.RegistryCredential{
			Host:     registryHost,
			Username: registryUser,
			Password: registryPassword,
		}

		found := false
		for i := range registries {
			if registries[i].Host == registryHost {
				registries[i] = newCred
				found = true
				break
			}
		}

		if !found {
			registries = append(registries, newCred)
		}

		viper.Set("registries", registries)

		return viper.WriteConfig()
	},
}

func init() {
	registry := &cobra.Command{Use: "registry", Short: "Manage OCI registry credentials"}
	registry.AddCommand(LoginCommand)
	RootCmd.AddCommand(registry, newDeviceLoginCommand())
	LoginCommand.Flags().StringVar(&registryHost, "host", "", "OCI registry host (e.g., registry.example.com/project1)")
	LoginCommand.Flags().StringVarP(&registryUser, "user", "u", "", "username")
	LoginCommand.Flags().StringVarP(&registryPassword, "password", "p", "", "User password")

	LoginCommand.MarkFlagRequired("host")
	LoginCommand.MarkFlagRequired("user")
	LoginCommand.MarkFlagRequired("password")
}
