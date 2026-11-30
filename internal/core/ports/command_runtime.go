package ports

import (
	"context"
	"io"

	"github.com/highcard-dev/daemon/internal/workloadidentity"
)

// CommandIdentityBackend is implemented by runtimes that authenticate command workloads.
// It does not replace infrastructure ServiceAccount authentication.
type CommandIdentityBackend interface {
	AuthenticateCommandIdentity(context.Context, string) (workloadidentity.Identity, error)
}

type CommandConsoleBackend interface {
	ReadConsoleLogs(context.Context, string, string, int, int64) (string, bool, error)
	WriteConsoleInput(context.Context, string, string, []byte) (int, error)
}

type RuntimeConsoleBackend interface {
	OpenConsole(ctx context.Context, root string, procedure string) (io.ReadWriteCloser, error)
}
