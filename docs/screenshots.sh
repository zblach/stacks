#!/usr/bin/env bash
# Regenerates docs/*.svg: real `stacks` output (rendered by gum) captured by freeze.
# Uses the test fixtures and the stub docker, so it needs no stacks of its own and
# shows nothing from a real setup. Run it in the devcontainer, which has freeze, gum
# and util-linux `script` (freeze insists on a terminal for its input):
#   bash docs/screenshots.sh
set -euo pipefail
repo=$(cd "$(dirname "$(readlink -f "$0")")/.." && pwd)
for t in freeze gum script; do command -v "$t" >/dev/null || { echo "$t not found" >&2; exit 1; }; done

bin=$(mktemp -d); trap 'rm -rf "$bin"' EXIT
cp "$repo/tests/bin/docker" "$bin/docker"   # canned `docker compose` answers
ln -s "$repo/stacks" "$bin/stacks"          # so the trace line reads "+ stacks ..."
export PATH="$bin:$PATH" STACKS_ROOT="$repo/tests/fixtures/root" STACKS_RULES="$repo/rules"
export TERM=xterm-256color COLORTERM=truecolor   # without these gum emits no color

# shot NAME COMMAND: run COMMAND (no double quotes in it) on a pty and render its output
# to docs/NAME.svg. freeze refuses a command that exits non-zero, and lint does when it
# finds errors, which is the point, so the command runs inside `bash -c "...; true"`.
# A system font keeps the SVG small (freeze would otherwise embed a font, ~360 KB).
shot() {
  local cmd
  cmd=$(printf '%q ' freeze --execute "bash -c \"$2; true\"" --language ansi --window --font.family monospace \
    --padding 20,24 --margin 0 -o "$repo/docs/$1.svg")
  rm -f "$repo/docs/$1.svg"
  script -qec "$cmd" /dev/null >/dev/null
  [ -s "$repo/docs/$1.svg" ] || { echo "freeze wrote no docs/$1.svg" >&2; exit 1; }
  echo "wrote docs/$1.svg"
}

shot status "stacks status webapp homepage invalid"
shot lint "stacks lint --only security,socket-proxy webapp insecure/literals insecure/direct"
