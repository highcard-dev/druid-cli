package daemonclient

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"

	"github.com/highcard-dev/daemon/internal/api"
)

func (c *OpenAPIClient) ReplaceDeploymentSecrets(ctx context.Context, id string, body io.Reader) error {
	if c.unixSocket == "" {
		return fmt.Errorf("secrets replace requires the daemon Unix socket; use --daemon-socket")
	}
	req, err := api.NewReplaceDeploymentSecretsRequestWithBody(c.server, id, "application/json", body)
	if err != nil {
		return err
	}
	// Use a new, verified connection for the value-bearing request. Other
	// management requests can still target daemons running under another UID.
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialSecretSocket(ctx, c.unixSocket, os.Geteuid())
		},
	}
	client := &http.Client{Transport: transport, Timeout: daemonRequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	res, err := client.Do(req.WithContext(ctx))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("replacing deployment secrets failed (HTTP %d)", res.StatusCode)
	}
	return nil
}

func dialSecretSocket(ctx context.Context, path string, expectedUID int) (net.Conn, error) {
	conn, err := (&net.Dialer{Timeout: daemonDialTimeout}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	peerUID, err := connectedPeerUID(conn.(*net.UnixConn))
	if err != nil {
		conn.Close()
		return nil, err
	}
	if peerUID != expectedUID {
		conn.Close()
		return nil, fmt.Errorf("daemon socket peer UID %d differs from CLI UID %d", peerUID, expectedUID)
	}
	return conn, nil
}

func connectedPeerUID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid int
	var peerErr error
	if err := raw.Control(func(fd uintptr) { uid, peerErr = socketPeerUID(int(fd)) }); err != nil {
		return 0, err
	}
	return uid, peerErr
}
