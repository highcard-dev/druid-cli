package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/highcard-dev/druid-cli/internal/operatorapi"
	"github.com/spf13/cobra"
)

var pinnedUpdateArtifact = regexp.MustCompile(`^[^@\s]+@sha256:[a-f0-9]{64}$`)

func newUpdateCommand(address *string) *cobra.Command {
	return &cobra.Command{
		Use:   "update <repository@sha256:digest>",
		Short: "Install an exact Scroll revision on an owned Druid deployment",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, artifact := resourceID(cmd), args[0]
			if !pinnedUpdateArtifact.MatchString(artifact) {
				return fmt.Errorf("expected an artifact pinned to a SHA-256 digest")
			}
			client, err := newOperatorClient(*address, id)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 15*time.Minute)
			defer cancel()

			want := strings.SplitN(artifact, "@", 2)[1]
			installed, err := installedUpdateDigest(ctx, client, id)
			if err != nil {
				return err
			}
			if installed == want {
				return valueResult(cmd, "Revision already installed", "artifact", artifact)
			}

			showProgress(cmd, "Installing Scroll revision", id)
			res, err := client.RequestRelease(ctx, id, operatorapi.RequestReleaseJSONRequestBody{
				Artifact: artifact, ExpectedInstalledDigest: installed,
			})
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
				installed, err = installedUpdateDigest(ctx, client, id)
				if err == nil && installed == want {
					return valueResult(cmd, "Revision installed", "artifact", artifact)
				}
				select {
				case <-ctx.Done():
					return fmt.Errorf("update accepted, but could not confirm revision %s: %w", want, ctx.Err())
				case <-ticker.C:
				}
			}
		},
	}
}

func installedUpdateDigest(ctx context.Context, client *operatorapi.Client, id string) (string, error) {
	res, err := client.GetRelease(ctx, id)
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
