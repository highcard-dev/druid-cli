# Druid CLI

This repository contains the Druid runtime tools for packaging Scrolls as OCI artifacts, serving the local runtime daemon, and controlling daemon-managed Scrolls.

A good use case is to let it run inside of a docker container. It will give additional insights and management abilities.

The current runtime backends are Docker for local development and Kubernetes for in-cluster or kubeconfig-backed cluster operation.

## Installation

We publish [releases on Github](https://github.com/highcard-dev/druid-cli/releases).

You can easlily install druid-cli on Linux by running:

```bash
curl -L -o druid "https://github.com/highcard-dev/druid-cli/releases/latest/download/druid" && sudo install -c -m 0755 druid /usr/local/bin
```

Also consider our installation documentation: [https://docs.druid.gg/cli/introduction](https://docs.druid.gg/cli/introduction)

## Scroll OCI manifest

The Druid CLI uses a **so called Scroll** to describe container-backed commands.
A scroll can also include files.
A Scroll is an OCI Artifact, so it is easy to distribute with registries like Dockerhub.

## Features

### Binaries

This repository builds two runtime binaries:

- `apps/druid` -> `bin/druid`: daemon, REST-backed CLI, OCI commands, and internal worker mode.
- `apps/druid-coldstarter` -> `bin/druid-coldstarter`: coldstart gate binary included in the runtime image.

Build all binaries with:

```bash
make build
```

Common local flow:

```bash
druid daemon --runtime docker
druid login --host <host> -u <user> -p <password>
druid pull <artifact> [dir]
druid push [artifact] [dir]
druid create <artifact-or-path> [name]
druid run <id> <command>
druid describe <id>
```

For examples, omit `[name]` so each scroll derives its own id from `scroll.yaml`.

### UI package storage

The daemon owns S3 configuration and upload signing for both runtime backends.
Configure `--ui-s3-bucket`, `--ui-s3-public-base-url`, `--ui-s3-region`,
`--ui-s3-access-key`, and `--ui-s3-secret-key`. Optional settings are
`--ui-s3-endpoint`, `--ui-s3-prefix`, and `--ui-s3-session-token`.
The corresponding environment variables use `DRUID_UI_S3_` followed by
`BUCKET`, `PUBLIC_BASE_URL`, `REGION`, `ACCESS_KEY`, `SECRET_KEY`, `ENDPOINT`,
`PREFIX`, or `SESSION_TOKEN`; explicit flags take precedence.

Objects are stored at `<prefix>/<namespace>/<runtime>/<scope>/<request>/app.wasm`.
The namespace is `docker` for Docker deployments and the deployment's Kubernetes
namespace for Kubernetes deployments. Runtime backends execute the upload command
with a short-lived signed URL and never receive the S3 credentials.

### Dependency based command runner

The way commands are handled is described in the `scroll.yaml` and is similar to how Github Actions work, with support for long-running container commands.
Commands can also depend on each other.

### Web Server

There is a web server included, so you can control daemon-managed containers remotely.
There is also websocket support for stdout. TTY is also supported.

### Runtime backend

Runtime selection is daemon-only: start the daemon with `druid daemon --runtime docker`, then use `druid` to create, run, and inspect scrolls without passing a runtime. Docker runtime state stays in SQLite under the runtime state directory. Scroll specs and runtime data live together in one runtime root.

Agent tools are exposed through `/:id/mcp` and normal REST resource routes.
Existing queue, command-run/removal and UI-publication routes are registered once
and accept either their existing owner authentication or scoped workload credentials.
Other owner REST endpoints are unchanged.

REST paths below are relative to `/:id/api/v1`. Tool arguments are JSON bodies;
GET limits use `tail_lines` or `timeout_seconds` query parameters. Workload
responses use the same result objects as MCP. Existing owner handlers preserve
their previous response shapes and status codes.

| MCP tool | REST operation |
| --- | --- |
| `list_commands` | `GET /commands` |
| `create_command` | `POST /commands` |
| `remove_command` | `DELETE /scroll/commands/:command` |
| `run_command` | `POST /command` |
| `wait_for_command` | `GET /commands/:command/wait` |
| `get_queue` | `GET /queue` |
| `read_logs` | `GET /consoles/:console/logs` |
| `search_logs` | `POST /consoles/:console/logs/search` |
| `send_stdin` | `POST /consoles/:console/stdin` |
| `get_deployment_status` | `GET /status` |
| `publish_ui` | `POST /ui/packages/:scope/publish` |

`remove_command` requires `commands:remove`, stops the command and removes its
definition, queue/status and runtime containers. Its console/log access is also
removed; deployment data and other commands are retained. New OpenHands commands
request this permission; existing Kubernetes agents require explicit recreation
to gain it.

Kubernetes authorizes each tool request when it is accepted. An accepted command
wait may finish after its caller's credential is revoked (at most 30 seconds);
subsequent requests must pass authentication again.

Commands have no execution IDs. `run_command` acknowledges the command name and
`wait_for_command` observes its current status. Restarted/replaced runs are not
distinguished, and delayed status events from older containers may update the
current command status.

**Docker agent-tool caveat:** HTTP/MCP tool endpoints on the Docker runtime are
unauthenticated and ignore command permissions. Anyone who can reach them can
invoke every tool for any deployment, including command creation/execution,
stdin, log access and UI publication. Docker creates no workload credentials or
identity registry. Use it only for trusted, single-user local development; keep
the daemon proxy bound to loopback and do not expose it to untrusted networks or
multi-tenant workloads. Container workloads may also reach these endpoints.
Existing authentication on unrelated dashboard, management and worker routes is
unchanged. Kubernetes retains Pod-bound authentication and per-tool permissions.

Kubernetes runtime support is available with `druid daemon --runtime kubernetes` for in-cluster daemons or out-of-cluster daemons using kubeconfig. It stores daemon scroll state in ConfigMaps, materializes OCI artifacts through `druid worker pull` Jobs, and uses kubelet pod stats for procedure-level traffic checks. See `docs/kubernetes_runtime.md` for kubeconfig, RBAC, and PVC setup.

### Private application ports

Set `visibility: private` on a fixed, named port in `scroll.yaml`. A sibling procedure connects to `DRUID_PORT_<NAME>_INTERNAL_HOST` on the local port `DRUID_PORT_<NAME>`. On Kubernetes the address resolves to the port's ClusterIP Service. On Docker all procedures join a deployment-owned bridge and the listener receives a stable DNS alias. Recreating the producer keeps that name. Omitted visibility keeps the existing public routing behavior.

```yaml
ports:
  - {name: events, protocol: tcp, port: 5010, visibility: private}
```

Here `events` has no public routing target, Ingress, or Docker host binding. Developer tools have separate reserved ports: webdav (HTTP 8084), vscode (HTTP 3333), ssh (TCP 2222) and openhands (HTTP 8000). To give the entire deployment zero public targets, mark those four names private at their existing protocols and numbers as well. For existing deployments, upgrade the operator first so it can withdraw the last external reservation and Ingress. Then upgrade the daemon before switching a published port to private.

### Serving procedure readiness

A persistent command can declare a readiness check on its final container procedure. The named port must appear in that procedure's `expectedPorts`.

```yaml
readiness:
  kind: http
  port: web
  path: /health
```

Use `kind: tcp` and omit `path` for a TCP connect check. A new instance starts unready. HTTP status codes 200–399 or a successful TCP connection count toward readiness. The defaults are a five-second period, two-second timeout, one success to admit traffic and three consecutive failures to withdraw. Override them with `periodSeconds`, `timeoutSeconds`, `successThreshold`, `failureThreshold` or `initialDelaySeconds`. Existing streams can finish after withdrawal. Check the runtime ports API for the observed state and ready count.

Kubernetes uses a native Pod probe and a readiness-aware Service. Docker uses the configured Druid worker image to proxy the procedure's TCP connections, including HTTP and gRPC, through a stable frontend. Sibling procedures use the injected internal host and port. When adding a probe to a running, directly published Docker workload, stop and restart it to transfer the published socket. For cold start, use a finite wake command as a dependency of the persistent serving command so the wake listener can receive the first connection.

### Deployment secrets

Declare the environment names your deployed Scroll consumes in `scroll.yaml`. Descriptions and literal defaults are public artifact metadata.

```yaml
secrets:
  - name: DATABASE_PASSWORD
    description: Password for the deployment's database user
  - name: LOG_LEVEL
    default: info
```

Every container procedure from the installed Scroll receives these names. Adding or replacing a command through the API gives that command an ordinary environment without deployment secrets. A deployment override takes precedence over its default, including an explicitly empty string. A required key without a value blocks new launches and appears by name in the error. Restart the deployment to apply a rotation to serving processes.

Once the runtime record exists, replace the deployment’s overrides through the local daemon:

```sh
druid secrets replace <deployment-id> < overrides.json
```

The input is a JSON string map such as `{"DATABASE_PASSWORD":"example","LOG_LEVEL":""}`. Each write replaces the map. Sending `{}` clears it. The command reads standard input so values can be piped from a secret manager.

A remote client can send the same map to `PUT /{id}/api/v1/secrets` on the daemon’s public API using the deployment owner’s bearer token over HTTPS. `GET /{id}/api/v1/secrets` returns declarations and the names of configured overrides. Override values are write-only. For local administration, the CLI uses the owner-only daemon management socket.

Kubernetes stores overrides in a daemon-managed Secret owned by the runtime’s PVC and injects override values with `secretKeyRef`. Docker stores the map in a mode-0600 file outside workload roots and injects values as container environment variables. Host administrators can inspect Docker container environments.

## Documentation

Read more at https://docs.druid.gg/cli
