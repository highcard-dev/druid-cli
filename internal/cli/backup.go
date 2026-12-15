package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/highcard-dev/druid-cli/internal/backupapi"
	"github.com/spf13/cobra"
	"oras.land/oras-go/v2/registry"
)

func readBackupOperation(response *http.Response, err error) (backupapi.Operation, error) {
	var op backupapi.Operation
	if err != nil {
		return op, err
	}
	defer response.Body.Close()
	if err := checkAPIResponse(response); err != nil {
		return op, err
	}
	err = json.NewDecoder(io.LimitReader(response.Body, apiResponseLimit)).Decode(&op)
	return op, err
}

func newBackupCommand() *cobra.Command {
	var address string
	cmd := &cobra.Command{
		Use: "backup <target-ref>", Short: "Back up a deployment and print its immutable artifact reference", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := registry.ParseReference(args[0])
			if err != nil || target.ValidateReferenceAsTag() != nil {
				return fmt.Errorf("expected a tagged OCI target")
			}
			if err := validateAuthURL(address); err != nil {
				return err
			}
			session, err := loginCredential()
			if err != nil {
				return fmt.Errorf("read Druid login: %w", err)
			}
			client, err := backupapi.NewClient(address, backupapi.WithHTTPClient(newAPIHTTPClient(30*time.Second)), backupapi.WithRequestEditorFn(bearerAuthorization(session)))
			if err != nil {
				return err
			}
			showProgress(cmd, "Backing up deployment", resourceID(cmd))
			op, err := readBackupOperation(client.CreateBackup(cmd.Context(), backupapi.CreateBackupRequest{DeploymentId: resourceID(cmd), Target: &args[0]}))
			if err != nil {
				return err
			}
			id := op.Id
			if id == "" || url.PathEscape(id) != id || id == "." || id == ".." {
				return fmt.Errorf("invalid backup operation ID")
			}
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				switch op.Status {
				case backupapi.Done:
					if op.Artifact == nil {
						return fmt.Errorf("backup %s returned no artifact", id)
					}
					result, err := registry.ParseReference(*op.Artifact)
					if err != nil || result.Registry != target.Registry || result.Repository != target.Repository || result.ValidateReferenceAsDigest() != nil {
						return fmt.Errorf("backup %s returned an unexpected artifact", id)
					}
					return valueResult(cmd, "Backup complete", "artifact", *op.Artifact)
				case backupapi.Failed:
					return fmt.Errorf("backup %s to %s failed", id, args[0])
				case backupapi.Initializing, backupapi.Progressing:
				default:
					return fmt.Errorf("unknown backup status %q", op.Status)
				}
				select {
				case <-cmd.Context().Done():
					return cmd.Context().Err()
				case <-ticker.C:
				}
				op, err = readBackupOperation(client.GetBackupOperation(cmd.Context(), id))
				if err != nil {
					return err
				}
			}
		},
	}
	base := os.Getenv("DRUID_BACKUP_API_URL")
	if base == "" {
		base = platformURL() + "/operator"
	}
	cmd.Flags().StringVar(&address, "backup-api-url", base, "Operator backup API gateway URL")
	return cmd
}
