# Druid CLI

`druid` is an MIT-licensed client for the Druid Operator, Core, and OCI
registries. The [Druid Operator and runtime](https://github.com/highcard-dev/monorepo/pull/406)
own deployment reconciliation and worker execution.

Download the client from [GitHub Releases](https://github.com/highcard-dev/druid-cli/releases)
or install from source with `go install github.com/highcard-dev/druid-cli/cmd/druid@latest`.
For a local checkout, `make build` outputs `bin/druid`.

## Work with a running deployment

Set `DRUID_OPERATOR_URL` to the Operator's public runtime API base URL, and
`DRUID_API_TOKEN` to your Druid bearer token. You can also set the URL per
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
| `druid deployment-ui list <deployment>` | Show deployment UI packages |

Read commands emit JSON, except for the console stream.

## Package a Scroll

Use `druid login` for OCI registry credentials. Use `druid validate <directory>`
to check a Scroll, `druid push <registry>/<project>/<name>:<tag> <directory>` to
package and upload it, or `druid pull <reference> [directory]` to fetch it.
A successful push prints its immutable OCI reference to stdout. Named volume
chunks are packaged from `data/<volume>/`, using the volume declaration in
`scroll.yaml`.

## Publish a standalone Druid UI

Build the WASM and assets locally or in CI. Declare the output in `scroll.yaml`.

```yaml
ui:
  public:
    wasm: public/game.wasm
    assets:
      - public/images/game.png
      - public/audio/music.ogg
```

Paths are relative to the Scroll directory. If the UI declares a named
`volume`, the CLI reads the files relative to `data/<volume>/`.

Set `DRUID_API_URL` to the Core API base URL or the gateway's Core URL
including its `/core` prefix. Use the same `DRUID_API_TOKEN` for authenticated
publishing.

```sh
release=$(druid push "$SCROLL_REPOSITORY:$SCROLL_TAG" .)
druid publish ./scroll.yaml --release "$release"
druid ui list
druid ui show "$OWNER_ID" "$SCROLL_NAME"
```

Core reads the pinned Scroll file, signs one PUT URL per declared file, and
publishes the version after all files arrive. The CLI uploads directly to
object storage and prints the public WASM URL.

## API generation

`make generate-api` generates both Go clients with `oapi-codegen`.
[The Operator contract](api/operator.openapi.yaml) documents the owner-facing
routes mounted by the embedded runtime. Refresh the Core client from a running
service with `bash scripts/refresh-publish-openapi.sh "$DRUID_API_URL/api-json"`.
