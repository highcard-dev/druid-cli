# CLI command layout

Place future platform operations under `druid platform`. Keep local Scroll
validation and packaging independent of hosted credentials. Preserve existing
command paths until their migration is explicitly requested.

Check the current command tree with `druid --help` and subcommand help before
writing instructions. Use the platform MCP tools or dashboard for discovery
when the CLI has no corresponding command. Never document proposed commands
as available. Run `go test ./...` and `make validate-api` before shipping.

Use the shared Scroll validator and packaging plan for MCP. Preserve the named
port descriptor. Derive routing and access with Transport and MCPEndpoint.
Keep push stdout machine-readable and discovery on Druid MCP or the dashboard.
