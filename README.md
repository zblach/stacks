# stacks

[![ci](https://github.com/zblach/stacks/actions/workflows/ci.yml/badge.svg)](https://github.com/zblach/stacks/actions/workflows/ci.yml) [![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

A linter and a gate for a directory of Docker Compose stacks, one per subdirectory (`~/custom_apps/<app>/compose.yaml` by default). It lints the whole workspace at once, so it can see things a single file can't, like a router in one stack using a middleware defined in another, or two stacks claiming the same `container_name`. It refuses `up` and `update` while a stack has errors. The edits it makes (`fmt`, `disable`, `enable`, `update`, `new`) go into `compose.yaml` itself, so the file is the only state and git is the history. Compose does the running.

0.2 is a rewrite in Go: one static binary, no yq, gum or bash. Compose files are read with [compose-go](https://github.com/compose-spec/compose-go), the same loader Compose uses. Rules are [CEL](https://cel.dev) expressions.

## Install

With [mise](https://mise.jdx.dev/):

```toml
[tools]
"github:zblach/stacks" = "latest"
```

Releases are `stacks_<version>_<os>_<arch>.tar.gz` for linux and darwin, amd64 and arm64, with checksums and build provenance attestations, which mise verifies. Or `go install github.com/zblach/stacks/cmd/stacks@latest`.

You also need Docker with Compose. stacks validates files with the loader from Compose 5.8, and `compose/host-version` warns when the configured compose is older. On a host whose provider ships an old `docker compose` plugin, install a standalone one for stacks alone (`mise use -g docker-compose`) and set `compose.command: [docker-compose]`.

Shell completion: `source <(stacks completion bash)` (also zsh, fish, powershell).

For an agent-assisted config draft, run `stacks config prompt` and give the output to
an agent with access to the Compose workspace. It includes the config schema and
supported integration choices. Validate the result with `stacks config validate FILE`.
`stacks config schema` prints the JSON Schema on its own.

Coming from 0.1: `stacks migrate-config` prints a `config.yaml` built from your old environment variables and `~/.config/stacks/` files. `--write` saves it.

## Configure

Everything is optional. The file is `~/.config/stacks/config.yaml` (or `$XDG_CONFIG_HOME/stacks/`, `STACKS_CONFIG`, `--config`). Unknown keys are an error, so a typo can't quietly switch a check off.

```yaml
root: ~/custom_apps                 # STACKS_ROOT, --root
compose:
  command: [docker-compose]         # default [docker, compose]; STACKS_COMPOSE
traefik:
  enabled: true                     # omit to detect Traefik from labels/settings; false disables its rules
  require:                          # every public router carries each of these
    - kind: forwardAuth             # the default: any forwardAuth middleware (chains are expanded)
    # - name: tinyauth@docker       # or a specific one; an empty list turns auth checks off
homepage:
  config: ~/custom_apps/homepage/config   # docker.yaml and settings.yaml, for server and group checks
updates:
  source: registry                  # or wud
  wud:
    url: https://wud.example.com
    auth_header_file: ~/.config/stacks/wud-auth   # one "Authorization: ..." line, mode 0600
style:                              # house style for new and settle --fix; learned from your stacks,
  host: "{name}.example.com"        # set any of these to pin them: network, entrypoint, host,
  router_name: "{name}-edge"        # router_name ({name} is the stack), middlewares
lint:
  rules_dirs: [~/.config/stacks/rules]            # your own rules (the default if it exists)
  disable: [homepage, security/image-floating]    # rulesets or rule IDs
  levels: {wud/tag-latest: error}                 # per-rule level overrides
```

Traefik rules run when enabled in config or detected from Traefik labels/settings.
WUD rules run when `updates.source: wud` is selected or any `wud.*` labels are
present. Homepage rules run when Homepage config or labels are found. Core Compose,
security, socket-access and published-port rules always run. `lint.disable` can still
disable any ruleset or rule explicitly.

Credentials never go in this file. The WUD header sits in its own 0600 file, and stacks refuses to read it if anyone else can.

## Use

```
stacks lint [stack[/service]...]     every finding, every stack (default: all enabled)
stacks status [stack...]             one table of containers, with DRIFT from compose.yaml
stacks up | pull | down [stack...]   compose in each stack; up is lint-gated, down asks
stacks update [stack...]             bump image tags in the files, one confirm, pull all, then up
stacks fmt [--check] [stack...]      labels as a sorted map; shows a diff, asks
stacks disable | enable <stack>...   set or clear x-stacks.disabled; offers the down or up
stacks new <name>                    paste an upstream sample, fix it up to house style, settle
stacks edit <stack>                  $EDITOR, lint before saving (like visudo), then settle
stacks settle [--fix] [stack...]     after a hand edit: (fix,) fmt, lint, bring what runs in line
stacks style [--write]               show the house style (pinned vs inferred); --write pins it
stacks refs [name] [--dangling]      cross-stack references, for renames
stacks rules list | show <id> | test
stacks config prompt | schema | validate <file>
stacks list [-l] | prune | migrate-config
```

Targets are stack names, or `all`. `lint` also takes `stack/service`. `lint`, `status` and `update` default to every enabled stack; the others ask with a picker, and fail without a terminal unless you name the stacks. `--yes` answers every question, for scripts. A run over several stacks ends with a summary, and the exit code is 1 if any of them failed.

- **lint** prints `LEVEL stack/service:line rule message`, ERROR first, then WARN, and INFO with `-v`. It reports every problem, not just the first: YAML errors, every schema error and every unset `${VAR:?}`, then the rules. `--only` and `--disable` take rulesets or rule IDs, and `--format json` is there for tooling. Errors exit 1. Resolved values (secrets from `.env`) are never printed.
- **status** DRIFT compares each container with the file, using compose's own `config --hash`. `changed` means the file or `.env` moved since the container was created, `not created` is a service with no container, `orphan` is a container for a service the file no longer has, and `disabled` is a disabled stack whose container is still running.
- **update** reads tags from each image's registry (anonymously; Docker Hub, ghcr.io, lscr.io, quay.io), or from WUD with `updates.source: wud`. A candidate must match `wud.tag.include` (or `x-stacks.update.tag`), else the current tag's own shape: `1.27.0` only moves to `d.d.d` tags, `v2.5.0-alpine` only to `vd.d.d-alpine`. Tags compare number by number. Every diff is shown before anything is written. After one confirm, every stack is gated and pulled before any is recreated. A stack that fails stays running as it was, but its file stays bumped. `--dry-run` writes nothing.
- **disable / enable** edit only `x-stacks.disabled`, keeping the rest of the file byte for byte. Neither stops or starts anything on its own: they offer the down or up, `--down`/`--up` skips the question, and `--no-down`/`--no-up` never does it. A disabled stack is left out of `all`, the defaults and the picker. Naming it still works, with a warning.
- **new** opens your editor on a scratch file. Paste an upstream compose sample (a ```` ```yaml ```` fence is fine), save, and it's fixed up to house style (below). You see one diff with notes, then write it, edit the paste again, or discard. Literal secrets go to the new `.env` (0600) and never reach the terminal. The stack is moved into place, with `data/`, only once written. `--from FILE` seeds the editor; `--from FILE --no-edit` does it all without asking, for scripts.
- **edit** opens copies of every Compose file next to the originals, so `.env` and relative paths resolve, and lints the merged copies against the whole workspace. The first copy's name doubles as the lock. If an original changed while you were editing, your versions are kept beside the originals with an `.edited` suffix.
- **settle** is what `edit` and `new` run afterwards, and what you run after vim, `git pull` or a patch: fmt, lint, then the enable/disable transition. With no stacks it settles the ones that differ from git HEAD. `--fix` first brings the file up to house style, with a diff and a question.
- **refs** lists router middlewares, traefik networks, `homepage.container`, and URLs whose host is a bare container name, in labels and env (it never prints values). Run `refs <name>` before a rename and `refs --dangling` after it.

### House style

`new` and `settle --fix` don't apply a template. They learn the conventions your other stacks already follow and apply them per provider, only where the provider applies:

| Fixer | Does |
| --- | --- |
| name | `name:` is the stack. A missing `container_name` becomes the stack (one service) or `stack-service`. Upstream `${VAR:-default}` knobs in `container_name`, `image`, `volumes` and `ports` collapse to their defaults, and the obsolete `version:` goes. |
| traefik | The HTTP port (well-known web ports, the only candidate, or it asks) is unpublished and routed instead: router and service named like yours (`{name}-bwalrus`), `Host()` on your domain, your entrypoint, network and middlewares. A service that's already routed is left alone. |
| socket-proxy | A `docker.sock` mount becomes a docker-socket-proxy sidecar, copied from the one you already run (image, socket path, `CONTAINERS=1`, `POST=0`), on an internal network. `DOCKER_HOST` is set. |
| security | restart, init, `cap_drop: [ALL]`, no-new-privileges. Literal values on `*PASSWORD`/`*SECRET`/`*TOKEN`/`*KEY` move to `.env` as `${KEY:?}`. Bare `${VAR}`s in environment get a `:?` guard. |
| wud | `wud.watch` and a `wud.tag.include` shaped like the image's tag, pinned to its major if yours are. Floating tags (`18`, `stable`) get `wud.watch.digest`. Only when you use WUD. |
| oidc | Never automatic: every app spells it differently. When the environment shows OIDC knobs, a note says how to switch from the middleware to native auth. |

What was learned is printed with the notes. `stacks style` shows each value and where it came from (config or inferred); `stacks style --write` pins the inferred ones into the config's `style:` section, after which the config wins and inference only fills fields you haven't set. Fixing twice changes nothing.

## Per-stack settings: `x-stacks`

Compose ignores `x-` keys, so stacks keeps its settings there, in the file and in git, rather than in labels:

```yaml
x-stacks:
  disabled: true
  lint:
    ignore: [security/image-floating]     # every service in the stack

services:
  qbittorrent:
    ports: ["8080:8080", "6881:6881/udp"]
    x-stacks:
      ports:
        "6881": bittorrent peers          # direct, non-HTTP, and why (quote the key: Compose wants strings)
      auth:
        exempt: native OIDC               # traefik/auth-missing doesn't apply
        native: set in the app's UI       # when its environment shows no OIDC settings
      routers:
        qbittorrent-api: {exempt: API key auth}   # per router, instead of the whole service
      update:
        tag: ^5\.\d+\.\d+$                # update's tag filter, when there's no wud.tag.include
      lint:
        ignore: [wud/tag-latest]
```

`8080` above is undeclared, so it's an ERROR (`ports/undeclared`): published ports need a reason, and HTTP should use the configured proxy where available. An `x-stacks` key that no loaded schema owns is an ERROR (`x-stacks/unknown-key`) and can't be ignored. Disabling a ruleset disables its checks, while its declared `x-stacks` keys remain valid.

## Rules

`stacks rules list` is the reference: ID, level, scope, ruleset and one line each. `stacks rules show <id>` prints the expression and examples. The rulesets are:

| Ruleset | Checks |
| --- | --- |
| `wud` | `wud.watch`, pinned tags, `wud.tag.include` matching the image's own tag and anchored, digest watching for floating tags; active when WUD is selected or WUD labels are present |
| `traefik` | routers, entrypoints, ports, networks, `traefik.require` per router (chains expanded), forward-proxy header trust, forwardAuth response headers; active when enabled or Traefik settings are detected |
| `ports` | every published host port declared in `x-stacks.ports` |
| `homepage` | required labels, `homepage.container` = `container_name`, servers and groups known to Homepage, href and siteMonitor hosts; active when Homepage config or labels are found |
| `security` | privileged, host namespaces, literal secrets on `*PASSWORD`/`*SECRET`/`*TOKEN`/`*KEY` (names only, never values), cap_drop, no-new-privileges, unguarded `${VAR}`, broad mounts |
| `socket-proxy` | `docker.sock` only through docker-socket-proxy, read-only flags, internal networks |
| `workspace` | undefined middlewares, Host() and router-name collisions across stacks, `container_name` collisions, siteMonitor behind auth, URL hosts that match no service |

The engine itself reports `yaml/*`, `compose/resolve`, `compose/unset-variable`, `compose/services`, `compose/host-version`, `x-stacks/type`, `x-stacks/unknown-key`, `lint/ignored`, `lint/ignore-unknown`, `lint/require-unmet` and `lint/rule-crashed`.

### Your own rules

Drop `*.yaml` files in a `lint.rules_dirs` directory. A rule with a built-in's ID replaces it.

```yaml
ruleset: house
x-stacks: [owner]                  # x-stacks keys this ruleset owns
rules:
  - id: house/owner
    level: warn                    # error | warn | info
    scope: service                 # service (default) | stack | workspace
    doc: Every service says who looks after it.
    check: '!("owner" in service.x)'               # a bool, or a list (one finding per item)
    message: "'no x-stacks.owner'"                 # CEL too; sees item for list checks
    at: '["x-stacks"]'                             # optional: which key the line points at
    examples:
      fires: |
        image: nginx:1.27.0
      passes: |
        image: nginx:1.27.0
        x-stacks: {owner: me}
```

`stacks rules test` runs every rule's examples, and CI runs it for the built-ins. A rule receives `service`, `stack`, `workspace` and `config`. To see what's in them, run `stacks debug facts`, which prints JSON without any resolved values. There are also two extra functions: `host(url)` and `re(s, pattern)` (RE2).

## Develop

```
mise install            # go, pinned in mise.toml (or the devcontainer)
go test ./...
go tool govulncheck ./...
go run ./cmd/stacks --root tests/fixtures/root lint
```

```
cmd/stacks/             main
internal/workspace/     discovery, compose-go load, source positions, x-stacks, load diagnostics
internal/facts/         traefik, wud and homepage label grammars; cross-stack references
internal/lint/          CEL engine, the model rules see, built-in rules (rules/*.yaml)
internal/commands/      one file per command
internal/fix/              house style: learned from the workspace, applied per provider
internal/config, compose, ui, updates, yamledit
tests/fixtures/         workspaces the tests lint
```

Releases: push a tag `vX.Y.Z`. [release.yml](.github/workflows/release.yml) tests, builds the four binaries with the version stamped in, attests them and publishes. When bumping compose-go, also bump `ComposeFloor` in `internal/lint/hostversion.go` to the first Compose release that uses it.

## Known limits

- `extends` and `include` are resolved by compose-go, but positions inside included files point at the including file.
- Comments in label blocks stop `fmt` for that stack, by design: it would rather skip a file than drop a comment.
- A pasted file with YAML anchors loses its comments in `new`; anchors and `<<:` merges are resolved.
- `update` can't bump an image written with `${VARS}`, and says so. Private registries need WUD.
- `edit` replaces the file with a rename, so a symlinked compose file becomes a regular file.

## Acknowledgements

Built on [compose-go](https://github.com/compose-spec/compose-go), [cel-go](https://github.com/google/cel-go), [cobra](https://github.com/spf13/cobra), Charm's [fang](https://github.com/charmbracelet/fang), [huh](https://github.com/charmbracelet/huh) and [lipgloss](https://github.com/charmbracelet/lipgloss), [go-yaml](https://github.com/yaml/go-yaml) and [jsonschema](https://github.com/santhosh-tekuri/jsonschema). The rulesets follow the conventions of [What's up Docker](https://github.com/getwud/wud), [Traefik](https://traefik.io/), [Homepage](https://gethomepage.dev/) and [docker-socket-proxy](https://github.com/Tecnativa/docker-socket-proxy). All of these belong to their authors and are licensed under their own terms.

## License

[MIT](LICENSE)
