package cli

import (
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var configFile string

var RootCmd = &cobra.Command{
	Use: "druid", SilenceUsage: true,
	Short: "Client for Druid APIs and Scroll registries",
	Run: func(cmd *cobra.Command, args []string) {
		cmd.Usage()
	},
}

func init() {
	cobra.OnInitialize(initConfig)

	RootCmd.PersistentFlags().StringVar(&configFile, "config", "", "Path to config file (default: ~/.druid.yaml)")
	registerOperatorCommands(RootCmd)
	registerPublicUICommands(RootCmd)
	RootCmd.AddCommand(newDeviceLoginCommand())
	configureScopeHelp(RootCmd)
}

func initConfig() {
	viper.AutomaticEnv()

	if configFile != "" {
		viper.SetConfigFile(configFile)
	} else {
		home, err := os.UserHomeDir()
		cobra.CheckErr(err)

		viper.SetConfigType("yaml")
		viper.SetConfigName(".druid")
		viper.AddConfigPath(home)
	}

	viper.SafeWriteConfig()
	viper.ReadInConfig()
}

func currentWorkingDir() string {
	cwd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return cwd
}
