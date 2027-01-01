#!/bin/sh
# Runs the verification engine of agent-home at the commit .github/workflows/ci.yml pins.
#
#   sh tools/engine.sh contract|classify|prove|replay|register ...
#
# The engine is kept in .verify-engine/. CI checks it out there; on another
# machine this script gets it once for each pinned commit.
set -eu

ROOT=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
cd "$ROOT"

URL=https://github.com/gn00678465/agent-home.git
DIR=.verify-engine
SKILL=.apm/skills/superagent

stop() { echo "error: $*" >&2; exit 2; }

pins=$(tr -d '\r' < .github/workflows/ci.yml | sed -n '/repository: gn00678465\/agent-home$/,/path: \.verify-engine$/s/^ *ref: *\([0-9a-f]\{40\}\)\( .*\)\{0,1\}$/\1/p' | sort -u)
case "$pins" in
  ''|*[!0-9a-f]*) stop ".github/workflows/ci.yml has to pin one full commit of agent-home" ;;
esac

has_pin() {
  [ -e "$DIR/.git" ] && [ "$(git -C "$DIR" rev-parse HEAD 2>/dev/null)" = "$pins" ] && [ -f "$DIR/$SKILL/scripts/verify_engine.py" ]
}

if ! has_pin; then
  echo "getting the verification engine at $pins" >&2
  [ -e "$DIR/.git" ] || git init -q "$DIR"
  git -C "$DIR" fetch -q --depth 1 "$URL" "$pins" || stop "cannot get commit $pins of $URL"
  git -C "$DIR" sparse-checkout set "$SKILL" || stop "cannot prepare $DIR"
  git -C "$DIR" -c advice.detachedHead=false checkout -q "$pins" || stop "$DIR has local changes; remove the directory and run this again"
  has_pin || stop "commit $pins of $URL has no verification engine"
fi

py=
for name in python3 python; do
  if "$name" -c 'import sys; sys.exit(sys.version_info < (3, 10))' >/dev/null 2>&1; then py=$name; break; fi
done
[ -n "$py" ] || stop "no Python 3.10 or later on PATH"
PYTHONUTF8=1 PYTHONDONTWRITEBYTECODE=1 exec "$py" "$DIR/$SKILL/scripts/verify_engine.py" "$@"
