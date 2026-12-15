# stacks 0.2: Go rewrite design

Dec 14, 2026 · @Zak

## Summary

stacks 0.2.0 is a rewrite in Go, shipped as one static binary, with no bash left over. 0.x allows breaking changes, so there is no strangler phase and no compatibility layer. The 104 bats tests define the behaviour to match, not an interface to preserve.

The trigger is lint, not the CLI. The bash version hit three limits on December 13th and 14th:

- **Rules see one file.** A forwardAuth middleware defined in `auth` and referenced in six other stacks can't be checked as one fact. `traefik/auth-missing` takes the middleware name from config instead of discovering it.
- **Rules see raw YAML.** No `${VAR}` interpolation, no `env_file`, no `extends`. `traefik/exempt-unbacked` can't see BookOrbit's `.env`.
- **Plumbing is fragile.** Findings get re-parsed out of strings, yq's `select($var == x)` trap needs workarounds, comment-preserving edits are text surgery, and the host has no gum.

Go wins over Rust because of [compose-go](https://github.com/compose-spec/compose-go), the loader `docker compose` itself uses. It does the same interpolation, `env_file` handling, `x-` extensions and config hashes, in-process. Rust has no equivalent, so a Rust version would mean reimplementing the Compose spec.

## Goals and non-goals

The split: stacks knows the house rules and gates on them, and `docker compose` does the work.

Goals:

- **Workspace-wide lint.** Every stack is loaded at once, so a rule can compare stacks: middleware defined vs referenced, Host() and router-name collisions, container\_name uniqueness.
- **Resolved config.** Rules see what Compose will run, with interpolation, `env_file` and merges applied, and findings still point at source lines.
- **No runtime dependencies on the host** beyond `docker`. No yq, no gum, no bash version quirks.
- **Edits that keep comments.** `fmt`, `update`'s tag bump and `disable` edit the YAML tree, not text, so `fmt` stops refusing commented files.
- **Rule docs generated from the rules**, so the README table can't drift.

Non-goals:

- **No daemon, UI, webhooks or git-pull deploys.** That's [Komodo](https://komo.do). If that's what's needed, use it.
- **No reimplementing Compose behaviour.** No `up --changed`: `docker compose up -d` already skips services with an unchanged config hash.
- **No Docker API client.** Commands shell out to `docker compose`, so rootless contexts, sockets and versions behave exactly as they do by hand.
- **No compiled plugins.** Rules are data (CEL in YAML) and need no rebuild. Only a new facts provider, such as a typed parser for some other proxy's labels, needs Go and a release.

## Architecture

The core change: load the whole workspace once into a typed model, derive facts from it, and have every command read the same model. Today each command and each ruleset re-reads files on its own.

&#91;embedded content: stacks 0.2 architecture · load once, derive facts, lint, then act\]

Rules read the resolved view through facts. Findings take their line numbers from the source view, and edits change the source view directly. Nothing reaches `docker compose` without passing the gate.

Four ideas carry the design:

1. **Two views of every stack.** The *resolved* view comes from compose-go (interpolated, `env_file` merged) and is what rules check. The *source* view is a `yaml.Node` tree with line numbers and comments, and it's what findings point at and what edits change. compose-go keeps no positions, so the loader maps each service and label key back to its source node.
2. **A facts layer between labels and rules.** A small parser turns Traefik, WUD and Homepage labels into typed facts: `Router{name, hosts, middlewares, service}`, `Middleware{name, kind, definedIn, responseHeaders}`, `Watch{tagRegex, digest}`, `Tile{group, href, siteMonitor}`. Rules query facts and never string-match labels. The label grammar lives in one place, with its own tests.
3. **Rules at three scopes.** Service, stack and workspace. Workspace rules are the new class: a referenced middleware nobody defines, two routers claiming one Host(), container names that collide across stacks.
4. **Secrets stay in memory.** The resolved view holds interpolated secrets. Findings print keys, never resolved values, and no command prints the resolved model. That's the rule `lint`'s `config --quiet` tier enforces today.

Packages:

| Package | Owns |
| --- | --- |
| `cmd/stacks` | `main.go` only: builds the root command from `internal/commands` and runs it |
| `internal/commands` | one file per command, named for it: `lint.go`, `up.go`, `down.go`, `pull.go`, `update.go`, `status.go`, `fmt.go`, `new.go`, `edit.go`, `disable.go` (with `enable`), `list.go`, `rules.go`, `completion.go`. Each file holds that command's flags, help and run function, and calls into the packages below. Shared flags and the target picker live in `root.go` |
| `internal/workspace` | discovery, compose-go load, source trees, `x-stacks` decode, enabled/disabled |
| `internal/facts` | optional providers that turn Traefik / WUD / Homepage labels into typed facts for rules |
| `internal/lint` | rule loading (embedded rulesets + rules\_dirs), CEL evaluation, ignores, disables, output formats |
| `internal/yamledit` | comment-preserving edits: fmt, tag bump, disable/enable |
| `internal/compose` | `docker compose` exec per stack, streaming output |
| `internal/wud` | becomes internal/updates: a Source interface that returns newer tags for an image and tag filter. The default source reads the registry directly (go-containerregistry, docker's own credentials). WUD is an optional source for anyone who'd rather ask it. Used by `update` |
| `internal/ui` | prompts via charm huh (confirm, select, multi-select, password input), tables and colour via lipgloss and lipgloss/table; replaces gum in-process |

Command files hold no business logic. A command reads as: parse flags, load the workspace, call one package, print. That keeps `up.go` short enough to read in one screen and keeps the logic testable without the CLI.

## Rules engine

Rules stay pluggable, and the built-in rules become the first plugins. A rule is a YAML entry holding a [CEL](https://cel.dev) expression, evaluated over the workspace model. The binary embeds the default rulesets as those same files, so the engine can't tell a built-in rule from a house rule. Integration rulesets activate when their integration is selected in config or detected in the workspace; `lint.disable` can turn them off explicitly.

```yaml
# ~/.config/stacks/rules/house.yaml
ruleset: house
rules:
  - id: house/media-readonly
    level: warn
    scope: service
    doc: Media mounts are read-only unless the app writes there.
    check: service.volumes.filter(v, v.target.startsWith('/media') && !v.read_only)
    message: "'mounts ' + item.target + ' read-write'"
    examples:
      fires: |
        volumes: ["/srv/media:/media"]
      passes: |
        volumes: ["/srv/media:/media:ro"]
```

- **One shape for every rule.** `id`, `level`, `scope` (service, stack or workspace), `doc`, `ignorable` (default true), `check` and `message`. When `check` returns a bool, a finding fires once if it's true. When it returns a list, one finding fires per item, and `message` sees that item.
- **What rules can read:** `service`, `stack` and `workspace`, all resolved by compose-go; `config`; and typed facts from compiled-in providers: `service.routers`, `workspace.middlewares`, `service.watch`, `service.tile`. Raw `labels` and `environment` are always there too, so a new stack's convention needs no Go, only a rule file.
- **Why CEL:** it's typed, sandboxed (no I/O, guaranteed to terminate, with a cost limit) and checked when the rule loads, with positions in its errors. It's the language Kubernetes uses for ValidatingAdmissionPolicy, which is this same job. gojq would port today's yq rules nearly verbatim, but it's untyped and keeps the `select($var == x)` class of bug. Rego and Starlark are heavier than the job needs.
- **Selecting and overriding:** `lint.disable` takes ruleset names or rule IDs. `lint.levels` changes a rule's level. A file in `lint.rules_dirs` whose rule ID matches a built-in one replaces it. `x-stacks.lint.ignore` stays the per-stack and per-service escape hatch.
- **Rules carry their own tests.** `examples.fires` and `examples.passes` hold compose snippets, and `stacks rules test` runs them, so house rules get tests without Go. `stacks rules list` shows every rule, its level and the file it came from. That generates the README table too.
- **Findings are structs.** Text output keeps `LEVEL stack/service:line rule message`, `--format json` is new, and positions point at the offending key, not just the service line.

New workspace-scope rules, shipped as embedded rule files like the rest:

| Rule | Level | Catches |
| --- | --- | --- |
| `traefik/middleware-undefined` | ERROR | a router references a middleware no stack defines (a typo like `tinyauth-bwalus`) |
| `traefik/host-collision` | ERROR | two routers claim the same Host() with no priority set |
| `compose/container-name-collision` | ERROR | the same `container_name` in two stacks |
| `traefik/router-name-collision` | ERROR | the same router name in two stacks (the reason for the `-bwalrus` suffix) |
| `homepage/sitemonitor-gated` | WARN | siteMonitor points at a host behind the auth middleware (it would only ever see 401) |

## Configuration

One config file replaces the five loose files in `~/.config/stacks/`. `x-stacks` becomes a typed, validated schema instead of keys that rules happen to read.

`~/.config/stacks/config.yaml`:

```yaml
root: ~/custom_apps
traefik:
  require:                         # every public router must satisfy each entry
    - kind: forwardAuth            # infer: the one forwardAuth defined in the workspace
    # - name: tinyauth-bwalrus@docker   # or pin by name
    # - kind: headers              # e.g. security headers, on hosts where Traefik fronts TLS
updates:
  source: wud                      # registry (default) | wud
  wud:
    url: https://wud.bwalrus.enyo.bysh.me
    auth_header_file: ~/.config/stacks/wud-auth   # stays a separate 0600 file
template: ~/.config/stacks/template.yaml
lint:
  rules_dirs: [~/.config/stacks/rules]   # loaded after the embedded rulesets
  disable: [homepage]                    # ruleset names or rule IDs
  levels: {traefik/no-middleware: warn}
```

- **Precedence:** flag, then `STACKS_*` env, then config file, then default.
- **Credentials stay out of `config.yaml`.** The WUD auth header keeps its own 0600 file, so the config file can be shared or committed.
- **Required middlewares, composable.** `traefik.require` is a list, and a router has to satisfy every entry. An entry matches by `name`, or by `kind` (any middleware of that type defined in the workspace; `kind: forwardAuth` is the old `infer`). An empty list turns the check off (the old `none`). The facts layer expands `chain` middlewares, so a router that uses one `secure@docker` chain wrapping tinyauth and headers satisfies both entries. A `kind` entry that matches zero or several definitions turns into an INFO saying why, not a guess. `traefik/auth-missing` becomes the built-in rule that reads this list, and `x-stacks.auth.exempt` still opts a service out.

`x-stacks` schema:

| Where | Key | Type | Meaning |
| --- | --- | --- | --- |
| stack | `disabled` | bool | skipped by `all`, the default lint, the picker and `update` |
| stack | `lint.ignore` | list or comma string | rule IDs ignored for every service |
| service | `lint.ignore` | list or comma string | rule IDs ignored for this service |
| service | `auth.exempt` | string | the reason this service needs no forwardAuth |
| service | `auth.native` | string | how its own auth is configured, when its env doesn't show it |
| service | ports.\<published> | string (the reason) | declares a published host port as direct, non-HTTP traffic (peers, games, DNS), e.g. 6881: bittorrent peers. Transport (tcp/udp) stays in the compose ports entry. An undeclared published port is an ERROR, since HTTP belongs behind Traefik. |
| service | routers.\<name>.auth | {exempt \| native: reason} | per-router auth exemption, for bypass routers (OPDS, Kobo sync) beside a gated UI router. Service-level auth.\* stays as shorthand for every router on the service. |

Exposure is per port and per router, not per service. The facts layer gives each service a list of exposures: Traefik routers (HTTP, so the auth requirements apply), published ports (declared or flagged), and internal ports (no rules). qBittorrent's 6881 peer port becomes a declared port, not a `lint.ignore` on `traefik/published-port`. `lint.ignore` stays for real one-offs, and a declaration with a reason beats a suppression.

An unknown key under `x-stacks` is an ERROR, `x-stacks/unknown-key`, so a typo can't quietly switch a setting off.

The schema is open to rulesets. Core owns `disabled`, `lint.ignore`, `ports` and `update`. A ruleset file may declare an `x-stacks` fragment (the traefik ruleset declares `auth.*` and `routers.*`), and `x-stacks/unknown-key` checks against the union of everything loaded. A house rule can add its own key without a release. Disabling its lint policy leaves its declared keys valid; schema ownership and policy activation are separate.

Other couplings, and where each one is cut:

- **settle and git.** The baseline is git HEAD when the root is a repo. Otherwise it's a snapshot in `~/.local/state/stacks/`, written on every settle.
- **Cross-provider rules.** `homepage/sitemonitor-gated` needs both the homepage and traefik facts. A rule declares the providers it needs (`needs: [homepage, traefik]`) and is skipped, with an INFO, when any of them is off.
- **container\_name.** It was mandatory only so WUD names could map back to stacks. The registry source maps by service, so the rule drops to a house preference.
- **Facts providers stay compiled in.** That's deliberate: label grammars need real parsers and tests. Raw labels in CEL cover anything without a provider.

## Commands and execution

Every command stays except `prune`, which is a bare `docker image prune` and adds nothing. All of them read the one workspace model.

| Command | 0.2 behaviour | Change from bash |
| --- | --- | --- |
| `lint [target...]` | workspace rules always run; stack/service targets filter the output | cross-stack rules; `--format json`; findings point at the offending key |
| `up`, `update` | gate on workspace lint, then `docker compose up -d` per stack | the gate sees cross-stack errors |
| `update` | ask the update source for newer tags matching each service's tag filter, bump tags on the YAML tree, one diff, one confirm, pull all, then up. The tag filter is a fact: x-stacks.update.tag, else wud.tag.include when the WUD provider is on | no WUD required; the bump keeps comments; no yq |
| `status` | one table across every stack, disabled ones included, with ENABLED and DRIFT columns | adds ENABLED and DRIFT (services whose config hash differs from the running container) |
| `down`, `pull` | `docker compose` per stack | unchanged |
| `fmt` | sorted map labels, blank lines restored | keeps comments instead of refusing |
| `new`, `edit` | template and visudo-style edit | same `{{FOO}}` placeholders, reimplemented in Go |
| settle \[stack...\] | the post-edit step on its own: fmt, lint gate, then Transition against the last committed version (git HEAD of the stacks repo). edit is $EDITOR followed by settle | new; covers hand edits in vim |
| `disable`, `enable` | flip `x-stacks.disabled` | a YAML-tree edit instead of text |
| `completion bash\|zsh\|fish` | generated by the CLI library | adds zsh and fish |
| `prune` | removed | use `docker image prune` |

Overlapping commands share one path. The file is the only state, so a change means the same thing whichever command made it:

- **One transition function.** `disable`, `enable`, `edit` and a hand edit in vim all end at `workspace.Transition(old, new)`, which diffs the two loaded stacks. `disable.go` is a thin wrapper that edits the tree and calls it. `edit` runs it after the visudo-style lint gate passes.
- **Consequences of enabled → disabled:** containers keep running (disable never downs). Transition offers `docker compose down` through a huh confirm, and without a TTY it prints the command instead.
- **Consequences of disabled → enabled:** nothing runs. The next `up all` starts it, and transition says so.
- **State is derived, not hooked.** A hand edit skips transition, so `status` flags the mismatch on its own: ENABLED no with running containers shows as drift. Hooks can't be the only guard when vim exists.
- **Same rule for the other overlaps.** `update`'s tag bump, `fmt` and `edit` all write through `internal/yamledit`, and every write path ends in the lint gate, so no command can save what another would refuse.

Execution rules:

- **Shell out to `docker compose`.** Same binary, context and rootless socket as running it by hand. Output streams straight through.
- **Interactive UI in-process.** charm's huh and lipgloss replace gum. Without a TTY, prompts fail closed with a clear error, never a silent default.
- **Exit codes stay as they are.** 1 for findings at ERROR or a failed stack, 2 for usage errors.

## Distribution, testing and migration

It ships as a goreleaser build of static binaries, gets installed with mise, and has to prove parity against today's bats suite before the bash version is deleted in the same release.

- **Builds:** linux/amd64, linux/arm64, darwin/arm64, with `CGO_ENABLED=0`. The release workflow already triggers on `v*` tags.
- **Install:** `mise use -g github:zblach/stacks@0.2`. That works on the host with no sudo and nothing else to install.
- **Version floor, not pin:** compose-go tracks upstream. The host's `docker compose version` is read at runtime and is the floor for `compose/host-version`. Hashes always come from the host binary, because the hash input changes between Compose releases.

Testing:

- **Rules:** table tests per rule, plus the current fixtures as golden findings.
- **CLI:** [testscript](https://pkg.go.dev/github.com/rogpeppe/go-internal/testscript) txtar scripts with a stub `docker` on PATH, the same trick `tests/bin` uses today. Each of the 104 bats tests becomes a script or is deliberately dropped, and the drop is noted in the PR.
- **Real Compose in CI:** one job runs `docker compose config --hash` against the fixtures to catch loader drift.

Migration, in order:

1. Loader and facts, with golden tests over your real stacks (`/tmp/enyo`).
2. The lint engine plus every current rule, with parity against bats findings.
3. New workspace rules and `x-stacks` validation.
4. Commands: lint, status, up/down/pull, fmt, disable/enable, new/edit, then update.
5. Delete the bash, the yq rules and gum from the README, then tag v0.2.0.

For you, the break is small. `stacks` stays the command name, `x-stacks` keeps its shape, and the five config files fold into one. A one-shot `stacks migrate-config` reads the old files and writes `config.yaml`, and it's removed in 0.3.

## Open questions

- [ ] **CLI library:** cobra wrapped in charm's fang (styled help and errors, --version from build info, completion and man commands). That's Charm's own recommendation for Go CLIs. fang is marked experimental, so pin it, and fall back to plain cobra if it breaks.
- [ ] **Host compose version:** decided, enyo runs Compose 2.18.1 (May 2023). Matching stacks' built-in compose parser to that release would freeze stacks on a 2023 parser, so stacks doesn't match it. stacks embeds current compose-go v2, a `compose/host-version` rule flags syntax newer than the host's Compose (`include`, `!reset`, `env_file` with `required`), and DRIFT comes from the host's own `docker compose config --hash`, never an in-process hash. Better fix: install a current Compose as a user CLI plugin via mise (no sudo), then the rule mostly goes quiet.
- [ ] **Inferred auth middleware:** decided, then generalized: `traefik.require` is a list of `name` or `kind` entries, with chains expanded. `kind: forwardAuth` is the old `infer`, and an empty list is the old `none`.
- [ ] **Health checks:** decided: `security/healthcheck-missing` ships in 0.2.1 as the first rule written for the new engine, outside the 0.2.0 parity gate.
- [ ] **Repo layout:** rewrite on a `go` branch in `zblach/stacks`, or start a fresh history?
- [ ] **`status` drift column:** decided, yes. `status` lists every stack, disabled ones included, with an ENABLED column and a DRIFT column. DRIFT names the services whose config hash differs from their running container. It's read-only and cheap, unlike `up --changed`.
- [ ] **Rule language:** decided, CEL. The yq rules are rewritten, not ported; the bats fixtures keep the findings honest.

## Addendum: monitoring from facts (0.2.2)

Homepage is retired on the house host, and Gatus replaces it. Homepage needed per-service labels, which drifted. Monitoring instead comes from facts stacks already holds, so compose files carry nothing by default.

- **`internal/monitor`** derives a generic `Probe{name, group, url, kind, container, logs_url}` per routed service, on its internal URL. A compiled-in `Writer` renders the probes, with Gatus first, the same deal as facts providers. `monitor.writer: none` turns the feature off.
- **Output is a generated file, not a fix-up.** Gatus merges every YAML file in its config directory, so `stacks.yaml` sits beside the hand-written `config.yaml`. `settle` regenerates it, and `monitor/stale` is the lockfile check.
- **`x-stacks.monitor`** holds overrides (`path`, `port`, `url`, `name`, `group`, `interval`, `conditions`, `tcp`) plus two reasons: `skip` and `healthcheck`. A reason beats a suppression.
- **Dozzle:** Gatus has no per-endpoint link, so the `/show?name=<container>` link goes in each endpoint's alert description, alongside a Logs header button. `dev.dozzle.url` labels, written by fix and checked by `dozzle/url`, link the other way.
- **Homepage support stays,** as a dormant integration. It activates only on Homepage config or `homepage.*` labels, and stacks is public, so removing it would break other users for no gain on this host.
