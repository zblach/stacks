# stacks

[![ci](https://github.com/zblach/stacks/actions/workflows/ci.yml/badge.svg)](https://github.com/zblach/stacks/actions/workflows/ci.yml) [![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Bash CLI for the compose stacks in `~/custom_apps/<app>/compose.yaml`: `status`, `up`, `down`, `pull`, `update`, `prune`, plus `new` (empty, from a template, or by morphing a compose file into one), `edit`, `lint`, `fmt` and tab completion.

<img src="docs/status.png" alt="stacks status: one table across stacks" width="900">

<img src="docs/lint.png" alt="stacks lint: errors first per stack, then a summary" width="900">

```
stacks                 the script
rules/*.yq             yq rulesets: normalize, unescape, sort-labels, wud, traefik, homepage, security, socket-proxy
tests/                 bats suite, fixtures, gum/docker stubs
.devcontainer/         dev environment (shellcheck, bats, yq, gum and freeze pinned)
docs/                  screenshots of the output, and the script that regenerates them
```

## Requirements

- **bash 4+** (the script uses `mapfile`). macOS ships bash 3.2: `brew install bash` and make sure it comes first on `PATH`.
- **[yq](https://github.com/mikefarah/yq) v4** (the Go one by mikefarah, not the Python `yq` of the same name). Developed against 4.54.3.
- [gum](https://github.com/charmbracelet/gum) (tested with 2.0.2), `curl`, and Docker with the Compose v2 plugin (`docker compose`).
- GNU `sed` for `stacks update` (it edits image tags with `sed -i -E`; BSD/macOS sed will not work). Everything else is portable.

## Install

### With mise

Releases are tarballs of `stacks` plus `rules/`, installed through [mise](https://mise.jdx.dev/)'s `github:` backend. List the tools together in your `mise.toml` (mise's `depends` only orders installs, it does not pull in yq or gum for you):

```toml
[tools]
yq = "4.54.3"
gum = "latest"
"github:zblach/stacks" = { version = "latest", asset_pattern = "stacks-*.tar.gz" }
```

Then `mise install`. `latest` follows the newest release; to pin, use a version from the [releases page](https://github.com/zblach/stacks/releases) instead, for example `version = "1.2.3"` (the tag without its `v`). The `asset_pattern` pins the one cross-platform tarball, since mise otherwise scores assets by OS and architecture names. The release assets carry build provenance attestations, which mise verifies. You still need bash 4+, `curl` and Docker with Compose v2 (see Requirements); mise does not provide them.

### From a clone

1. Clone the repo somewhere permanent:
   ```
   git clone https://github.com/zblach/stacks.git ~/src/stacks
   ```
2. Put it on `PATH`. The script resolves its own symlink, so the rules are found next to it:
   ```
   ln -s ~/src/stacks/stacks ~/.local/bin/stacks
   ```

### Either way

3. Optional, bash completion: add `source <(stacks completion bash)` to `~/.bashrc`.
4. Optional, for `update` only: tell it where your [What's up Docker](https://github.com/getwud/wud) (WUD) instance is, outside the repo. Set `STACKS_WUD_URL`, or put the URL on one line in `~/.config/stacks/wud-url`. If WUD needs an auth header, put it in `~/.config/stacks/wud-auth` as a `Header: value` line (mode 600).
5. Optional, for lint: if every router should sit behind one forward-auth middleware, name it in `STACKS_AUTH_MIDDLEWARE` or on one line in `~/.config/stacks/auth-middleware` (for example `sso@docker`). `traefik/auth-missing` then flags routers without it.

Stacks are expected at `~/custom_apps/<app>/compose.yaml` by default; override the location with `STACKS_ROOT`.

## Use

```
stacks                                        # no arguments: pick an action with gum
stacks list                                   # the stacks found under STACKS_ROOT, one per line
stacks new <name>                             # create an empty stack
stacks new <name> [--from compose.yaml | --from-stdin] [--template FILE] [--set FOO=bar]... [--services a,b]
                                              # create a stack from a template or a compose file
stacks edit <name>                            # edit its compose file, linted before it is saved
stacks disable|enable <name>...               # 'all' and the picker skip disabled stacks
stacks --help | --version
stacks status [stack...|all]                  # one table: stack, service, image, status, ports, host
stacks down|pull|prune [stack...|all]         # prune takes no stacks
stacks lint [--only wud,traefik,homepage,security,socket-proxy] [-v] [stack[/service]...|all]
stacks fmt [stack...]
stacks up|update [--no-lint] [stack...|all]   # gated on lint errors
stacks completion bash
```

Without stack arguments, `lint` and `status` cover every enabled stack; the other actions ask you to pick stacks with `gum`. `update` only offers stacks that WUD reports an update for. A batch `update` works in phases: it bumps the tags and shows every stack's diff, asks `Apply?` once, then lints and pulls the images of every stack, and only then runs `docker compose up -d` on each. A stack whose lint or pull fails is left running as it was and reported as failed; the others still come up.

- `new <name>` creates `<STACKS_ROOT>/<name>/` with a `compose.yaml`, an empty `.env` (mode 600) and a `data/` directory. The name is lowercase letters, digits, `-` and `_` (what Compose accepts for a project name; `all` is reserved). It refuses a name that already exists, and creates nothing outside the new directory; `STACKS_ROOT` itself must exist. The compose file is just `name:` and `services: {}`, ready for `stacks edit`, unless you ask for a [template](#templates) or give it a compose file to start from. It is built in a scratch directory first, so a failure or Ctrl-C leaves nothing behind.
- `edit <name>` works the way `visudo` does. It opens a copy of the stack's compose file, `.compose.edit.yaml` next to the original, in `$VISUAL`, else `$EDITOR`, else `vi` (arguments in the variable are fine, such as `code -w`). When you quit it lints the copy, with the same rules and the same Docker resolve as `stacks lint` (relative paths and `.env` resolve because the copy sits in the stack directory). Warnings are shown and the save goes ahead. On errors you get `edit again` (same copy, your changes kept), `save anyway` or `discard`. No changes means no lint and no write. The copy's name is a lock: a second `edit` of the same stack refuses while it exists, and it is removed on every exit, including Ctrl-C. If the original changed on disk while you edited, it is not overwritten; your version is left as `<file>.edited`.
- `disable <name>...` sets `x-stacks: {disabled: true}` at the top of the stack's compose file, and `enable` clears it (the block is added and removed as text, so the rest of the file keeps its layout). A disabled stack is left out of `all`, the default `lint`/`status` and the stack picker, with a `skipping disabled:` note on stderr, and `update` does not offer it. Naming it still works, with a warning. `list` shows every stack. Neither command starts or stops anything: `stacks down <name>` first if it should stop.
- `--version` prints `stacks <version>`. Releases carry the tag (stamped into the script by the release workflow); a clone reports `git describe`, or `dev` outside a git checkout. `--help` works without any of the requirements installed. Unknown actions and options exit 2. Everything user-facing (tables, lint findings, the summary block) is rendered by gum, which handles terminal detection and honors `NO_COLOR`.
- `status` reads `docker compose ps --format json` from every stack and prints one table (`STACK SERVICE IMAGE STATUS PORTS HOST`), so columns line up across stacks. HOST is the service's Traefik router `Host()` (every host if there are several), falling back to the host of `homepage.href`, read from `docker compose config` so `${VARS}` from `.env` are resolved; `-` when there is none. The table is rendered by `gum table` (piped, gum drops the styling). The `update` summary uses the same renderer. `down`, `pull`, `up` and `prune` stream Docker's own progress output. A run over several stacks ends with a `summary:` block on stderr, one line per stack in the order run (colored on a terminal); the exit code is 1 if any stack failed. For `status` the line is the stack's state: `running`, `stopped`, `starting`, `paused`, `unhealthy`, `restarting`, `partial (1/2 up)` or `no containers` (`failed` if `docker compose ps` itself fails); a stopped or unhealthy stack does not change the exit code. Other actions print `ok` or `failed`.
- Output lines: `LEVEL stack/service:line rule message`, where line is the service key in the compose file (stack-level findings have no line). Errors exit 1; warnings and `-v` info do not.
- Tiers per stack: (1) `yq` parse, (2) rules on the normalized view (list labels to map, `$$` to `$`), (3) `docker compose config --quiet`. Tier 3 prints nothing on success, so resolved secrets never reach output, and it only runs when `--only` is not given.
- Homepage rules read `homepage/config/docker.yaml` and `settings.yaml` under the stacks root for valid servers and groups; if absent they skip with INFO.
- `fmt` normalizes labels to map form, sorts them (`homepage.*`, `traefik.*`, `wud.*`), restores blank lines between services, shows `diff -u`, asks via `gum confirm`. It never touches `$$`, and refuses a stack when the rewrite would lose a comment.
- Env overrides: `STACKS_ROOT`, `STACKS_RULES`, `STACKS_WUD_URL`, `STACKS_AUTH_MIDDLEWARE`. No host-specific values live in this repo: hostnames, URLs and credentials come from the environment or `~/.config/stacks/`.

## Per-stack settings: `x-stacks`

Compose ignores top-level and service-level keys that start with `x-`, so `stacks` keeps its own settings there, next to the stack and in its git history, rather than in labels (which end up in the container's metadata):

```yaml
x-stacks:
  disabled: true                         # stacks disable / enable
  lint:
    ignore: [traefik/published-port]     # for every service in the stack

services:
  app:
    x-stacks:
      auth:
        exempt: native OIDC              # traefik/auth-missing does not apply
        native: OIDC set in the app's UI # only when its environment shows no OIDC settings
      lint:
        ignore: traefik/published-port   # a list or a comma string
```

## Templates

A plain `stacks new <name>` uses no template, whatever you have configured. `--template FILE` builds the stack from that file, and `--from` / `--from-stdin` apply a template to an existing compose file: `--template FILE`, else `$STACKS_TEMPLATE`, else `~/.config/stacks/template.yaml`, else a built-in one (a single hardened service with WUD labels). A template is an ordinary compose file with placeholders:

```yaml
name: {{NAME}}

networks:
  proxy:
    external: true

services:
  app:
    container_name: {{NAME}}-{{SERVICE}}
    image: {{IMAGE}}
    restart: unless-stopped
    cap_drop: [ALL]
    networks: [default, proxy]
    labels:
      - wud.watch=true
      - traefik.http.routers.{{NAME}}.rule=Host(`{{HOST:%NAME%.example.com}}`)
      - traefik.http.services.{{NAME}}.loadbalancer.server.port={{PORT:8080}}
```

- `{{NAME}}` is the stack name and `{{SERVICE}}` the service's key (only inside a service). `{{FOO}}` is anything else, asked for with `gum input`; `{{FOO:default}}` pre-fills the answer (`%NAME%` in a default is the stack name; a default cannot contain `}`). Placeholders are capitals, digits and `_`. `{{HOMEPAGE_...}}` is left alone, since Homepage uses that syntax. Each placeholder is asked once however often it appears, and `--set FOO=bar` answers it without asking (for scripts); an empty or multi-line answer is refused, and so is a missing one when gum has no terminal.
- `{{@key}}` is not asked for: it means "this service's own value of `key`", filled in after the merge (`key` is a top-level key of the service with a plain value, such as `container_name`). Use it for labels that have to agree with a key the input may set itself, e.g. `homepage.container={{@container_name}}` and `homepage.siteMonitor=http://{{@container_name}}:{{PORT}}`; with `--from`, writing `{{NAME}}-{{SERVICE}}` there would disagree with the input's own `container_name`.
- Template arguments (`{{FOO}}`, filled in once, when the stack is created) and Compose variables (`${FOO}`, resolved by Docker Compose from `.env` every time the stack runs) are separate things. `stacks new` never reads, writes or substitutes `${...}` or `$$`: they pass through unchanged, in the template and in a `--from` file, and values that belong in `.env` stay there.
- Answers are substituted as values, never as text, so an answer such as `a: b` or `x #y` is quoted rather than breaking the YAML.
- The result is written in the same shape `stacks fmt` produces (labels as a sorted map, blank lines between services), so `fmt` has nothing to change on a new stack.

**Morphing a compose file.** `stacks new <name> --from docker-compose.yml` takes an existing file (from an upstream project, say) and applies the template to it. `--from-stdin` does the same with the file read from stdin: run it and paste the sample, then press Ctrl-D, or pipe it (`pbpaste | stacks new <name> --from-stdin`). A ```` ```yaml ```` fence around the sample, as copied from a README, is dropped, and the questions that follow are still asked on the terminal. The template must have exactly one service; it is the pattern that every service in the input gets, with `{{SERVICE}}` set per service (`--services a,b` limits it to those, the rest are copied unchanged). Where both set a key, **the input wins and the template fills the gaps**: `restart: always` in the input beats the template's `restart`, but a `cap_drop` only the template has is added. Maps merge key by key (so `labels` from both are kept, the input's value winning per label; list-form labels are converted to map form), lists are replaced by the input's. At the top level the template's other keys (`networks`, `volumes`, `x-...`) fill in whatever the input lacks; `name:` is always the stack name. A placeholder is asked for only if it is still there after the merge: an input that sets `image:` is never asked for `{{IMAGE}}`. A template line comment on a key the input sets is dropped. Anchors and `<<:` merges in the input are resolved. When it is done `new` lints the stack and prints the findings; they do not fail the command, they are a to-do list for `stacks edit`.

## Rules

Every finding is `ruleset/rule`. Levels: **ERROR** fails the lint and blocks `up`/`update`, **WARN** is reported, **INFO** shows only with `-v`.

Besides the rulesets, the engine reports `yaml/missing`, `yaml/parse`, `compose/services`, `compose/resolve` (tier 3) and `lint/rule-crashed`, all ERROR.

**wud** (What's up Docker labels)

| Rule | Level | Fires when |
| --- | --- | --- |
| `wud/watch` | ERROR | `wud.watch=true` is missing |
| `wud/tag-latest` | WARN | the image has no tag or uses `:latest` |
| `wud/tag-include-missing` | WARN, INFO with `wud.watch.digest=true` | a pinned version has no `wud.tag.include` |
| `wud/digest-missing` | ERROR | a floating tag lacks `wud.watch.digest=true` |
| `wud/tag-include` | ERROR | `wud.tag.include` does not match the image's own tag |
| `wud/tag-include-unanchored` | WARN | `wud.tag.include` is not anchored `^...$` |

**traefik**

| Rule | Level | Fires when |
| --- | --- | --- |
| `traefik/router-missing` | ERROR | `traefik.enable=true` but no router labels |
| `traefik/router-rule` | ERROR | no router rule with `Host()` |
| `traefik/entrypoints` | ERROR | a router has no `entrypoints` label |
| `traefik/service-port` | ERROR | no `loadbalancer.server.port` label |
| `traefik/network-not-attached` | ERROR | `traefik.docker.network` names a network the service is not on |
| `traefik/no-docker-network` | WARN | several networks and no `traefik.docker.network` |
| `traefik/router-service-names` | WARN | router and service label names differ |
| `traefik/exposed-unrouted` | WARN | on the Traefik network without `traefik.enable=true` |
| `traefik/published-port` | WARN | publishes host ports, bypassing Traefik and TLS |
| `traefik/no-middleware` | INFO | a router has no middlewares |
| `traefik/auth-missing` | ERROR | a router lacks the auth middleware named by `STACKS_AUTH_MIDDLEWARE` (or `~/.config/stacks/auth-middleware`), compared without its `@provider` suffix. Off when neither is set. A service with `x-stacks: {auth: {exempt: <reason>}}` is exempt (apps with their own auth, such as native OIDC) |
| `lint/ignore-unknown` | WARN | `x-stacks.lint.ignore` names a rule id that no ruleset defines (typo guard) |
| `lint/ignored` | INFO | a finding was suppressed by `x-stacks.lint.ignore` (a list or comma string of rule ids), on a service or at the top of the file for the whole stack. `traefik/auth-header-trust` cannot be ignored |
| `traefik/auth-header-trust` | ERROR | the service runs forward-proxy auth (an environment value `forward-proxy`, as in Dozzle) and a router reaches it without the auth middleware (any middleware when none is configured), so anyone can forge the identity headers. `x-stacks.auth.exempt` does not silence it |
| `traefik/forwardauth-headers` | WARN | a service defines a forwardAuth middleware without `authResponseHeaders`, so the user it authenticated never reaches the apps (forward-proxy apps such as Dozzle answer 401) |
| `traefik/exempt-unbacked` | WARN | a service sets `x-stacks.auth.exempt` but its environment has nothing OIDC-looking (`OIDC`, `OAUTH`, `OPENID`, `*_CLIENT_ID`); when its auth is set up elsewhere (an app's settings UI, or it is the identity provider), say how in `x-stacks.auth.native` |

**homepage**

| Rule | Level | Fires when |
| --- | --- | --- |
| `homepage/required` | ERROR | `homepage.*` labels without both `group` and `name` |
| `homepage/server-missing` | ERROR | `homepage.container` without `homepage.server` |
| `homepage/container` | ERROR | `homepage.container` differs from `container_name` |
| `homepage/server-unknown` | ERROR | `homepage.server` is not in Homepage's `docker.yaml` |
| `homepage/no-container` | WARN | `homepage.server` without `homepage.container` (no status shown) |
| `homepage/group-unknown` | WARN | `homepage.group` is not in the `settings.yaml` layout |
| `homepage/href-host` | WARN | `homepage.href` host differs from the Traefik `Host()` |
| `homepage/sitemonitor-external` | WARN | `homepage.siteMonitor` probes the service's own public Traefik `Host()`; use the internal `http://<container_name>:<port>` instead (`homepage.href` stays public) |
| `homepage/config-unavailable` | INFO | Homepage config files not found, server and group checks skipped |
| `homepage/no-entry` | INFO | no `homepage.*` labels |

**security**

| Rule | Level | Fires when |
| --- | --- | --- |
| `security/privileged` | ERROR | `privileged: true` |
| `security/host-namespace` | ERROR | host `network_mode`, `pid` or `ipc` |
| `security/secret-literal` | ERROR, WARN for `PUBLIC_KEY` | a literal value on an environment key ending in `PASSWORD`, `SECRET`, `TOKEN` or `KEY` (key names only, values are never inspected) |
| `security/no-cap-drop` | WARN | no `cap_drop: [ALL]` |
| `security/no-new-privileges` | WARN | no `no-new-privileges:true` |
| `security/image-unpinned` | WARN | no tag, or `:latest` |
| `security/env-unguarded` | WARN | `${VAR}` in `environment` without a `:?` or default guard |
| `security/broad-mount` | WARN | mounts `$HOME` or `/` read-write |
| `security/image-floating` | INFO | a floating major tag such as `:18` |

**socket-proxy**

| Rule | Level | Fires when |
| --- | --- | --- |
| `socket-proxy/direct` | ERROR | a service mounts `docker.sock` in short or long volume syntax; only a `docker-socket-proxy` image may |
| `socket-proxy/flags` | ERROR | a proxy enables a dangerous API section such as `POST`, `EXEC` or `VOLUMES` |
| `socket-proxy/network` | ERROR | a proxy is on a network that is not `internal: true` |

`:ro` on a socket mount is cosmetic; the control is `POST=0`.

## Develop

Running the tests needs [bats-core](https://github.com/bats-core/bats-core), and linting the script needs [ShellCheck](https://www.shellcheck.net/). The devcontainer installs both, plus pinned yq and gum, so use it. To work outside it, run `MISE_ENV=dev mise install` in a clone (runtime tools are pinned in `mise.toml`, bats and ShellCheck in `mise.dev.toml`), or install bats and ShellCheck yourself (`brew install bats-core shellcheck`, or `apt-get install bats shellcheck`) alongside the requirements above. The suite stubs `gum` and `docker`, so it needs neither a Docker daemon nor a real gum. Then:

```
bats tests/lint.bats
shellcheck stacks docs/screenshots.sh
```

One test uses the real `docker compose` and skips if absent. Rules are yq 4.54.3 expressions, and each rule is a list of `{c, m}` pairs. Read the pitfalls first (all hit for real):

- `-f` is front-matter, use `--from-file`.
- `select($var == x)` misbehaves, and `select(...) | "constant"` still emits when empty. Rules use `[{c, m}, ...] | .[] | select(.c == true) | .m`.
- `.x = (expr)` evaluates against the document root; use `as` variables.
- Avoid `\(` in strings (interpolation); use `[(]`.
- `a | (b), (c)` runs `c` on the outer context; wrap as `a | ((b), (c))`.
- `test` is Go RE2; WUD uses JavaScript regex. A regex RE2 cannot compile crashes that rule, reported as `ERROR lint/rule-crashed`.

Screenshots: the images in `docs/` are real output, captured with [freeze](https://github.com/charmbracelet/freeze) from the test fixtures and the stub docker (nothing from a real setup). The devcontainer installs freeze (pinned); regenerate them after changing the output with `bash docs/screenshots.sh`.

Releases: push a tag such as `vX.Y.Z`. [release.yml](.github/workflows/release.yml) stamps the version into the script (`VERSION=dev` becomes the tag), builds `stacks-<version>.tar.gz` (`stacks`, `rules/`, `LICENSE`, `README.md`), attests it and publishes the release. Tool versions are pinned in `mise.toml`, `mise.dev.toml` and `.devcontainer/post-create.sh`; keep them in step (freeze is dev-only and not needed to use or release `stacks`).

New ruleset: add `rules/<name>.yq`, then add the name to `rulesets=` and the default list in the `lint_findings` function in `stacks`, plus a fixture, a bats test and a section in the Rules reference above.

## Known limits

- Rules do not follow `extends`/`include`; tier 3 covers those.
- `fmt` re-inserts blank lines only between top-level keys and services.
- Label comments block `fmt` for that stack, by design.
- Not tested: interactive `gum`, `update` against a live WUD, completion in a live shell (the function is tested by driving `COMP_WORDS`).
- `new --from` does not follow relative paths: `build:`, `env_file:` and `./` mounts in the source resolve against the source file's directory, not the new stack's (`new` says so when it sees them). It does not copy a sibling `.env`, and merges `environment` only when both sides use the same form (map or list); otherwise the input's replaces the template's.
- `edit` replaces the compose file with a rename, so a symlinked compose file becomes a regular file. Only the compose file is edited, not `.env` or included files.
- If you decline "Apply?" in `update`, the sed-edited compose files of every stack stay modified.

## Acknowledgements

`stacks` is glue around other people's work and bundles none of it: [yq](https://github.com/mikefarah/yq), [gum](https://github.com/charmbracelet/gum), [Docker Compose](https://github.com/docker/compose), [bats-core](https://github.com/bats-core/bats-core), [ShellCheck](https://www.shellcheck.net/) and [freeze](https://github.com/charmbracelet/freeze) (for the screenshots) for development. The rulesets target conventions of [What's up Docker](https://github.com/getwud/wud), [Traefik](https://traefik.io/), [Homepage](https://gethomepage.dev/) and [docker-socket-proxy](https://github.com/Tecnativa/docker-socket-proxy). All are the property of their respective authors and licensed under their own terms.

## License

[MIT](LICENSE)
