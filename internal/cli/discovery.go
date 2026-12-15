package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

func defaultOperator(platform string) string {
	if value := os.Getenv("DRUID_OPERATOR_URL"); value != "" {
		return value
	}
	switch strings.TrimRight(platform, "/") {
	case "https://api-selfhosted.druid.gg":
		return "https://deployments.druid.gg"
	}
	return ""
}

func registerDiscovery(all, one *cobra.Command, address *string) {
	get := func(cmd *cobra.Command, path string, output any) error {
		token, err := druidBearerToken()
		if err != nil {
			return err
		}
		res, err := platformBearerRequest(cmd.Context(), *address, token, "GET", path, nil)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if err := checkAPIResponse(res); err != nil {
			return fmt.Errorf("%s: %w", cmd.Name(), err)
		}
		return json.NewDecoder(io.LimitReader(res.Body, apiResponseLimit)).Decode(output)
	}
	show := func(cmd *cobra.Command, path string) error {
		var result json.RawMessage
		if err := get(cmd, path, &result); err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}
	all.AddCommand(&cobra.Command{Use: "plans ARTIFACT", Short: "List plan identifiers and prices for an artifact", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return show(cmd, "/scrolls/v1/plans?artifact="+url.QueryEscape(args[0]))
	}}, &cobra.Command{Use: "repositories", Short: "List registry repositories, private sources and public destinations", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return show(cmd, "/core/v1/registry/repositories")
	}})
	one.AddCommand(&cobra.Command{Use: "endpoints", Short: "List assigned URLs, access and anonymous routes", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		id := resourceID(cmd)
		if id == "." || id == ".." || url.PathEscape(id) != id {
			return fmt.Errorf("invalid deployment ID")
		}
		return show(cmd, "/engine/api/v1/deployment/"+id+"/endpoints")
	}}, &cobra.Command{Use: "apps", Short: "List your Apps linked to this deployment", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		var apps []map[string]any
		if err := get(cmd, "/core/v1/apps/mine", &apps); err != nil {
			return err
		}
		matches := make([]map[string]any, 0)
		for _, app := range apps {
			if app["deploymentId"] == resourceID(cmd) {
				matches = append(matches, app)
			}
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(matches)
	}})
}
