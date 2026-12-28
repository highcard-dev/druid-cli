package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"oras.land/oras-go/v2/registry"
)

func init() { RootCmd.AddCommand(artifactPublishCommand()) }

type publication struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

func publicationRequest(cmd *cobra.Command, id string, body io.Reader) (publication, error) {
	var op publication
	base, err := cmd.Flags().GetString("publication-url")
	if err != nil {
		return op, err
	}
	method, path := http.MethodPost, "/api/v1/publish"
	if id != "" {
		if _, err := uuid.Parse(id); err != nil {
			return op, fmt.Errorf("invalid publication ID")
		}
		method, path = http.MethodGet, path+"/"+id
	}
	res, err := platformRequest(cmd.Context(), base, method, path, body)
	if err != nil {
		return op, err
	}
	defer res.Body.Close()
	if err = json.NewDecoder(io.LimitReader(res.Body, apiResponseLimit)).Decode(&op); err != nil {
		return op, err
	}
	if _, err := uuid.Parse(op.ID); err != nil || (id != "" && op.ID != id) {
		return op, fmt.Errorf("invalid publication response")
	}
	switch op.Status {
	case "Succeeded", "Running":
		return op, nil
	case "Failed":
		return op, fmt.Errorf("publication %s failed: %s", op.ID, op.Error)
	default:
		return op, fmt.Errorf("unknown publication state %q", op.Status)
	}
}

func artifactPublishCommand() *cobra.Command {
	var app string
	var async bool
	cmd := &cobra.Command{Use: "publish <artifact>", Short: "Build an OCI Scroll and publish its UI to an App", Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) error {
		ref, err := registry.ParseReference(args[0])
		if err != nil || ref.Reference == "" {
			return fmt.Errorf("provide a tagged or digest-pinned Scroll")
		}
		if _, err = uuid.Parse(app); err != nil {
			return fmt.Errorf("invalid App ID")
		}
		data, err := json.Marshal(map[string]string{"appId": app, "artifact": args[0]})
		if err != nil {
			return err
		}
		op, err := publicationRequest(cmd, "", bytes.NewReader(data))
		if err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), op.ID)
		for !async && op.Status == "Running" {
			select {
			case <-cmd.Context().Done():
				return cmd.Context().Err()
			case <-time.After(2 * time.Second):
			}
			op, err = publicationRequest(cmd, op.ID, nil)
			if err != nil {
				return err
			}
		}
		return nil
	}}
	cmd.PersistentFlags().String("publication-url", platformURL()+"/operator", "Operator publication gateway")
	cmd.Flags().StringVar(&app, "app", "", "Target App UUID")
	_ = cmd.MarkFlagRequired("app")
	cmd.Flags().BoolVar(&async, "no-wait", false, "Print the publication ID and return immediately")
	cmd.AddCommand(&cobra.Command{Use: "status <id>", Short: "Read the operator's publication result", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		op, err := publicationRequest(cmd, args[0], nil)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(op)
	}})
	return cmd
}
