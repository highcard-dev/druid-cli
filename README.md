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
| `druid health <deployment>` | Show runtime health |
| `druid inspect <deployment>` | Show the parsed Scroll |
| `druid release <deployment>` | Show the installed Scroll digest |
| `druid queue <deployment>` | Show queued commands and procedure status |
| `druid ports <deployment>` | Show runtime ports |
| `druid run <deployment> <command> [--wait]` | Run an existing Scroll command |
| `druid console list <deployment>` | List console IDs |
| `druid console logs <deployment> <console>` | Stream a console's output |
| `druid deployment-ui publish <deployment> <app-id>` | Publish a bundle built in the cluster |

Read commands emit JSON, except for the console stream.

## Package a Scroll

Use `druid login` for private Scrolls on `artifacts.druid.gg`. The CLI exchanges
the saved Druid session or API key for a short-lived repository credential.
Set `DRUID_REGISTRY_HOST` for a self-hosted Druid registry.

To use an existing Harbor robot, configure its project with
`druid registry login --host artifacts.druid.gg/<project> -u "$HARBOR_USER" -p "$HARBOR_PASSWORD"`.
A matching registry credential takes precedence over a Druid session.
A cloud publisher job uses its mounted repository grant exclusively and reloads
it during upload. The same registry login command supports third-party registries.

Use `druid validate <directory>`
to check a Scroll, `druid push <registry>/<project>/<name>:<tag> <directory>` to
package and upload it, or `druid pull <reference> [directory]` to fetch it.
A successful push prints its immutable OCI reference to stdout. Named volume
chunks are packaged from `data/<volume>/`, using the volume declaration in
`scroll.yaml`.

## Publish an App

Set `DRUID_API_URL` to override the default Core URL (`https://api.druid.gg/core`). An App has a stable ID and its own visibility.
Declare the built files in your Scroll and push it to your registry project.

```yaml
ui:
  wasm: dist/game.wasm
  assets: [dist/icon.png]
```

```sh
release=$(druid push "$repository:release" .)
app=$(druid app create --name game --public | jq -r .id)
druid app publish "$app" --release "$release"
druid app visibility "$app" private
```

`druid app list` shows your Apps. `druid app explore` lists public Apps with a live bundle.
`druid publish <app-id>` is a shortcut for `druid app publish <app-id>`.
The same publisher runs inside Kubernetes with a deployment credential mounted at `DRUID_TOKEN_FILE`.

## API generation

`make generate-api` generates both Go clients with `oapi-codegen`.
[The Operator contract](api/operator.openapi.yaml) documents the owner-facing
routes mounted by the embedded runtime. Refresh the Core client from a running
service with `bash scripts/refresh-publish-openapi.sh "$DRUID_API_URL/api-json"`.
