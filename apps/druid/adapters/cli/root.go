package cli

import clientcli "github.com/highcard-dev/daemon/apps/druid-client/cli"

var runtimeStateDir string
var runtimeBackendName string

// The runtime image also runs the client commands used by existing workloads.
var RootCmd = clientcli.RootCmd

func init() {
	RootCmd.Use = "druid-runtime"
	RootCmd.Short = "Druid deployment daemon and workload tools"
}
