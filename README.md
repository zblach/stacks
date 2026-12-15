# stacks

[![CI](https://github.com/zblach/stacks/actions/workflows/ci.yml/badge.svg)](https://github.com/zblach/stacks/actions/workflows/ci.yml) [![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Lint and manage a directory of Docker Compose stacks, one stack per subdirectory. `stacks` checks the workspace together, so it can catch cross-stack issues such as missing proxy middleware or duplicate router names. It gates `up` and `update` on lint errors; Compose still runs the containers.

The Go binary uses [compose-go](https://github.com/compose-spec/compose-go) to read Compose files and [CEL](https://cel.dev) to evaluate rules. It has no daemon and does not call the Docker API.

<img src="docs/status.png" alt="Example stacks status table" width="900">

<img src="docs/lint.png" alt="Example stacks lint report" width="900">

## Install

With [mise](https://mise.jdx.dev/):

```toml
[tools]
"github:zblach/stacks" = "latest"
```

Releases provide static binaries for Linux and macOS, amd64 and arm64. Archives include checksums and build provenance. You can also install from source with `go install github.com/zblach/stacks/cmd/stacks@latest`.

You need a Compose command on `PATH` (default: `docker compose`). Set `compose.command` if you use a standalone `docker-compose` binary or another compatible command.

## Quick start

```sh
stacks config prompt             # ask an agent to draft config.yaml
stacks config validate config.yaml
stacks lint
stacks status
stacks up
```

By default, stacks are found under `~/custom_apps`, one directory per stack. Set `root` in the config, `STACKS_ROOT`, or `--root` to choose another directory.

## Configure

The config file is `~/.config/stacks/config.yaml` (or `$XDG_CONFIG_HOME/stacks/config.yaml`). Use `STACKS_CONFIG` or `--config` to select another file. Unknown keys are errors.

```yaml
root: ~/custom_apps
compose:
  command: [docker, compose]
traefik:
  enabled: true                  # omit to detect from labels/settings; false disables its rules
  require:
    - kind: forwardAuth          # default requirement; [] turns it off
updates:
  source: registry               # or wud
  wud:
    url: https://wud.example.com
    auth_header_file: ~/.config/stacks/wud-auth
monitor:                         # omit: on when a Gatus service runs in the workspace
  writer: gatus                  # or none
  alerts: [ntfy]                 # attached to every endpoint, with a logs link
lint:
  rules_dirs: [~/.config/stacks/rules]
  disable: [security/image-floating]
```

`stacks config prompt` prints a prompt with the JSON Schema and supported integrations. It asks an agent to inspect the Compose workspace and propose a config; it does not write the file. Use `stacks config schema` to print the schema and `stacks config validate FILE` to validate a draft. WUD credentials belong in a separate mode-0600 header file, never in config.

Rules for optional integrations activate when selected or detected:

- Traefik: `traefik.enabled: true`, or detected labels/settings. `false` disables its rules.
- WUD: `updates.source: wud` or `wud.*` labels.
- Homepage: Homepage config or `homepage.*` labels.
- Monitor: `monitor.writer`, or a Gatus service in the workspace (see [Monitoring](#monitoring)).
- Dozzle: a Dozzle service, or `monitor.logs.labels: true`.

Compose, security, socket-access, and published-port rules always run unless disabled explicitly with `lint.disable`. Ports are checked independently of Traefik; declare intentional published ports with a reason under `x-stacks.ports`.

Coming from 0.1? `stacks migrate-config` prints a config from the old environment variables and files; `--write` saves it.

## Commands

| Command | What it does |
| --- | --- |
| `stacks lint [stack[/service]...]` | Report workspace, stack, and service findings. Defaults to enabled stacks. |
| `stacks status [stack...]` | Show container state, ports, hosts, and Compose drift. |
| `stacks list` / `stacks refs [name]` | List stacks or inspect cross-stack references; `--dangling` finds broken ones. |
| `stacks up [stack...]` | Lint, then run Compose `up -d`. |
| `stacks pull` / `stacks down` | Run Compose in selected stacks; `down` asks before stopping them. |
| `stacks update [stack...]` | Find newer image tags, show a batch diff, ask once, then pull and recreate. |
| `stacks edit <stack>` | Edit all Compose inputs together, lint the merged result, then settle it. |
| `stacks new <name>` | Create a stack from an edited sample and apply house conventions. |
| `stacks settle [--fix] [stack...]` | Format, lint, and reconcile the declared enabled state with running containers. |
| `stacks fmt [--check]` / `stacks style` | Normalize labels or inspect the inferred house style. |
| `stacks monitor [--check\|--list\|--stdout]` | Write the uptime monitor's endpoints (Gatus) from routers and services; settle runs it too. |
| `stacks disable` / `stacks enable` | Set or clear `x-stacks.disabled`; neither starts nor stops containers by itself. |
| `stacks rules` | `list`, `show <id>`, and `test` inspect and exercise rules. |
| `stacks config` | `prompt`, `schema`, and `validate FILE` help create and check config. |

Name stacks explicitly in scripts, or pass `--yes` to answer prompts automatically. `lint --format json` is available for tooling. Errors exit 1.

## Rules

Built-in rules cover Compose validity, security, socket access, published ports, Traefik, WUD, Homepage, monitoring, Dozzle links, and leftover 0.1 `stacks.*` labels. `stacks rules list` shows each rule's ID, level, scope, and ruleset. Optional integrations stay dormant until selected or detected.

Add `*.yaml` files to `lint.rules_dirs` to add rules. A matching rule ID replaces its built-in counterpart.

```yaml
ruleset: house
rules:
  - id: house/owner
    level: warn
    scope: service
    doc: Every service names an owner.
    check: '!("owner" in service.x)'
    message: "'missing x-stacks.owner'"
```

Rules use CEL over `service`, `stack`, `workspace`, `config`, and typed integration facts. Each rule can include firing and passing Compose examples; `stacks rules test` runs them.

## Stack metadata

`x-stacks` keeps stacks-specific settings in Compose files. For example:

```yaml
x-stacks:
  disabled: true
  lint:
    ignore: [security/image-floating]

services:
  app:
    ports: ["6881:6881/udp"]
    x-stacks:
      ports: {"6881": bittorrent peers}
```

Disabling a stack excludes it from default targets. A published port needs a reason even when you use a proxy; port policy is independent of Traefik.

## Monitoring

No compose file carries monitor labels. `stacks monitor` derives one endpoint per routed service from facts stacks already has and writes them to a single generated file:

- **URL:** the internal one, `http://<container_name>:<loadbalancer port><path>`, so probes skip the auth gate. The path is `x-stacks.monitor.path`, else the URL path of the service's HTTP healthcheck (curl, wget or Python's `http.client`), else `/`.
- **Grouping:** by stack. Disabled stacks get no endpoints.
- **Where:** Gatus merges every YAML file in a `GATUS_CONFIG_PATH` directory, so stacks writes `stacks.yaml` beside your hand-written `config.yaml` (storage, ui, alerting), found through the Gatus service's bind mount. Set `monitor.output` to override.
- **Logs:** with Dozzle in the workspace, each endpoint's alerts carry `https://<dozzle>/show?name=<container>`, the file adds a Logs header button, and `settle --fix` writes `dev.dozzle.url` on routed services so Dozzle links back to the app. Gatus has no per-endpoint link field, so alerts are where the link lands.

`settle` regenerates the file after every edit, and `monitor/stale` catches the rest. Override or opt out per service:

```yaml
services:
  qbittorrent:
    x-stacks:
      monitor:
        path: /api/v2/app/version   # name, group, port, url, interval, conditions too
        tcp: [6881]                 # also probe these container ports by connect
  postgres:
    x-stacks:
      monitor: {skip: internal to book_orbit, healthcheck covers it}
```

The `monitor` rules: `monitor/stale` and `monitor/setup` (errors), `monitor/unreachable` (the monitor shares no network with a probed service), `monitor/uncovered` (a router or declared port with no probe and no skip reason), and `monitor/healthcheck-missing` (say why with `x-stacks.monitor.healthcheck: <reason>` when the image provides one).

## House style

`stacks new` and `stacks settle --fix` learn conventions from existing stacks, then apply configured overrides. Fixes cover names, Traefik routing, socket-proxy replacement, security defaults, secret migration to `.env`, and update-tracker metadata when WUD is selected. `stacks style` shows inferred and configured values; `stacks style --write` pins the inferred values in config.

## Development

```sh
mise install
go test ./...
go vet ./...
go tool govulncheck ./...
go run ./cmd/stacks --root tests/fixtures/root lint
```

CI runs formatting, vet, race-enabled tests, rule examples, and `govulncheck`. Release builds target Linux and macOS on amd64 and arm64, after CI passes.

## Limits

- `update` cannot rewrite image references that use `${VARS}`; it reports those for manual changes.
- Findings inside Compose `include` or `extends` inputs may point to the including file.
- `fmt` skips files when it cannot preserve comments safely.

See [the 0.2 design notes](docs/design-0.2.md) for package boundaries and implementation details.

## License

[MIT](LICENSE)
