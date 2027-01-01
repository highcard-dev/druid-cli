# Druid CLI

`druid` is an MIT-licensed client for the Druid Operator, Core, and OCI
registries. The [Druid Operator and runtime](https://github.com/highcard-dev/monorepo/pull/406)
own deployment reconciliation and worker execution.

Download the client from [GitHub Releases](https://github.com/highcard-dev/druid-cli/releases)
or install from source with `go install github.com/highcard-dev/druid-cli/cmd/druid@latest`.
For a local checkout, `make build` outputs `bin/druid`.

## Start a project

Run `npx --yes @highcard-dev/druid-cli@latest init` for the wizard, or use
`npm install -g @highcard-dev/druid-cli` to install the native `druid` command.
The npm launcher selects the release binary for macOS or Linux (x64 and arm64)
or Windows (x64). Keep optional dependencies enabled.

```sh
druid init
druid templates list
druid init my-app --template starter --yes
druid init my-game --template game --mcp codex,cursor --mcp-auth oauth --yes
druid init website --template static-web --no-mcp --yes
druid templates pull shared-counter ./example
```

Use an empty or new directory. Pass `--yes` for defaults without prompts.
UI projects need Node.js 24 and Rust with the `wasm32-unknown-unknown` target.
Use `--no-install` to skip npm install. Validate server projects with
`druid validate --strict ./scroll` from the generated directory.

Detected clients get project-local MCP settings with guest access. Use
`--mcp-auth oauth` for sign-in or `--no-mcp` to skip. Existing Druid
connections are preserved. Reopen the project if your agent requires it.

Templates use `artifacts.druid.gg/druid-team/template-<name>:latest`.
Pin a commit with `<name>:<sha>` or pass a full OCI reference. The CLI
leaves dependency installation for custom templates to you.

Each npm package trusts the `build.yml` workflow in `highcard-dev/druid-cli`
through GitHub Actions OIDC. Retry the npm job independently of the native release.

## Work with a running deployment

Set `DRUID_OPERATOR_URL` to the Operator's public runtime API base URL, and run
`druid login` to approve the CLI in your browser. The CLI saves the session in your system credential store. Set `DRUID_AUTH_URL` to use a different Better Auth base URL. You can also set the URL per
invocation with `--operator-url`.

| Command | Operation |
| --- | --- |
| `druid deployments list` | List your deployments |
| `druid deployments summon <artifact> --plan <slug>` | Summon a Scroll |
| `druid deployment <id> delete [--purge]` | Delete a deployment and optionally its data |
| `druid deployment <id> backup <target-ref>` | Write a backup to an OCI registry |
| `druid deployment <id> health` | Show runtime health |
| `druid deployment <id> inspect` | Show the parsed Scroll |
| `druid deployment <id> release` | Show the installed Scroll digest |
| `druid deployment <id> update <repository@sha256:digest>` | Ask the Operator to check registry access and install the pinned revision |
| `druid deployment <id> queue` | Show queued commands and procedure status |
| `druid deployment <id> ports` | Show runtime ports |
| `druid deployment <id> run <command> [--wait]` | Run an existing Scroll command |
| `druid deployment <id> console list` | List console IDs |
| `druid deployment <id> console logs <console>` | Stream a console's output |
| `druid deployment <id> ui publish <app-id>` | Publish a bundle built in the cluster |

Read commands emit JSON, except for the console stream.

## Package a Scroll

Use `druid login` for private Scrolls on `artifacts.druid.gg`. The CLI exchanges
the saved Druid session or API key for a short-lived repository credential.
Set `DRUID_REGISTRY_HOST` for a self-hosted Druid registry.

For the Druid registry, `druid push` and `druid pull` use the Druid session,
even if an older registry password is saved. Hosted publisher jobs use
their mounted grants. For third-party registries, provide credentials in the
`registries` list in the CLI config file.

Use `druid validate <directory>`
to check a Scroll, `druid push <registry>/<project>/<name>:<tag> <directory>` to
package and upload it, or `druid pull <reference> [directory]` to fetch it.
A successful push prints its immutable OCI reference to stdout. Named volume
chunks are packaged from `data/<volume>/`, using the volume declaration in
`scroll.yaml`.

## Publish an App

Set `DRUID_API_URL` to override the default Core URL (`https://api-selfhosted.druid.gg/core`). An App has a stable ID and its own visibility.
Prefer an artifact publication. Sign in with `druid login` and choose a private repository owned by your account.

```sh
druid validate --strict ./scroll
artifact=$(druid push "$repository:$tag" ./scroll)
druid publish "$artifact" --app "$app"
```

The operator runs `ui.buildcommand` from the exact digest, uploads the complete bundle and links its revision. The command prints the operation ID and waits by default. Use `--no-wait` and `druid publish status <id>` for asynchronous builds. Review the project before sharing its source separately.

### Direct upload

Direct publication removes the Scroll association from the active revision and disables remixing. Declare the built files in your local Scroll.

```yaml
ui:
  wasm: dist/game.wasm
  assets: [dist/help.png]
  appearance:
    accentColor: "#4A90E2"
    icon: branding/icon.png
    wallpaper: branding/wallpaper.png
```

```sh
app=$(druid apps create --name game --public | jq -r .id)
druid app "$app" publish
druid app "$app" visibility private
```

`druid apps list` shows your Apps. `druid apps explore` lists public Apps with a live bundle.
All appearance fields are optional. Omitted values preserve the App's appearance.
PNG paths resolve from the UI root, including `ui.volume` or `--bundle-root`.
Use a square 64–512 px icon up to 1 MiB and a landscape wallpaper up to 3840×2160
and 8 MiB. An owner publish uploads those images through Core as App metadata.
The same publisher runs inside Kubernetes with a deployment credential mounted at
`DRUID_TOKEN_FILE`, which publishes the bundle without changing the App appearance.

## API generation

`make generate-api` generates both Go clients with `oapi-codegen`.
[The Operator contract](api/operator.openapi.yaml) documents the owner-facing
routes mounted by the embedded runtime. Refresh the Core client from a running
service with `bash scripts/refresh-publish-openapi.sh "$DRUID_API_URL/api-json"`.

## Scroll file selection

Use `druid validate --strict <directory>` before publishing. The CLI and runtime
use [scroll.Service](https://github.com/highcard-dev/scroll/tree/v0.0.2) to
resolve the same layer paths. See the [two-browser example](https://github.com/highcard-dev/scrolls/tree/master/templates/shared-counter).

**Omitting chunks now includes all files under data/&lt;volume&gt;/ in one layer.**
Review the preview for local or sensitive files. Warnings do not stop a push.
Declare `chunks: []` for an installation-only volume. Explicit paths are
relative to the volume directory. Use forward slashes even on Windows.
A single `path: .` includes the whole volume. Missing chunks warn because an
installation command can generate them.

Every mount and UI package must name a declared volume. Top-level `chunks` is invalid.
Scroll YAML is strict. Unknown fields fail parsing and host environment
variables are never interpolated. Set `internal: true` to suppress the external
endpoint. HTTP requires authentication unless a `publicRoutes` rule matches.
Omit the method only to allow every verb. A methodless `PathPrefix` of `/`
makes every HTTP request public. Remove the retired `visibility` and `access`
fields before validation. Set DRUID_OPERATOR_URL for custom platforms.

### Validate an MCP server

Declare a fixed port such as `{name: tools, protocol: mcp, port: 8000}` under
`ports`. Run `druid validate --strict .` to check the package and see the HTTP
binding, path (default `/mcp`) and POST access. A public GET health check
leaves MCP owner-only. Use `mcpPath: /tools` for a custom path. Internal
ports have no assigned endpoint. Keep this metadata in scroll.yaml when
pushing the artifact. Directory publication is a separate dashboard action.

### Provider Apps from a finite job

A dedicated Scroll command with only `app:create` and no target can run

```sh
druid platform create-provider --name "Dock" --operation "$OPERATION_UUID"
```

The runtime supplies DRUID_API_URL and DRUID_TOKEN_FILE. Keep the operation
UUID and name stable across retries. The command prints the owner-held App
ID. Set it as identity.app_id on a separate finite app:publish command,
then use `druid app "$DRUID_APP_ID" publish --scroll /job/scroll.yaml --bundle-root /job`.
Creation cannot publish. Do not mount these credentials in the frontend.
