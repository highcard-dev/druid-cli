package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func platformURL() string {
	if base := os.Getenv("DRUID_PLATFORM_URL"); base != "" {
		return strings.TrimRight(base, "/")
	}
	return "https://api-selfhosted.druid.gg"
}

func registerPlatformCommands(root, deployment *cobra.Command) {
	var address, plan, kind, icon string
	var idle, purge bool
	deployments := &cobra.Command{Use: "deployments", Short: "List and summon deployments"}
	deployments.PersistentFlags().StringVar(&address, "platform-url", platformURL(), "Druid platform gateway URL")
	deployment.PersistentFlags().StringVar(&address, "platform-url", platformURL(), "Druid platform gateway URL")
	list := &cobra.Command{Use: "list", Short: "List your deployments", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		res, err := platformRequest(cmd.Context(), address, http.MethodGet, "/engine/api/v1/deployments", nil)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		var entries []json.RawMessage
		if err := json.NewDecoder(io.LimitReader(res.Body, apiResponseLimit)).Decode(&entries); err != nil {
			return err
		}
		if entries == nil {
			entries = []json.RawMessage{}
		}
		if outputFormat(cmd) == "json" {
			return jsonOutput(cmd, entries)
		}
		body, err := json.Marshal(entries)
		if err != nil {
			return err
		}
		return (responseView{title: "Deployments", columns: []tableColumn{
			{"NAME", "name"}, {"STATUS", "status"}, {"PLAN", "plan"}, {"DEPLOYMENT ID", "id"},
		}}).write(cmd, body)
	}}
	summon := &cobra.Command{Use: "summon <artifact>", Short: "Summon a Scroll and print its deployment ID", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		body := map[string]any{"selection": map[string]string{"plan": plan, "type": kind}, "artifact": args[0], "idle": idle, "icon": icon}
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		res, err := platformRequest(cmd.Context(), address, http.MethodPost, "/core/v1/mana/deployment", bytes.NewReader(data))
		if err != nil {
			return err
		}
		defer res.Body.Close()
		var deployment struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(io.LimitReader(res.Body, apiResponseLimit)).Decode(&deployment); err != nil {
			return err
		}
		if deployment.ID == "" {
			return fmt.Errorf("Core returned no deployment ID")
		}
		return valueResult(cmd, "Deployment summoned", "id", deployment.ID)
	}}
	summon.Flags().StringVar(&plan, "plan", "", "Platform plan slug")
	_ = summon.MarkFlagRequired("plan")
	summon.Flags().StringVar(&kind, "type", "Full", "Deployment type")
	summon.Flags().StringVar(&icon, "icon", "basic", "Deployment icon")
	summon.Flags().BoolVar(&idle, "idle", false, "Prepare the Scroll without starting its server")
	remove := &cobra.Command{Use: "delete", Short: "Delete an owned deployment", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		id := resourceID(cmd)
		if id == "" || id == "." || id == ".." || url.PathEscape(id) != id {
			return fmt.Errorf("expected a deployment ID")
		}
		path := "/engine/api/v1/deployment/" + id
		if purge {
			path += "?purge=true"
		}
		res, err := platformRequest(cmd.Context(), address, http.MethodDelete, path, nil)
		if err != nil {
			return err
		}
		if err := res.Body.Close(); err != nil {
			return err
		}
		title := "Deployment deleted"
		if purge {
			title = "Deployment and runtime data deleted"
		}
		return successResult(cmd, title, map[string]any{"id": id, "purge": purge})
	}}
	remove.Flags().BoolVar(&purge, "purge", false, "Delete the deployment's runtime data")
	deployments.AddCommand(list, summon)
	deployment.AddCommand(remove)
	root.AddCommand(deployments)
}

func platformRequest(ctx context.Context, address, method, path string, body io.Reader) (*http.Response, error) {
	session, err := loginCredential()
	if err != nil {
		return nil, err
	}
	res, err := platformBearerRequest(ctx, address, session, method, path, body)
	if err != nil {
		return nil, err
	}
	if err := checkAPIResponse(res); err != nil {
		res.Body.Close()
		return nil, err
	}
	return res, nil
}

func platformBearerRequest(ctx context.Context, address, token, method, path string, body io.Reader) (*http.Response, error) {
	if err := validateAuthURL(address); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(address, "/")+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return newAPIHTTPClient(2 * time.Minute).Do(req)
}
