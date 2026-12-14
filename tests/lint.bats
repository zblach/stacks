#!/usr/bin/env bats
# Run: bats tests/lint.bats   (needs yq, bats; gum/docker are stubbed)

setup() {
  PKG=$(cd "$BATS_TEST_DIRNAME/.." && pwd)
  export PATH="$BATS_TEST_DIRNAME/bin:$PATH"
  export STACKS_ROOT="$BATS_TEST_TMPDIR/root"
  export STACKS_RULES="$PKG/rules"
  cp -r "$BATS_TEST_DIRNAME/fixtures/root" "$STACKS_ROOT"
  printf 'POSTGRES_USER=u\n' > "$STACKS_ROOT/webapp/.env"
  printf 'HOMEPAGE_HOST=h.example.com\n' > "$STACKS_ROOT/homepage/.env"
  STACKS="$PKG/stacks"
  export HOME="$BATS_TEST_TMPDIR/home"   # no real ~/.config/stacks/template.yaml
  mkdir -p "$HOME"
  unset STACKS_TEMPLATE
}

has_ids() { # has_ids id...
  local id
  for id in "$@"; do
    [[ "$output" == *"$id"* ]] || { echo "missing finding: $id"; return 1; }
  done
}

# finding LEVEL-regex stack/service rule [content]: a printed line "LEVEL stack/service[:line] rule content"
finding() {
  local level=$1 loc=${2//\*/[*]} rule=$3 content=${4:-} re
  re="^$level +$loc(:[0-9]+)? +$rule( |\$)"
  grep -Eq "$re" <<<"$output" || return 1
  [ -z "$content" ] || grep -E "$re" <<<"$output" | grep -qF -- "$content"
}
nofinding() { ! finding "$@"; }

@test "yaml parse error is reported, not fatal" {
  run "$STACKS" lint invalid webapp
  [ "$status" -eq 1 ]
  finding ERROR "invalid/*" yaml/parse
  [[ "$output" == *"webapp: "* ]]
}

@test "good stacks lint clean (warnings allowed) and exit 0" {
  run "$STACKS" lint --only wud,traefik,homepage webapp homepage
  [ "$status" -eq 0 ]
  [[ "$output" == *"webapp: 0 error(s), 0 warning(s)"* ]]
  [[ "$output" == *"homepage: 0 error(s), 0 warning(s)"* ]]
}

@test "wud ruleset fires every rule on the broken fixture" {
  run "$STACKS" lint --only wud broken
  [ "$status" -eq 1 ]
  has_ids wud/watch wud/tag-latest wud/tag-include-missing wud/digest-missing wud/tag-include wud/tag-include-unanchored
}

@test "wud: tag-include-missing is INFO, not WARN, when wud.watch.digest=true" {
  run "$STACKS" lint -v --only wud broken/digested broken/unanchored
  finding INFO broken/digested wud/tag-include-missing
  nofinding WARN broken/digested wud/tag-include-missing
  run "$STACKS" lint --only wud broken/digested
  [[ "$output" != *"tag-include-missing"* ]]
}

@test "wud: correct tag regex passes, mismatched one is flagged" {
  run "$STACKS" lint --only wud broken/routed broken/badregex
  nofinding "[A-Z]+" broken/routed wud/tag-include
  finding "[A-Z]+" broken/badregex wud/tag-include
}

@test "traefik ruleset fires every rule on the broken fixture" {
  run "$STACKS" lint -v --only traefik broken
  [ "$status" -eq 1 ]
  has_ids traefik/router-missing traefik/router-rule traefik/entrypoints traefik/service-port \
    traefik/network-not-attached traefik/no-docker-network traefik/router-service-names \
    traefik/exposed-unrouted traefik/published-port traefik/no-middleware traefik/auth-header-trust \
    traefik/forwardauth-headers traefik/exempt-unbacked
}

@test "lint: x-stacks.lint.ignore on a service suppresses named rules, shown as INFO with -v" {
  run "$STACKS" lint --only traefik broken/ignored
  nofinding WARN broken/ignored traefik/published-port
  run "$STACKS" lint -v --only traefik broken/ignored
  finding INFO broken/ignored lint/ignored "traefik/published-port suppressed"
  finding WARN broken/ignored lint/ignore-unknown "nosuch/rule"
  run "$STACKS" lint --only traefik broken/routed
  [[ "$output" != *"lint/ignored"* ]]
}

@test "lint: a stack-level x-stacks.lint.ignore covers every service and stack-level findings" {
  mkdir -p "$STACKS_ROOT/quiet"
  cat >"$STACKS_ROOT/quiet/compose.yaml" <<'YAML'
x-stacks:
  lint:
    ignore: traefik/published-port
services:
  a:
    image: nginx:1.27.0
    ports: ["8080:80"]
    labels:
      - traefik.enable=true
      - traefik.http.routers.a.rule=Host(`a.example.com`)
      - traefik.http.routers.a.entrypoints=web
      - traefik.http.services.a.loadbalancer.server.port=80
YAML
  run "$STACKS" lint -v --only traefik quiet
  nofinding WARN quiet/a traefik/published-port
  finding INFO quiet/a lint/ignored "traefik/published-port"
}

@test "traefik: forwardauth-headers flags a forwardAuth middleware without authResponseHeaders (any key case)" {
  run "$STACKS" lint --only traefik broken/fwdauth broken/fwdauthok
  finding WARN broken/fwdauth traefik/forwardauth-headers "sso set no authResponseHeaders"
  nofinding WARN broken/fwdauthok traefik/forwardauth-headers
}

@test "traefik: exempt-unbacked wants OIDC env or x-stacks.auth.native behind an exemption" {
  run "$STACKS" lint --only traefik broken/exempt broken/exemptoidc broken/exemptnative
  finding WARN broken/exempt traefik/exempt-unbacked
  nofinding WARN broken/exemptoidc traefik/exempt-unbacked
  nofinding WARN broken/exemptnative traefik/exempt-unbacked
}

@test "lint: traefik/auth-header-trust cannot be ignored" {
  run "$STACKS" lint --only traefik broken/fwdignored
  [ "$status" -eq 1 ]
  finding ERROR broken/fwdignored traefik/auth-header-trust
}

@test "traefik: auth-missing flags routers without STACKS_AUTH_MIDDLEWARE; exempt and gated stay quiet" {
  STACKS_AUTH_MIDDLEWARE=sso@docker run "$STACKS" lint --only traefik broken/ungated broken/gated broken/exempt broken/fwdgated
  [ "$status" -eq 1 ]
  finding ERROR broken/ungated traefik/auth-missing "router(s) ungated lack middleware sso@docker"
  nofinding ERROR broken/gated traefik/auth-missing
  nofinding ERROR broken/exempt traefik/auth-missing
  nofinding ERROR broken/fwdgated traefik/auth-missing
  nofinding ERROR broken/fwdgated traefik/auth-header-trust
}

@test "traefik: auth-missing is off when no auth middleware is configured; ~/.config/stacks/auth-middleware sets it" {
  run "$STACKS" lint --only traefik broken/ungated
  [[ "$output" != *"auth-missing"* ]]
  mkdir -p "$HOME/.config/stacks"
  printf 'sso@docker\n' > "$HOME/.config/stacks/auth-middleware"
  run "$STACKS" lint --only traefik broken/ungated
  finding ERROR broken/ungated traefik/auth-missing
}

@test "traefik: auth-header-trust fires for forward-proxy auth without the middleware, exempt or not" {
  STACKS_AUTH_MIDDLEWARE=sso@docker run "$STACKS" lint --only traefik broken/fwdproxy
  finding ERROR broken/fwdproxy traefik/auth-header-trust "reach it without sso@docker"
  nofinding ERROR broken/fwdproxy traefik/auth-missing
  run "$STACKS" lint --only traefik broken/fwdproxy
  finding ERROR broken/fwdproxy traefik/auth-header-trust "without an auth middleware"
}

@test "homepage ruleset fires every rule on the broken fixture" {
  run "$STACKS" lint -v --only homepage broken
  [ "$status" -eq 1 ]
  has_ids homepage/required homepage/server-missing homepage/no-container homepage/container \
    homepage/server-unknown homepage/group-unknown homepage/href-host homepage/no-entry
}

@test "homepage/sitemonitor-external: warns when siteMonitor probes the service's own public host" {
  run "$STACKS" lint --only homepage broken
  finding WARN broken/smpublic homepage/sitemonitor-external "probes the public host sp.example.com; use http://sp:8080"
  # no loadbalancer port label: the suggestion omits the port, and the host compare ignores case
  finding WARN broken/smnoport homepage/sitemonitor-external "probes the public host SN.example.com"
  grep -Eq 'broken/smnoport(:[0-9]+)? homepage/sitemonitor-external .*use http://sn$' <<<"$output"
}

@test "homepage/sitemonitor-external: quiet for an internal URL, no siteMonitor, or an external canary" {
  run "$STACKS" lint -v --only homepage broken webapp homepage
  # the rule did run in this same invocation
  finding WARN broken/smpublic homepage/sitemonitor-external
  nofinding "[A-Z]+" broken/sminternal homepage/sitemonitor-external   # internal URL
  nofinding "[A-Z]+" broken/hrefmm homepage/sitemonitor-external       # router host, no siteMonitor
  nofinding "[A-Z]+" broken/smcanary homepage/sitemonitor-external     # host is not the service's own
  nofinding "[A-Z]+" webapp/app homepage/sitemonitor-external          # internal siteMonitor, public href kept
  grep -q 'homepage.href=https://app.example.com' "$STACKS_ROOT/webapp/compose.yaml"
}

@test "homepage: server and group checks skipped with INFO when homepage config is absent" {
  rm -rf "$STACKS_ROOT/homepage/config"
  run "$STACKS" lint -v --only homepage broken/routed
  [[ "$output" == *"homepage/config-unavailable"* ]]
  [[ "$output" != *"homepage/server-unknown"* ]]
}

@test "findings are grouped per stack by severity: ERROR, then WARN, then INFO" {
  run "$STACKS" lint -v broken
  # no ERROR after the first WARN, no WARN or ERROR after the first INFO
  awk '/^WARN/ { w = 1 } /^INFO/ { i = 1 } /^ERROR/ && w { bad = 1 } /^(ERROR|WARN)/ && i { bad = 1 } END { exit bad }' <<<"$output"
  grep -q '^ERROR' <<<"$output" && grep -q '^WARN' <<<"$output" && grep -q '^INFO' <<<"$output"
  # within one stack the grouping restarts: each stack lists its own errors first
  run "$STACKS" lint --only security webapp insecure
  e_line=$(grep -n '^ERROR insecure/' <<<"$output" | head -1 | cut -d: -f1)
  w_line=$(grep -n '^WARN  insecure/' <<<"$output" | head -1 | cut -d: -f1)
  [ "$e_line" -lt "$w_line" ]
}

@test "findings are colored on a terminal (gum must see the tty, so its output is not piped through a filter)" {
  needs_real_gum
  script --version 2>&1 | grep -q util-linux || skip "needs util-linux script(1) to get a pty"
  mkdir "$BATS_TEST_TMPDIR/realgum"
  ln -s "$BATS_TEST_DIRNAME/bin/docker" "$BATS_TEST_TMPDIR/realgum/docker"
  PATH="$BATS_TEST_TMPDIR/realgum:${PATH#"$BATS_TEST_DIRNAME/bin:"}" TERM=xterm-256color COLORTERM=truecolor \
    run script -qec "$STACKS lint --only security insecure/literals" /dev/null
  [[ "$output" == *$'\e[31mERROR'* ]]
  [[ "$output" == *$'\e[33mWARN'* ]]
}

@test "INFO findings are hidden without -v" {
  run "$STACKS" lint --only traefik webapp
  [[ "$output" != *"no-middleware"* ]]
  run "$STACKS" lint -v --only traefik webapp
  [[ "$output" == *"no-middleware"* ]]
}

@test "stack/service target filters findings" {
  run "$STACKS" lint --only wud broken/floating
  [[ "$output" == *"broken/floating"* ]]
  [[ "$output" != *"broken/latest"* ]]
}

@test "unknown ruleset is rejected" {
  run "$STACKS" lint --only nope webapp
  [ "$status" -eq 2 ]
}

@test "service targets are rejected for non-lint actions" {
  run "$STACKS" status webapp/app
  [ "$status" -eq 1 ]
  [[ "$output" == *"only work with lint"* ]]
}

@test "tier 3: docker compose resolve failure is an ERROR" {
  DOCKER_STUB_CONFIG_FAIL='required variable POSTGRES_USER is missing a value' run "$STACKS" lint webapp
  [ "$status" -eq 1 ]
  finding ERROR "webapp/*" compose/resolve "required variable POSTGRES_USER"
}

@test "tier 3 with real docker compose: missing .env is caught" {
  command -v docker >/dev/null || skip "no docker"
  docker compose version >/dev/null 2>&1 || skip "no compose plugin"
  # real docker, stubbed gum only
  mkdir "$BATS_TEST_TMPDIR/gumonly"; cp "$BATS_TEST_DIRNAME/bin/gum" "$BATS_TEST_TMPDIR/gumonly/"
  PATH="$BATS_TEST_TMPDIR/gumonly:${PATH#"$BATS_TEST_DIRNAME/bin:"}"
  rm "$STACKS_ROOT/webapp/.env"
  run "$STACKS" lint webapp
  [ "$status" -eq 1 ]
  [[ "$output" == *"compose/resolve"* ]]
}

@test "a crashing rule is reported and does not abort the run" {
  cp -r "$STACKS_RULES" "$BATS_TEST_TMPDIR/rules"
  echo '.services | this is not valid yq (' > "$BATS_TEST_TMPDIR/rules/traefik.yq"
  STACKS_RULES="$BATS_TEST_TMPDIR/rules" run "$STACKS" lint --only wud,traefik webapp
  [ "$status" -eq 1 ]
  finding ERROR "webapp/*" lint/rule-crashed traefik
  [[ "$output" == *"webapp: 1 error(s)"* ]]
}

@test "lint never prints resolved secrets" {
  printf 'POSTGRES_USER=u\nSECRET_TOKEN=hunter2hunter2\n' > "$STACKS_ROOT/webapp/.env"
  run "$STACKS" lint -v webapp
  [[ "$output" != *"hunter2"* ]]
}

@test "gate: up is blocked by lint errors, --no-lint bypasses" {
  run "$STACKS" up broken
  [ "$status" -eq 1 ]
  [[ "$output" == *"lint error(s)"* ]]
  [[ "$output" != *"docker compose up"* ]]
  run "$STACKS" up --no-lint broken
  [ "$status" -eq 0 ]
  [[ "$output" == *"docker compose up -d"* ]]
}

@test "gate: clean stack comes up" {
  run "$STACKS" up webapp
  [ "$status" -eq 0 ]
  [[ "$output" == *"docker compose up -d"* ]]
}

@test "fmt: rewrites list labels to sorted map form, idempotent, keeps \$\$" {
  run "$STACKS" fmt webapp
  [ "$status" -eq 0 ]
  grep -q 'homepage.container: webapp-app' "$STACKS_ROOT/webapp/compose.yaml"
  grep -qF '^3\.\d+\.\d+$$' "$STACKS_ROOT/webapp/compose.yaml"
  run "$STACKS" fmt webapp
  [[ "$output" == *"already canonical"* ]]
}

@test "fmt: declined confirm leaves the file untouched" {
  cp "$STACKS_ROOT/webapp/compose.yaml" "$BATS_TEST_TMPDIR/before.yaml"
  GUM_CONFIRM_RC=1 run "$STACKS" fmt webapp
  [ "$status" -eq 0 ]
  cmp "$STACKS_ROOT/webapp/compose.yaml" "$BATS_TEST_TMPDIR/before.yaml"
}

@test "fmt: skips stacks where labels carry comments" {
  mkdir "$STACKS_ROOT/commented"
  printf 'services:\n  a:\n    image: x:1\n    labels:\n      # keep me\n      - wud.watch=true\n' > "$STACKS_ROOT/commented/compose.yaml"
  cp "$STACKS_ROOT/commented/compose.yaml" "$BATS_TEST_TMPDIR/before.yaml"
  run "$STACKS" fmt commented
  [ "$status" -eq 0 ]
  [[ "$output" == *"would drop comments"* ]]
  cmp "$STACKS_ROOT/commented/compose.yaml" "$BATS_TEST_TMPDIR/before.yaml"
}

@test "completion: script is printed" {
  run "$STACKS" completion bash
  [ "$status" -eq 0 ]
  [[ "$output" == *"complete -F _stacks stacks"* ]]
}

@test "security ruleset fires every rule on the insecure fixture" {
  run "$STACKS" lint -v --only security insecure
  [ "$status" -eq 1 ]
  has_ids security/privileged security/host-namespace security/no-cap-drop security/no-new-privileges \
    security/image-unpinned security/image-floating security/broad-mount security/env-unguarded security/secret-literal
}

@test "security: a hardened pinned service is clean, an unhardened one is flagged" {
  run "$STACKS" lint -v --only security webapp
  nofinding "[A-Z]+" webapp/app "security/[a-z-]+"
  finding WARN webapp/postgres security/no-cap-drop
}

@test "security/env-unguarded: list and map caught, guarded, defaulted, HOME and escaped are not" {
  run "$STACKS" lint -v --only security insecure
  finding WARN insecure/unguarded security/env-unguarded
  finding WARN insecure/unguardedmap security/env-unguarded
  nofinding "[A-Z]+" insecure/hardened security/env-unguarded
  run "$STACKS" lint -v --only security webapp homepage wud
  [[ "$output" != *"security/env-unguarded"* ]]
}

@test "security/secret-literal: suffix names, literal values only; all ERROR" {
  run "$STACKS" lint -v --only security insecure
  finding ERROR insecure/literals security/secret-literal "DB_PASSWORD,API_KEY"
  finding ERROR insecure/literalmap security/secret-literal ADMIN_TOKEN
  finding WARN insecure/literals security/secret-literal SSH_PUBLIC_KEY
  [[ "$output" != *"DB_PASSWORD,API_KEY,SSH_PUBLIC_KEY"* ]]
  [[ "$output" != *"APP_SECRET,"* && "$output" != *"literal value for APP_SECRET"* ]]
  [[ "$output" != *"ADMIN_PASSWORD_FILE"* && "$output" != *"NODE_ENV"* && "$output" != *"EMPTY_PASSWORD"* ]]
  run "$STACKS" lint -v --only security webapp homepage wud
  [[ "$output" != *"security/secret-literal"* ]]
}

@test "socket-proxy ruleset fires every rule on the insecure fixture" {
  run "$STACKS" lint -v --only socket-proxy insecure
  [ "$status" -eq 1 ]
  has_ids socket-proxy/flags socket-proxy/network socket-proxy/direct
}

@test "socket-proxy/direct: short and long volume syntax are both an ERROR, a proxy is exempt" {
  run "$STACKS" lint -v --only socket-proxy insecure
  finding ERROR insecure/direct socket-proxy/direct
  finding ERROR insecure/directlong socket-proxy/direct
  nofinding "[A-Z]+" insecure/hardened socket-proxy/direct
  nofinding "[A-Z]+" insecure/proxy socket-proxy/direct
}

@test "socket-proxy: list and map env both caught, a correct proxy is clean" {
  run "$STACKS" lint -v --only socket-proxy insecure
  finding ERROR insecure/proxy socket-proxy/flags "enables POST,EXEC"
  finding ERROR insecure/proxymap socket-proxy/flags "enables VOLUMES"
  [[ "$output" != *"insecure/hardened"* ]]
  [[ "$output" != *"insecure/proxymap: docker-socket-proxy is on non-internal"* ]]
}

# The tables are rendered by gum itself, so these tests need the real gum (CI has it).
needs_real_gum() {
  (PATH=${PATH#"$BATS_TEST_DIRNAME/bin:"}; command -v gum >/dev/null) || skip "no real gum for table rendering"
}

@test "status: one gum table across stacks, ports deduped, image ids shortened, hosts resolved, empty stacks shown" {
  needs_real_gum
  run "$STACKS" status webapp homepage invalid
  [ "$status" -eq 0 ]
  [ "$(grep -c 'STACK ' <<<"$output")" -eq 1 ]
  grep -Eq '^│ STACK +│ SERVICE +│ IMAGE +│ STATUS +│ PORTS +│ HOST +│$' <<<"$output"
  # IPv4 and IPv6 publishers of one port collapse to one entry; an exposed-only port is kept;
  # every router Host() is listed, and homepage.href is ignored when a router host exists
  grep -Eq '^│ webapp +│ app +│ ghcr.io/example/webapp:3.11.0 +│ Up 10 hours \(healthy\) +│ 3000->3000/tcp +│ app.example.com, alt.example.com +│$' <<<"$output"
  grep -Eq '^│ webapp +│ postgres +│ postgres:18 +│ Up 13 hours \(healthy\) +│ 5432/tcp +│ - +│$' <<<"$output"
  # a bare image id is cut to sha256:<12 hex>; with no router, the homepage.href host is used
  grep -Eq '^│ homepage +│ app +│ sha256:2a7a6ba54f9d +│ Up 11 hours +│ - +│ h.example.com +│$' <<<"$output"
  [[ "$output" != *"2a7a6ba54f9dd78e"* ]]
  grep -Eq '^│ invalid +│ - +│ - +│ no containers +│ - +│ - +│$' <<<"$output"
}

@test "status: a failing docker compose ps is reported per stack and exits 1" {
  DOCKER_STUB_PS_FAIL='no configuration file provided' run "$STACKS" status webapp
  [ "$status" -eq 1 ]
  [[ "$output" == *"webapp: no configuration file provided"* ]]
}

@test "update: one confirmation for the batch, every image pulled before any stack comes up" {
  export STACKS_WUD_URL=http://wud.test DOCKER_STUB_LOG="$BATS_TEST_TMPDIR/docker.log" GUM_LOG="$BATS_TEST_TMPDIR/gum.log"
  run "$STACKS" update --no-lint webapp homepage
  [ "$status" -eq 0 ]
  grep -q 'ghcr.io/example/webapp:3.12.0' "$STACKS_ROOT/webapp/compose.yaml"
  grep -q 'example/dashboard:1.1.0' "$STACKS_ROOT/homepage/compose.yaml"
  [ "$(cat "$GUM_LOG")" = 'confirm: Apply?' ]
  [ "$(grep -E ': compose (pull|up)' "$DOCKER_STUB_LOG")" = $'webapp: compose pull\nhomepage: compose pull\nwebapp: compose up -d\nhomepage: compose up -d' ]
  [ "$(tail -n 3 <<<"$output")" = $'summary:\n  webapp: ok\n  homepage: ok' ]
}

@test "update: declining pulls and starts nothing" {
  export STACKS_WUD_URL=http://wud.test DOCKER_STUB_LOG="$BATS_TEST_TMPDIR/docker.log" GUM_CONFIRM_RC=1
  run "$STACKS" update --no-lint webapp homepage
  [ "$status" -eq 0 ]
  ! grep -qE ': compose (pull|up)' "$DOCKER_STUB_LOG"
}

@test "update: a stack whose pull fails is not recreated, the others still are" {
  export STACKS_WUD_URL=http://wud.test DOCKER_STUB_LOG="$BATS_TEST_TMPDIR/docker.log" DOCKER_STUB_PULL_FAIL=webapp
  run "$STACKS" update --no-lint webapp homepage
  [ "$status" -eq 1 ]
  [ "$(grep -E ': compose up' "$DOCKER_STUB_LOG")" = 'homepage: compose up -d' ]
  [ "$(tail -n 3 <<<"$output")" = $'summary:\n  webapp: failed\n  homepage: ok' ]
}

@test "summary: status reports what each stack is doing, not that the command ran" {
  needs_real_gum
  run "$STACKS" status webapp homepage invalid
  [ "$(tail -n 4 <<<"$output")" = $'summary:\n  webapp: running\n  homepage: running\n  invalid: no containers' ]
  DOCKER_STUB_PS_STATUS='Exited (0) 2 hours ago' run "$STACKS" status webapp homepage
  [ "$status" -eq 0 ]
  [ "$(tail -n 3 <<<"$output")" = $'summary:\n  webapp: stopped\n  homepage: stopped' ]
  DOCKER_STUB_PS_STATUS='Up 3 minutes (unhealthy)' run "$STACKS" status webapp homepage
  [ "$(tail -n 3 <<<"$output")" = $'summary:\n  webapp: unhealthy\n  homepage: unhealthy' ]
  # one of two containers down
  DOCKER_STUB_PS_STATUS_1='Exited (1) 5 minutes ago' run "$STACKS" status webapp invalid
  [ "$(tail -n 3 <<<"$output")" = $'summary:\n  webapp: partial (1/2 up)\n  invalid: no containers' ]
  DOCKER_STUB_PS_STATUS='Restarting (1) 3 seconds ago' run "$STACKS" status webapp homepage
  [ "$(tail -n 3 <<<"$output")" = $'summary:\n  webapp: restarting\n  homepage: restarting' ]
}

@test "summary: a multi-stack run ends with a 'summary:' block of 'stack: ok|failed' lines; a single stack has none" {
  needs_real_gum
  run "$STACKS" up --no-lint webapp homepage
  [ "$status" -eq 0 ]
  [ "$(tail -n 3 <<<"$output")" = $'summary:\n  webapp: ok\n  homepage: ok' ]
  run "$STACKS" up broken webapp homepage
  [ "$status" -eq 1 ]
  [ "$(tail -n 4 <<<"$output")" = $'summary:\n  broken: failed\n  webapp: ok\n  homepage: ok' ]
  run "$STACKS" lint broken invalid webapp
  [ "$status" -eq 1 ]
  [ "$(tail -n 4 <<<"$output")" = $'summary:\n  broken: failed\n  invalid: failed\n  webapp: ok' ]
  # status: the table comes first, then the block
  run "$STACKS" status webapp homepage
  [ "$(tail -n 3 <<<"$output")" = $'summary:\n  webapp: running\n  homepage: running' ]
  DOCKER_STUB_PS_FAIL='boom' run "$STACKS" status webapp homepage
  [ "$(tail -n 3 <<<"$output")" = $'summary:\n  webapp: failed\n  homepage: failed' ]
  run "$STACKS" up webapp
  [[ "$output" != *"summary:"* ]]
  # service targets keep their full name, so two services of one stack stay distinct
  run "$STACKS" lint --only security,socket-proxy webapp/app insecure/literals insecure/direct
  [ "$(tail -n 4 <<<"$output")" = $'summary:\n  webapp/app: ok\n  insecure/literals: failed\n  insecure/direct: failed' ]
}

@test "list: prints the stacks under the root, one per line, and exits 0" {
  run "$STACKS" list
  [ "$status" -eq 0 ]
  [ "$output" = $'broken\nhomepage\ninsecure\ninvalid\nwebapp' ]
}

@test "list: an empty root is an error" {
  STACKS_ROOT="$BATS_TEST_TMPDIR/none" run "$STACKS" list
  [ "$status" -eq 1 ]
  [[ "$output" == *"no stacks found"* ]]
}

# A PATH with only the basics: proves --help/--version run before the dependency checks.
barepath() {
  local t d="$BATS_TEST_TMPDIR/bare"
  mkdir -p "$d"
  for t in bash env dirname readlink sed cat; do ln -sf "$(command -v "$t")" "$d/$t"; done
  echo "$d"
}

@test "help: --help, -h and 'lint --help' print usage and exit 0, even without yq, gum or docker" {
  local bare; bare=$(barepath)
  for args in "--help" "-h" "lint --help" "up -h"; do
    # shellcheck disable=SC2086
    PATH="$bare" run "$STACKS" $args
    [ "$status" -eq 0 ]
    [[ "$output" == "Usage: stacks"* ]]
  done
  [[ "$output" == *"STACKS_ROOT"* && "$output" == *"--no-lint"* && "$output" == *"list "* ]]
}

@test "version: --version and -V print 'stacks <version>' and exit 0, even without dependencies" {
  local bare; bare=$(barepath)
  PATH="$bare" run "$STACKS" --version
  [ "$status" -eq 0 ]
  [[ "$output" == "stacks "* && "$output" != *$'\n'* ]]
  PATH="$bare" run "$STACKS" -V
  [ "$status" -eq 0 ]
  [[ "$output" == "stacks "* ]]
}

@test "version: the release stamp (sed on VERSION=dev) is what --version reports" {
  grep -qx 'VERSION=dev' "$STACKS"
  sed 's/^VERSION=dev$/VERSION=9.8.7/' "$STACKS" > "$BATS_TEST_TMPDIR/stamped"
  chmod +x "$BATS_TEST_TMPDIR/stamped"
  run "$BATS_TEST_TMPDIR/stamped" --version
  [ "$status" -eq 0 ]
  [ "$output" = "stacks 9.8.7" ]
}

@test "errors: unknown action and unknown option exit 2 and point at --help" {
  run "$STACKS" frobnicate
  [ "$status" -eq 2 ]
  [[ "$output" == *"unknown action: frobnicate"* && "$output" == *"stacks --help"* ]]
  run "$STACKS" lint --bogus webapp
  [ "$status" -eq 2 ]
  [[ "$output" == *"unknown option: --bogus"* && "$output" == *"stacks --help"* ]]
}

@test "completion: actions, stacks, services, flags" {
  run "$STACKS" __complete ""
  [[ "$output" == *"lint"* && "$output" == *"fmt"* && "$output" == *"completion"* ]]
  run "$STACKS" __complete lint ""
  [[ "$output" == *"webapp"* && "$output" == *"all"* ]]
  run "$STACKS" __complete lint "webapp/"
  [[ "$output" == *"webapp/app"* && "$output" == *"webapp/postgres"* ]]
  run "$STACKS" __complete lint --only ""
  [ "$output" = $'wud\ntraefik\nhomepage\nsecurity\nsocket-proxy' ]
  run "$STACKS" __complete lint -
  [[ "$output" == *"--only"* && "$output" == *"-v"* ]]
  run "$STACKS" __complete up -
  [ "$output" = $'--no-lint\n--help' ]
  run "$STACKS" __complete lint -
  [[ "$output" == *"--help"* ]]
  run "$STACKS" __complete -
  [ "$output" = $'--help\n--version' ]
  run "$STACKS" __complete ""
  [[ "$output" == *"list"* ]]
  # while completing, --help is a word to complete, not a request for usage
  run "$STACKS" __complete lint --help
  [[ "$output" != *"Usage:"* ]]
}

@test "completion: the generated bash function completes through the CLI" {
  mkdir "$BATS_TEST_TMPDIR/onpath"; ln -s "$STACKS" "$BATS_TEST_TMPDIR/onpath/stacks"
  PATH="$BATS_TEST_TMPDIR/onpath:$PATH" run bash -c '
    eval "$(stacks completion bash)"
    COMP_WORDS=(stacks lint web); COMP_CWORD=2
    _stacks; printf "%s\n" "${COMPREPLY[@]}"'
  [ "$status" -eq 0 ]
  [ "$output" = "webapp" ]
}

@test "defaults: root is ~/custom_apps and rules sit next to the real script, even through a symlink" {
  mkdir -p "$BATS_TEST_TMPDIR/h" "$BATS_TEST_TMPDIR/bin"
  cp -r "$STACKS_ROOT" "$BATS_TEST_TMPDIR/h/custom_apps"
  ln -s "$STACKS" "$BATS_TEST_TMPDIR/bin/stacks"
  unset STACKS_ROOT STACKS_RULES
  HOME="$BATS_TEST_TMPDIR/h" run "$BATS_TEST_TMPDIR/bin/stacks" lint --only wud,traefik webapp
  [ "$status" -eq 0 ]
  [[ "$output" == *"webapp: 0 error(s), 0 warning(s)"* ]]
}

@test "output format: LEVEL stack/service:line rule message, line is the service key in the file" {
  run "$STACKS" lint -v --only security webapp
  want=$(grep -n '^  postgres:' "$STACKS_ROOT/webapp/compose.yaml" | cut -d: -f1)
  [[ "$output" == *"WARN  webapp/postgres:$want security/no-cap-drop no cap_drop"* ]]
  [[ "$output" != *"security/no-cap-drop webapp/postgres"* ]]
  run "$STACKS" lint invalid
  [[ "$output" == *"ERROR invalid/* yaml/parse "* ]]
}

# ---- new / edit ----------------------------------------------------------------

# editor NAME BODY: an executable $EDITOR that runs BODY with the file as $1
editor() {
  printf '#!/usr/bin/env bash\n%s\n' "$2" >"$BATS_TEST_TMPDIR/$1"
  chmod +x "$BATS_TEST_TMPDIR/$1"
  export EDITOR="$BATS_TEST_TMPDIR/$1"
  unset VISUAL
}

@test "new: creates an empty compose.yaml, .env (600) and data/, and it lints clean" {
  run "$STACKS" new fresh-app
  [ "$status" -eq 0 ]
  d=$STACKS_ROOT/fresh-app
  [ -f "$d/compose.yaml" ] && [ -d "$d/data" ] && [ -f "$d/.env" ]
  [ "$(stat -c %a "$d/.env" 2>/dev/null || stat -f %Lp "$d/.env")" = 600 ]
  [ "$(head -n1 "$d/compose.yaml")" = "name: fresh-app" ]
  grep -q '^services: {} # replace {} with your services$' "$d/compose.yaml"
  run "$STACKS" lint fresh-app
  [ "$status" -eq 0 ]
  [[ "$output" == *"fresh-app: 0 error(s), 0 warning(s)"* ]]
  run "$STACKS" list
  [[ "$output" == *"fresh-app"* ]]
  run "$STACKS" new true   # a name YAML would read as a boolean stays a string
  [ "$(yq '.name | tag' "$STACKS_ROOT/true/compose.yaml")" = '!!str' ]
}

@test "new: no template unless asked for, even when one is configured" {
  mkdir -p "$HOME/.config/stacks"
  printf 'services:\n  s:\n    image: {{IMAGE}}\n' >"$HOME/.config/stacks/template.yaml"
  run "$STACKS" new unasked
  [ "$status" -eq 0 ]
  grep -q '^services: {}' "$STACKS_ROOT/unasked/compose.yaml"
  STACKS_TEMPLATE="$BATS_TEST_TMPDIR/nope.yaml" run "$STACKS" new unasked2
  [ "$status" -eq 0 ]
  grep -q '^services: {}' "$STACKS_ROOT/unasked2/compose.yaml"
}

@test "new: --set without a template, and empty option values, exit 2 and create nothing" {
  run "$STACKS" new refused --set IMAGE=a:1
  [ "$status" -eq 2 ]
  [[ "$output" == *"--set"*"--template"* ]]
  for opt in --from= --template= --services=; do
    run "$STACKS" new refused "$opt"
    [ "$status" -eq 2 ] || { echo "accepted: $opt"; return 1; }
  done
  run "$STACKS" new refused --from ''
  [ "$status" -eq 2 ]
  [ ! -e "$STACKS_ROOT/refused" ]
}

@test "new --from: the built-in template gives a stack that lints clean" {
  printf 'services:\n  app:\n    image: ghcr.io/example/builtin:1.0.0\n' >"$BATS_TEST_TMPDIR/min.yaml"
  run "$STACKS" new builtin --from "$BATS_TEST_TMPDIR/min.yaml"
  [ "$status" -eq 0 ]
  grep -q 'container_name: builtin-app' "$STACKS_ROOT/builtin/compose.yaml"
  run "$STACKS" lint builtin
  [ "$status" -eq 0 ]
  [[ "$output" == *"builtin: 0 error(s), 0 warning(s)"* ]]
}

@test "new: refuses a name that exists and leaves it alone" {
  echo keep >"$STACKS_ROOT/webapp/marker"
  run "$STACKS" new webapp
  [ "$status" -eq 1 ]
  [[ "$output" == *"already exists"* ]]
  [ "$(cat "$STACKS_ROOT/webapp/marker")" = keep ]
  mkdir "$STACKS_ROOT/plain"
  run "$STACKS" new plain
  [ "$status" -eq 1 ]
  [ ! -e "$STACKS_ROOT/plain/compose.yaml" ]
}

@test "new: bad names and options exit 2 and create nothing" {
  for n in Upper a/b ../x -x .hidden all 'two words' ''; do
    run "$STACKS" new "$n"
    [ "$status" -eq 2 ] || { echo "accepted: '$n'"; return 1; }
  done
  run "$STACKS" new
  [ "$status" -eq 2 ]
  run "$STACKS" new one two
  [ "$status" -eq 2 ]
  [ "$(ls "$STACKS_ROOT" | wc -l)" -eq 5 ]
}

@test "new: a missing STACKS_ROOT is an error, not created" {
  STACKS_ROOT="$BATS_TEST_TMPDIR/nope" run "$STACKS" new x
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not exist"* ]]
  [ ! -e "$BATS_TEST_TMPDIR/nope" ]
}

# A template with one service, a required {{IMAGE}}, a defaulted {{HOST:...}} and Homepage's own {{...}} syntax.
template() {
  cat >"$BATS_TEST_TMPDIR/tpl.yaml" <<'EOF'
name: {{NAME}}

networks:
  proxy:
    external: true

services:
  app:
    container_name: {{NAME}}-{{SERVICE}}
    image: {{IMAGE}}   # pin the tag
    restart: unless-stopped
    cap_drop: [ALL]
    networks: [default, proxy]
    labels:
      - wud.watch=true
      - traefik.http.routers.{{NAME}}.rule=Host(`{{HOST:%NAME%.example.com}}`)
      - homepage.widget.url={{HOMEPAGE_VAR_URL}}
EOF
  export STACKS_TEMPLATE="$BATS_TEST_TMPDIR/tpl.yaml"
}

source_compose() {
  cat >"$BATS_TEST_TMPDIR/src.yaml" <<'EOF'
services:
  web:
    image: nginx:1.27
    restart: always
    ports: ["80:80"]
    labels:
      - foo=bar
      - wud.watch=false
      - homepage.description={{.Name}}
    volumes:
      - ./html:/usr/share/nginx/html
  db:
  cache:
    image: redis:7
volumes:
  pgdata:
EOF
}

@test "new: asks for each {{FOO}} (once), uses the default on Enter, quotes awkward answers" {
  template
  GUM_INPUT_IMAGE='ghcr.io/x/y: 1 #z' run "$STACKS" new asked --template "$STACKS_TEMPLATE"
  [ "$status" -eq 0 ]
  f=$STACKS_ROOT/asked/compose.yaml
  grep -q '^name: asked$' "$f"
  grep -q 'container_name: asked-app' "$f"
  grep -qF "image: 'ghcr.io/x/y: 1 #z'" "$f"
  grep -qF 'Host(`asked.example.com`)' "$f"          # %NAME% in a default
  grep -qF "{{HOMEPAGE_VAR_URL}}" "$f"                # Homepage's syntax is left alone
  ! grep -q '__STK' "$f"
  yq -e '.services.app.labels."wud.watch" == "true"' "$f" >/dev/null
  # the new file is already what `fmt` would write
  run "$STACKS" fmt asked
  [[ "$output" == *"already canonical"* ]]
}

@test "new: --set answers without asking, and an unused --set is noted" {
  template
  run "$STACKS" new setapp --template "$STACKS_TEMPLATE" --set IMAGE=nginx:1 --set HOST=a.test --set NOPE=1
  [ "$status" -eq 0 ]
  [[ "$output" == *"--set NOPE=... matched no placeholder"* ]]
  grep -qF 'Host(`a.test`)' "$STACKS_ROOT/setapp/compose.yaml"
  grep -q 'image: nginx:1' "$STACKS_ROOT/setapp/compose.yaml"
  run "$STACKS" new bad --set image=x
  [ "$status" -eq 2 ]
  run "$STACKS" new bad --set NAME=x
  [ "$status" -eq 2 ]
}

@test "new: no answer (ctrl-c, no tty) or an empty one creates nothing" {
  template
  run "$STACKS" new nothing --template "$STACKS_TEMPLATE"
  [ "$status" -eq 1 ]
  [[ "$output" == *"no value for IMAGE"* ]]
  [ ! -e "$STACKS_ROOT/nothing" ]
  run "$STACKS" new nothing --template "$STACKS_TEMPLATE" --set IMAGE=
  [ "$status" -eq 1 ]
  [ ! -e "$STACKS_ROOT/nothing" ]
  run "$STACKS" new nothing --template "$STACKS_TEMPLATE" --set $'IMAGE=a\nb'
  [ "$status" -eq 1 ]
  [ ! -e "$STACKS_ROOT/nothing" ]
}

@test "new: template lookup when morphing: --template, STACKS_TEMPLATE, ~/.config/stacks/template.yaml" {
  printf 'services:\n  w:\n    image: w:1\n' >"$BATS_TEST_TMPDIR/in.yaml"
  mkdir -p "$HOME/.config/stacks"
  printf 'services:\n  s:\n    user: from-home\n' >"$HOME/.config/stacks/template.yaml"
  run "$STACKS" new viahome --from "$BATS_TEST_TMPDIR/in.yaml"
  grep -q from-home "$STACKS_ROOT/viahome/compose.yaml"
  printf 'services:\n  s:\n    user: from-env\n' >"$BATS_TEST_TMPDIR/env.yaml"
  STACKS_TEMPLATE="$BATS_TEST_TMPDIR/env.yaml" run "$STACKS" new viaenv --from "$BATS_TEST_TMPDIR/in.yaml"
  grep -q from-env "$STACKS_ROOT/viaenv/compose.yaml"
  printf 'services:\n  s:\n    user: from-flag\n' >"$BATS_TEST_TMPDIR/flag.yaml"
  STACKS_TEMPLATE="$BATS_TEST_TMPDIR/env.yaml" run "$STACKS" new viaflag --from "$BATS_TEST_TMPDIR/in.yaml" --template "$BATS_TEST_TMPDIR/flag.yaml"
  grep -q from-flag "$STACKS_ROOT/viaflag/compose.yaml"
  run "$STACKS" new missing --template "$BATS_TEST_TMPDIR/nope.yaml"
  [ "$status" -eq 1 ]
  [[ "$output" == *"template not found"* ]]
  [ ! -e "$STACKS_ROOT/missing" ]
}

@test "new: a template that is not a compose file is an error and creates nothing" {
  printf 'services: [\n' >"$BATS_TEST_TMPDIR/bad.yaml"
  run "$STACKS" new t1 --template "$BATS_TEST_TMPDIR/bad.yaml"
  [ "$status" -eq 1 ]
  printf 'name: x\n' >"$BATS_TEST_TMPDIR/nosvc.yaml"
  run "$STACKS" new t2 --template "$BATS_TEST_TMPDIR/nosvc.yaml"
  [ "$status" -eq 1 ]
  [[ "$output" == *"services map"* ]]
  printf 'name: {{SERVICE}}\nservices:\n  s:\n    image: a:1\n' >"$BATS_TEST_TMPDIR/svc.yaml"
  run "$STACKS" new t3 --template "$BATS_TEST_TMPDIR/svc.yaml"
  [ "$status" -eq 1 ]
  [[ "$output" == *"SERVICE"* ]]
  [ ! -e "$STACKS_ROOT/t1" ] && [ ! -e "$STACKS_ROOT/t2" ] && [ ! -e "$STACKS_ROOT/t3" ]
}

@test "new --from: input wins, template fills gaps, labels merge, maps of the input survive" {
  template; source_compose
  run "$STACKS" new morphed --from "$BATS_TEST_TMPDIR/src.yaml" --set IMAGE=zzz:1
  [ "$status" -eq 0 ]
  f=$STACKS_ROOT/morphed/compose.yaml
  [[ "$output" == *"uses ./ mounts"* ]]
  [[ "$output" != *"build"* ]]
  [[ "$output" == *"created "* && "$output" == *"next: stacks edit morphed"* ]]
  [ "$(yq '.name' "$f")" = morphed ]
  [ "$(yq '.services.web.image' "$f")" = nginx:1.27 ]            # input image beats {{IMAGE}}
  [ "$(yq '.services.web.restart' "$f")" = always ]              # input beats template
  [ "$(yq '.services.web.container_name' "$f")" = morphed-web ]  # template fills, {{SERVICE}} per service
  [ "$(yq '.services.web.cap_drop[0]' "$f")" = ALL ]
  [ "$(yq '.services.web.ports[0]' "$f")" = 80:80 ]
  [ "$(yq '.services.web.labels.foo' "$f")" = bar ]              # labels are merged
  [ "$(yq '.services.web.labels."wud.watch"' "$f")" = false ]    # input label wins
  [ "$(yq '.services.web.labels."homepage.description"' "$f")" = '{{.Name}}' ]
  [ "$(yq '.services.db.container_name' "$f")" = morphed-db ]    # a bare "db:" still gets the template
  [ "$(yq '.services.db.image' "$f")" = zzz:1 ]                  # ...and asks for what it lacks
  [ "$(yq '.services.cache.image' "$f")" = redis:7 ]
  [ "$(yq '.networks.proxy.external' "$f")" = true ]             # top level: template fills
  yq -e '.volumes | has("pgdata")' "$f" >/dev/null               # ...and the input's stays
  ! grep -q 'image: nginx:1.27 *# pin' "$f"                      # no stale template comment on an input value
  [ "$(stat -c %a "$STACKS_ROOT/morphed/.env" 2>/dev/null || stat -f %Lp "$STACKS_ROOT/morphed/.env")" = 600 ]
  [ -d "$STACKS_ROOT/morphed/data" ]
}

@test "new --from-stdin: same as --from; a README fence is dropped; messages say (stdin)" {
  template; source_compose
  { echo '```yaml'; cat "$BATS_TEST_TMPDIR/src.yaml"; echo '```'; } >"$BATS_TEST_TMPDIR/fenced.yaml"
  run "$STACKS" new piped --from-stdin --set IMAGE=zzz:1 <"$BATS_TEST_TMPDIR/fenced.yaml"
  [ "$status" -eq 0 ]
  [[ "$output" == *"note: (stdin) uses ./ mounts"* ]]
  f=$STACKS_ROOT/piped/compose.yaml
  [ "$(yq '.services.web.image' "$f")" = nginx:1.27 ]
  [ "$(yq '.services.web.container_name' "$f")" = piped-web ]
  [ "$(yq '.services.db.image' "$f")" = zzz:1 ]
  run "$STACKS" new piped2 --from-stdin --services web --set IMAGE=zzz:1 <"$BATS_TEST_TMPDIR/src.yaml"
  [ "$status" -eq 0 ]
  [ "$(yq '.services.cache | has("container_name")' "$STACKS_ROOT/piped2/compose.yaml")" = false ]
}

@test "new --from-stdin: empty or invalid input, or both sources, creates nothing" {
  template
  run "$STACKS" new e1 --from-stdin </dev/null
  [ "$status" -eq 1 ]
  [[ "$output" == *"nothing on stdin"* ]]
  run "$STACKS" new e2 --from-stdin <<<"foo: bar"
  [ "$status" -eq 1 ]
  [[ "$output" == *"(stdin): not a compose file"* ]]
  run "$STACKS" new e3 --from-stdin --from /dev/null </dev/null
  [ "$status" -eq 2 ]
  [ ! -e "$STACKS_ROOT/e1" ] && [ ! -e "$STACKS_ROOT/e2" ] && [ ! -e "$STACKS_ROOT/e3" ]
}

@test "new: Compose ${VAR} and $$ are not template arguments; they pass through, in the template and the input" {
  cat >"$BATS_TEST_TMPDIR/env.yaml" <<'EOF'
services:
  app:
    image: {{IMAGE}}
    environment:
      DB_PASSWORD: ${DB_PASSWORD:?set it in .env}
      TZ: ${TZ:-Etc/UTC}
    labels:
      - wud.tag.include=^1\.\d+\.\d+$$
EOF
  printf 'services:\n  w:\n    image: w:1\n    environment:\n      API_KEY: ${API_KEY:?set it}\n' >"$BATS_TEST_TMPDIR/in.yaml"
  run "$STACKS" new envq --template "$BATS_TEST_TMPDIR/env.yaml" --set IMAGE=a:1
  [ "$status" -eq 0 ]
  f=$STACKS_ROOT/envq/compose.yaml
  [ "$(yq '.services.app.environment.DB_PASSWORD' "$f")" = '${DB_PASSWORD:?set it in .env}' ]
  [ "$(yq '.services.app.environment.TZ' "$f")" = '${TZ:-Etc/UTC}' ]
  [ "$(yq '.services.app.labels."wud.tag.include"' "$f")" = '^1\.\d+\.\d+$$' ]
  run "$STACKS" new envm --template "$BATS_TEST_TMPDIR/env.yaml" --from "$BATS_TEST_TMPDIR/in.yaml" --set IMAGE=a:1
  [ "$status" -eq 0 ]
  f=$STACKS_ROOT/envm/compose.yaml
  [ "$(yq '.services.w.environment.API_KEY' "$f")" = '${API_KEY:?set it}' ]
  [ "$(yq '.services.w.environment.DB_PASSWORD' "$f")" = '${DB_PASSWORD:?set it in .env}' ]
}

@test "new --from: the file is block style, not one flow-style line, for a services-only or flow-style input" {
  # nothing but "services:" leaves an empty {} to merge; a service may be written as {image: x}
  printf 'services:\n  swing:\n    image: ghcr.io/x/swing:1.0.0\n    ports:\n      - "1970:1970"\n    environment:\n      - A=b\n' >"$BATS_TEST_TMPDIR/only.yaml"
  run "$STACKS" new swing --from "$BATS_TEST_TMPDIR/only.yaml"
  [ "$status" -eq 0 ]
  f=$STACKS_ROOT/swing/compose.yaml
  [ "$(head -n1 "$f")" = "name: swing" ]
  ! grep -qE '^[{]|^services: *[{]|^  [a-z]+: *[{]' "$f"
  [ "$(yq '.services.swing.container_name' "$f")" = swing-swing ]
  printf 'services: {web: {image: "w:1"}, db: {image: "d:1"}}\n' >"$BATS_TEST_TMPDIR/flow.yaml"
  run "$STACKS" new flowy --from-stdin <"$BATS_TEST_TMPDIR/flow.yaml"
  [ "$status" -eq 0 ]
  f=$STACKS_ROOT/flowy/compose.yaml
  [ "$(head -n1 "$f")" = "name: flowy" ]
  grep -q '^  web:$' "$f" && grep -q '^  db:$' "$f"
  ! grep -qE '^[{]|^services: *[{]' "$f"
}

@test "new: {{@key}} is the service's own merged value, so a label follows the input's container_name" {
  cat >"$BATS_TEST_TMPDIR/ref.yaml" <<'EOF'
services:
  app:
    container_name: {{NAME}}-{{SERVICE}}
    image: {{IMAGE}}
    labels:
      - homepage.container={{@container_name}}
      - homepage.siteMonitor=http://{{@container_name}}:8080
EOF
  printf 'services:\n  swing:\n    container_name: swingmusic\n    image: s:1\n  other:\n    image: o:1\n' >"$BATS_TEST_TMPDIR/refin.yaml"
  run "$STACKS" new refs --template "$BATS_TEST_TMPDIR/ref.yaml" --from "$BATS_TEST_TMPDIR/refin.yaml"
  [ "$status" -eq 0 ]
  f=$STACKS_ROOT/refs/compose.yaml
  [ "$(yq '.services.swing.labels."homepage.container"' "$f")" = swingmusic ]
  [ "$(yq '.services.swing.labels."homepage.siteMonitor"' "$f")" = http://swingmusic:8080 ]
  [ "$(yq '.services.other.labels."homepage.container"' "$f")" = refs-other ]
  run "$STACKS" new refs2 --template "$BATS_TEST_TMPDIR/ref.yaml" --set IMAGE=a:1
  [ "$status" -eq 0 ]
  [ "$(yq '.services.app.labels."homepage.container"' "$STACKS_ROOT/refs2/compose.yaml")" = refs2-app ]
  printf 'services:\n  app:\n    image: a:1\n    labels:\n      - x={{@nosuch}}\n' >"$BATS_TEST_TMPDIR/badref.yaml"
  run "$STACKS" new refs3 --template "$BATS_TEST_TMPDIR/badref.yaml"
  [ "$status" -eq 1 ]
  [[ "$output" == *"nosuch"* ]]
  [ ! -e "$STACKS_ROOT/refs3" ]
}

@test "new --from: IMAGE is only asked when some service lacks an image" {
  template
  printf 'services:\n  a:\n    image: a:1\n  b:\n    image: b:2\n' >"$BATS_TEST_TMPDIR/two.yaml"
  run "$STACKS" new noask --from "$BATS_TEST_TMPDIR/two.yaml"   # no --set, no GUM_INPUT_IMAGE: asking would fail
  [ "$status" -eq 0 ]
  [ "$(yq '.services.b.image' "$STACKS_ROOT/noask/compose.yaml")" = b:2 ]
}

@test "new --from --services: only the named services get the template" {
  template; source_compose
  run "$STACKS" new part --from "$BATS_TEST_TMPDIR/src.yaml" --services web --set IMAGE=zzz:1
  [ "$status" -eq 0 ]
  f=$STACKS_ROOT/part/compose.yaml
  [ "$(yq '.services.web.container_name' "$f")" = part-web ]
  [ "$(yq '.services.cache | has("container_name")' "$f")" = false ]
  [ "$(yq '.services.cache.image' "$f")" = redis:7 ]
  run "$STACKS" new part2 --from "$BATS_TEST_TMPDIR/src.yaml" --services nope --set IMAGE=x
  [ "$status" -eq 1 ]
  [[ "$output" == *"no service nope"* ]]
  run "$STACKS" new part3 --services web
  [ "$status" -eq 2 ]
  [ ! -e "$STACKS_ROOT/part2" ] && [ ! -e "$STACKS_ROOT/part3" ]
}

@test "new --from: input anchors are resolved, and the built-in template works too" {
  cat >"$BATS_TEST_TMPDIR/anch.yaml" <<'EOF'
x-common: &common
  restart: always
services:
  a:
    <<: *common
    image: a:1
EOF
  run "$STACKS" new anch --from "$BATS_TEST_TMPDIR/anch.yaml"
  [ "$status" -eq 0 ]
  f=$STACKS_ROOT/anch/compose.yaml
  [ "$(yq '.services.a.restart' "$f")" = always ]
  [ "$(yq '.services.a.container_name' "$f")" = anch-a ]
  [ "$(yq '.services.a.read_only' "$f")" = true ]
}

@test "new --from: bad input, a multi-service template, a missing file" {
  template
  run "$STACKS" new f1 --from "$BATS_TEST_TMPDIR/none.yaml"
  [ "$status" -eq 1 ]
  printf 'foo: bar\n' >"$BATS_TEST_TMPDIR/notc.yaml"
  run "$STACKS" new f2 --from "$BATS_TEST_TMPDIR/notc.yaml"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not a compose file"* ]]
  printf 'services:\n  a:\n    image: a:1\n  b:\n    image: b:1\n' >"$BATS_TEST_TMPDIR/multi.yaml"
  run "$STACKS" new f3 --from "$BATS_TEST_TMPDIR/multi.yaml" --template "$BATS_TEST_TMPDIR/multi.yaml"
  [ "$status" -eq 1 ]
  [[ "$output" == *"exactly one"* ]]
  [ ! -e "$STACKS_ROOT/f1" ] && [ ! -e "$STACKS_ROOT/f2" ] && [ ! -e "$STACKS_ROOT/f3" ]
}

@test "new: a template with several services is fine without --from" {
  cat >"$BATS_TEST_TMPDIR/multi.yaml" <<'EOF'
services:
  web:
    image: w:1
    container_name: {{NAME}}-{{SERVICE}}
  db:
    image: d:1
    container_name: {{NAME}}-{{SERVICE}}
EOF
  run "$STACKS" new duo --template "$BATS_TEST_TMPDIR/multi.yaml"
  [ "$status" -eq 0 ]
  [ "$(yq '.services.db.container_name' "$STACKS_ROOT/duo/compose.yaml")" = duo-db ]
}

@test "new: completion offers its flags" {
  run "$STACKS" __complete new -
  [[ "$output" == *"--from-stdin"* && "$output" == *"--from"* && "$output" == *"--template"* && "$output" == *"--set"* && "$output" == *"--services"* ]]
}

@test "edit: no change leaves the file and lints nothing" {
  editor ed.sh ':'
  before=$(cat "$STACKS_ROOT/webapp/compose.yaml")
  run "$STACKS" edit webapp
  [ "$status" -eq 0 ]
  [[ "$output" == *"no changes"* ]]
  [ "$(cat "$STACKS_ROOT/webapp/compose.yaml")" = "$before" ]
  [ ! -e "$STACKS_ROOT/webapp/.compose.edit.yaml" ]
}

@test "edit: a clean change is saved, in place, with the original mode" {
  editor ed.sh 'printf "# edited\n" >>"$1"'
  chmod 640 "$STACKS_ROOT/webapp/compose.yaml"
  run "$STACKS" edit webapp
  [ "$status" -eq 0 ]
  [[ "$output" == *"saved compose.yaml"* ]]
  [ "$(tail -1 "$STACKS_ROOT/webapp/compose.yaml")" = "# edited" ]
  [ "$(stat -c %a "$STACKS_ROOT/webapp/compose.yaml" 2>/dev/null || stat -f %Lp "$STACKS_ROOT/webapp/compose.yaml")" = 640 ]
  [ ! -e "$STACKS_ROOT/webapp/.compose.edit.yaml" ]
}

@test "edit: lint errors then discard leaves the original untouched" {
  editor ed.sh 'cp "'"$STACKS_ROOT"'/invalid/compose.yaml" "$1"'
  before=$(cat "$STACKS_ROOT/webapp/compose.yaml")
  GUM_CHOOSE=discard run "$STACKS" edit webapp
  [ "$status" -eq 1 ]
  [[ "$output" == *"ERROR"* && "$output" == *"discarded"* ]]
  [ "$(cat "$STACKS_ROOT/webapp/compose.yaml")" = "$before" ]
  [ ! -e "$STACKS_ROOT/webapp/.compose.edit.yaml" ]
}

@test "edit: no answer from gum (ctrl-c, no tty) counts as discard" {
  editor ed.sh 'cp "'"$STACKS_ROOT"'/invalid/compose.yaml" "$1"'
  before=$(cat "$STACKS_ROOT/webapp/compose.yaml")
  run "$STACKS" edit webapp
  [ "$status" -eq 1 ]
  [ "$(cat "$STACKS_ROOT/webapp/compose.yaml")" = "$before" ]
}

@test "edit: lint errors then 'save anyway' writes the file" {
  editor ed.sh 'cp "'"$STACKS_ROOT"'/invalid/compose.yaml" "$1"'
  want=$(cat "$STACKS_ROOT/invalid/compose.yaml")
  GUM_CHOOSE="save anyway" run "$STACKS" edit webapp
  [ "$status" -eq 0 ]
  [ "$(cat "$STACKS_ROOT/webapp/compose.yaml")" = "$want" ]
}

@test "edit: 'edit again' reopens the same copy, and a fixed file is then saved" {
  editor ed.sh 'n=$(cat "'"$BATS_TEST_TMPDIR"'/n" 2>/dev/null || echo 0); echo $((n+1)) >"'"$BATS_TEST_TMPDIR"'/n"
if [ "$n" = 0 ]; then printf "services: [broken\n" >"$1"; else cp "'"$STACKS_ROOT"'/webapp/compose.yaml" "$1"; printf "# second pass\n" >>"$1"; fi'
  GUM_CHOOSE="edit again" run "$STACKS" edit webapp
  [ "$status" -eq 0 ]
  [ "$(cat "$BATS_TEST_TMPDIR/n")" = 2 ]
  [ "$(tail -1 "$STACKS_ROOT/webapp/compose.yaml")" = "# second pass" ]
}

@test "edit: warnings alone do not block the save" {
  printf 'services:\n  app:\n    image: ghcr.io/example/warnme:1.0.0\n' >"$BATS_TEST_TMPDIR/min.yaml"
  "$STACKS" new warnme --from "$BATS_TEST_TMPDIR/min.yaml" >/dev/null
  editor ed.sh 'grep -v cap_drop "$1" >"'"$BATS_TEST_TMPDIR"'/w" && cat "'"$BATS_TEST_TMPDIR"'/w" >"$1"'
  run "$STACKS" edit warnme
  [ "$status" -eq 0 ]
  [[ "$output" == *"WARN"*"security/no-cap-drop"* ]]
  [[ "$output" == *"saved compose.yaml"* ]]
  ! grep -q cap_drop "$STACKS_ROOT/warnme/compose.yaml"
}

@test "edit: errors are reported against the edited file's lines" {
  editor ed.sh 'cp "'"$STACKS_ROOT"'/insecure/compose.yaml" "$1"'
  GUM_CHOOSE=discard run "$STACKS" edit webapp
  want=$(grep -n '^  direct:' "$STACKS_ROOT/insecure/compose.yaml" | cut -d: -f1)
  [[ "$output" == *"webapp/direct:$want"* ]]
}

@test "edit: a failing editor aborts and changes nothing" {
  editor ed.sh 'printf "junk\n" >"$1"; exit 3'
  before=$(cat "$STACKS_ROOT/webapp/compose.yaml")
  run "$STACKS" edit webapp
  [ "$status" -eq 1 ]
  [[ "$output" == *"editor failed"* ]]
  [ "$(cat "$STACKS_ROOT/webapp/compose.yaml")" = "$before" ]
  [ ! -e "$STACKS_ROOT/webapp/.compose.edit.yaml" ]
}

@test "edit: VISUAL wins over EDITOR, and the editor may carry arguments" {
  editor ed.sh 'printf "# from EDITOR\n" >>"$2"'
  printf '#!/usr/bin/env bash\nprintf "# from VISUAL $1\\n" >>"$2"\n' >"$BATS_TEST_TMPDIR/vis.sh"
  chmod +x "$BATS_TEST_TMPDIR/vis.sh"
  VISUAL="$BATS_TEST_TMPDIR/vis.sh -w" run "$STACKS" edit webapp
  [ "$status" -eq 0 ]
  [ "$(tail -1 "$STACKS_ROOT/webapp/compose.yaml")" = "# from VISUAL -w" ]
}

@test "edit: a leftover copy blocks a second edit" {
  editor ed.sh 'printf "# x\n" >>"$1"'
  : >"$STACKS_ROOT/webapp/.compose.edit.yaml"
  run "$STACKS" edit webapp
  [ "$status" -eq 1 ]
  [[ "$output" == *".compose.edit.yaml exists"* ]]
  [ -e "$STACKS_ROOT/webapp/.compose.edit.yaml" ]
  [ "$(tail -1 "$STACKS_ROOT/webapp/compose.yaml")" != "# x" ]
}

@test "edit: a compose file changed on disk meanwhile is not overwritten" {
  editor ed.sh 'printf "# mine\n" >>"$1"; printf "# theirs\n" >>"'"$STACKS_ROOT"'/webapp/compose.yaml"'
  run "$STACKS" edit webapp
  [ "$status" -eq 1 ]
  [[ "$output" == *"compose.yaml.edited"* ]]
  [ "$(tail -1 "$STACKS_ROOT/webapp/compose.yaml")" = "# theirs" ]
  [ "$(tail -1 "$STACKS_ROOT/webapp/compose.yaml.edited")" = "# mine" ]
  [ ! -e "$STACKS_ROOT/webapp/.compose.edit.yaml" ]
}

@test "edit: unknown stack, no compose file, bad arguments" {
  editor ed.sh ':'
  run "$STACKS" edit nope
  [ "$status" -eq 1 ]
  [[ "$output" == *"no stack named nope"* ]]
  mkdir "$STACKS_ROOT/empty"
  run "$STACKS" edit empty
  [ "$status" -eq 1 ]
  [[ "$output" == *"no compose file"* ]]
  run "$STACKS" edit
  [ "$status" -eq 2 ]
  run "$STACKS" edit ../webapp
  [ "$status" -eq 2 ]
  run "$STACKS" edit -x
  [ "$status" -eq 2 ]
}

@test "edit: works for docker-compose.yml and keeps that name" {
  mv "$STACKS_ROOT/webapp/compose.yaml" "$STACKS_ROOT/webapp/docker-compose.yml"
  editor ed.sh 'printf "# x\n" >>"$1"'
  run "$STACKS" edit webapp
  [ "$status" -eq 0 ]
  [[ "$output" == *"saved docker-compose.yml"* ]]
  [ ! -e "$STACKS_ROOT/webapp/compose.yaml" ]
}

@test "new/edit: completion offers the actions; edit completes stacks but not 'all'" {
  run "$STACKS" __complete ""
  [[ "$output" == *"new"* && "$output" == *"edit"* ]]
  run "$STACKS" __complete edit ""
  [[ "$output" == *"webapp"* && "$output" != *"all"* ]]
  run "$STACKS" __complete new ""
  [ -z "$output" ]
}

@test "new/edit: appear in --help" {
  run "$STACKS" --help
  [[ "$output" == *"new <name>"* && "$output" == *"edit <name>"* && "$output" == *"VISUAL"* ]]
}

# ---- enable / disable ----------------------------------------------------------

@test "disable: sets x-stacks.disabled first in the file; enable removes it and the emptied block" {
  run "$STACKS" disable webapp
  [ "$status" -eq 0 ]
  [ "$output" = "webapp: disabled" ]
  [ "$(head -n 2 "$STACKS_ROOT/webapp/compose.yaml")" = $'x-stacks:\n  disabled: true' ]
  run "$STACKS" disable webapp
  [ "$output" = "webapp: already disabled" ]
  run "$STACKS" enable webapp
  [ "$output" = "webapp: enabled" ]
  ! grep -q x-stacks "$STACKS_ROOT/webapp/compose.yaml"
  cmp "$STACKS_ROOT/webapp/compose.yaml" "$BATS_TEST_DIRNAME/fixtures/root/webapp/compose.yaml"
}

@test "enable: keeps the rest of an x-stacks block" {
  printf 'x-stacks:\n  disabled: true\n  lint:\n    ignore: [traefik/published-port]\n' |
    cat - "$BATS_TEST_DIRNAME/fixtures/root/webapp/compose.yaml" >"$STACKS_ROOT/webapp/compose.yaml"
  run "$STACKS" enable webapp
  [ "$status" -eq 0 ]
  [ "$(yq '."x-stacks".lint.ignore[0]' "$STACKS_ROOT/webapp/compose.yaml")" = traefik/published-port ]
  [ "$(yq '."x-stacks" | has("disabled")' "$STACKS_ROOT/webapp/compose.yaml")" = false ]
}

@test "disable: bad names and missing stacks fail; no name is a usage error" {
  run "$STACKS" disable
  [ "$status" -eq 2 ]
  run "$STACKS" disable nosuch
  [ "$status" -eq 1 ]
  [[ "$output" == *"no stack named nosuch"* ]]
  run "$STACKS" disable ../x
  [ "$status" -eq 2 ]
}

@test "disabled stacks: 'all' and the default lint skip them, with a note; naming one warns and runs" {
  "$STACKS" disable broken webapp >/dev/null
  run "$STACKS" lint
  [[ "$output" == *"skipping disabled: broken webapp"* ]]
  [[ "$output" != *"== broken"* ]]
  [[ "$output" == *"== homepage"* ]] && [[ "$output" != *"== webapp"* ]]
  run "$STACKS" lint broken
  [[ "$output" == *"warning: broken is disabled"* ]]
  [[ "$output" == *"broken/"* ]]
  run "$STACKS" up --no-lint all
  [[ "$output" != *"== broken"* ]]
  "$STACKS" list | grep -qx broken   # list still shows every stack
}

@test "disable/enable: completion offers only the stacks each can act on" {
  "$STACKS" disable broken >/dev/null
  run "$STACKS" __complete ""
  [[ "$output" == *$'\n'disable* ]] && [[ "$output" == *$'\n'enable* ]]
  run "$STACKS" __complete enable ""
  [ "$output" = broken ]
  run "$STACKS" __complete disable ""
  [[ "$output" != *broken* ]] && [[ "$output" == *webapp* ]] && [[ "$output" != *all* ]]
}

@test "disable: a compose file that does not parse is left alone" {
  run "$STACKS" disable invalid
  [ "$status" -eq 1 ]
  cmp "$STACKS_ROOT/invalid/compose.yaml" "$BATS_TEST_DIRNAME/fixtures/root/invalid/compose.yaml"
}
