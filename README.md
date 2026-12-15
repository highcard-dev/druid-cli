# Druid CLI

`druid` is an MIT-licensed client for the Druid Operator, Core, and OCI
registries. The [Druid Operator and runtime](https://github.com/highcard-dev/monorepo/pull/406)
own deployment reconciliation and worker execution.

Download the client from [GitHub Releases](https://github.com/highcard-dev/druid-cli/releases)
or install from source with `go install github.com/highcard-dev/druid-cli/cmd/druid@latest`.
For a local checkout, `make build` outputs `bin/druid`.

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
Declare the built files in your local Scroll.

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
resolve the same layer paths. See the [two-browser example](examples/README.md).

**Omitting chunks now includes all files under data/&lt;volume&gt;/ in one layer.**
Review the preview for local or sensitive files. Warnings do not stop a push.
Declare `chunks: []` for an installation-only volume. Explicit paths are
relative to the volume directory. Use forward slashes even on Windows.
A single `path: .` includes the whole volume. Missing chunks warn because an
installation command can generate them.

Every mount and UI package must name a declared volume. Top-level `chunks` is invalid.
Scroll YAML is strict. Unknown fields fail parsing and host environment
variables are no longer interpolated. HTTP exposure and anonymous access are
separate. Use `access: public` only for an intentionally public HTTP service,
or declare specific method and path exceptions with `publicRoutes`.

### Discover deployment resources

After login, run `druid deployments plans ARTIFACT` for plan identifiers,
`druid deployments repositories` for private/public registry links and
`druid deployment ID apps` for Apps linked to the deployment.
`druid deployment ID endpoints` reports assigned URLs and effective HTTP rules.
An assigned HTTPS URL alone grants no anonymous access. Use publicRoutes for
intentional exceptions. Set DRUID_OPERATOR_URL for custom platforms.

Use `druid apps validate --scroll scroll.yaml` offline to check the WASM header,
asset paths, file presence and appearance before `druid app ID publish`.
This does not compile or execute the WASM. Upload stages go to stderr.
After deployment use `druid deployment ID verify-endpoint http /health`.
This is an anonymous GET without redirect following. Repeat for each public path.
Validation decodes PNGs and checks icon and wallpaper dimensions. File upload
progress reports bytes sent, waiting for storage, and periods without activity.
