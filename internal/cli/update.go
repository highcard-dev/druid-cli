package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var pinnedUpdateArtifact = regexp.MustCompile(`^[^@\s]+@sha256:[a-f0-9]{64}$`)

func newUpdateCommand() *cobra.Command {
	address := platformURL()
	cmd := &cobra.Command{
		Use:   "update <deployment> <repository@sha256:digest>",
		Short: "Install an exact Scroll revision on an owned Druid deployment",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, artifact := args[0], args[1]
			if id == "" || id == "." || id == ".." || url.PathEscape(id) != id {
				return fmt.Errorf("expected a deployment ID")
			}
			if !pinnedUpdateArtifact.MatchString(artifact) {
				return fmt.Errorf("expected an artifact pinned to a SHA-256 digest")
			}
			token, err := druidBearerToken()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 15*time.Minute)
			defer cancel()

			path := "/core/v1/deployments/" + id
			want := strings.SplitN(artifact, "@", 2)[1]
			installed, err := installedUpdateDigest(ctx, address, token, path+"/release")
			if err != nil {
				return err
			}
			if installed == want {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), artifact)
				return err
			}

			body, err := json.Marshal(map[string]string{"artifact": artifact, "installedDigest": installed})
			if err != nil {
				return err
			}
			res, err := platformBearerRequest(ctx, address, token, http.MethodPost, path+"/updates/apply", bytes.NewReader(body))
			if err != nil {
				return fmt.Errorf("request update: %w", err)
			}
			err = checkAPIResponse(res)
			res.Body.Close()
			if err != nil {
				return fmt.Errorf("request update: %w", err)
			}

			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				installed, err = installedUpdateDigest(ctx, address, token, path+"/release")
				if err == nil && installed == want {
					_, err = fmt.Fprintln(cmd.OutOrStdout(), artifact)
					return err
				}
				select {
				case <-ctx.Done():
					return fmt.Errorf("update accepted, but could not confirm revision %s: %w", want, ctx.Err())
				case <-ticker.C:
				}
			}
		},
	}
	cmd.Flags().StringVar(&address, "platform-url", address, "Druid platform gateway URL")
	return cmd
}

func installedUpdateDigest(ctx context.Context, address, token, path string) (string, error) {
	res, err := platformBearerRequest(ctx, address, token, http.MethodGet, path, nil)
	if err != nil {
		return "", fmt.Errorf("read installed release: %w", err)
	}
	defer res.Body.Close()
	if err := checkAPIResponse(res); err != nil {
		return "", fmt.Errorf("read installed release: %w", err)
	}
	var release struct {
		Digest string `json:"digest"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, apiResponseLimit)).Decode(&release); err != nil {
		return "", fmt.Errorf("decode installed release: %w", err)
	}
	if !pinnedUpdateArtifact.MatchString("installed@" + release.Digest) {
		return "", fmt.Errorf("Druid returned an invalid installed digest")
	}
	return release.Digest, nil
}
