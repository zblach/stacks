#!/usr/bin/env bash
# Regenerates docs/*.png: real `stacks` output (rendered by gum) captured by freeze.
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
# freeze has one fixed ANSI palette whatever --theme says, and its yellow is a lime green.
# So gum runs through a wrapper that turns the palette indices stacks uses into gruvbox
# hex colors. This is for the screenshots only; stacks itself keeps terminal colors.
real_gum=$(command -v gum)
cat >"$bin/gum" <<WRAP
#!/usr/bin/env bash
args=()
while [ \$# -gt 0 ]; do
  args+=("\$1")
  if [ "\$1" = --foreground ] && [ \$# -gt 1 ]; then
    shift
    case \$1 in 1) c='#fb4934' ;; 2) c='#b8bb26' ;; 3) c='#fabd2f' ;; 212) c='#d3869b' ;; *) c=\$1 ;; esac
    args+=("\$c")
  fi
  shift
done
exec "$real_gum" "\${args[@]}"
WRAP
chmod +x "$bin/gum"
export PATH="$bin:$PATH" STACKS_ROOT="$repo/tests/fixtures/root" STACKS_RULES="$repo/rules"
export TERM=xterm-256color COLORTERM=truecolor   # without these gum emits no color

# shot NAME COMMAND: run COMMAND (no double quotes in it) on a pty and render its output
# to docs/NAME.png. freeze refuses a command that exits non-zero, and lint does when it
# finds errors, which is the point, so the command runs inside `bash -c "...; true"`.
# PNG, not SVG: an SVG on GitHub renders with whatever font the viewer has, which breaks
# the box-drawing alignment. A PNG carries its own font (freeze's bundled JetBrains Mono).
shot() {
  local cmd
  cmd=$(printf '%q ' freeze --execute "bash -c \"$2; true\"" --language ansi --theme gruvbox --window \
    --padding 20,24 --margin 0 -o "$repo/docs/$1.png")
  rm -f "$repo/docs/$1.png"
  script -qec "$cmd" /dev/null >/dev/null
  [ -s "$repo/docs/$1.png" ] || { echo "freeze wrote no docs/$1.png" >&2; exit 1; }
  echo "wrote docs/$1.png"
}

shot status "stacks status webapp homepage invalid"
shot lint "stacks lint --only security,socket-proxy webapp insecure/literals insecure/direct"
