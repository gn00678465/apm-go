#!/bin/sh
# Single-entry G1 verification gate for apm-go (local and CI).
#
#   sh tools/check.sh [--race] [--offline] [--base REF] [--out DIR]
#
# Runs every G1 gate in order, continues after failures so one run reports
# everything that is wrong, and writes all logs into .verify-evidence/<run>/gates/
# (or --out DIR). Also classifies diff risk tier (T0/T1/T2), rule-governing
# files, and REVIEW.md reliability items (R-XX).
set -eu

ROOT=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
cd "$ROOT"

STATICCHECK_VERSION=2026.2.1
GOVULNCHECK_VERSION=v1.7.0

race=
offline=
base=
out=

die() { echo "check: $*" >&2; exit 2; }

while [ $# -gt 0 ]; do
  case "$1" in
    --race) race=1; shift ;;
    --offline) offline=1; shift ;;
    --base) [ $# -ge 2 ] || die "--base requires a ref"; base=$2; shift 2 ;;
    --out) [ $# -ge 2 ] || die "--out requires a directory"; out=$2; shift 2 ;;
    -h|--help)
      sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *) die "unknown option: $1 (usage: tools/check.sh [--race] [--offline] [--base REF] [--out DIR])" ;;
  esac
done

if [ -z "$base" ]; then
  if git rev-parse --verify -q origin/main >/dev/null 2>&1; then
    base=origin/main
  elif git rev-parse --verify -q main >/dev/null 2>&1; then
    base=main
  else
    base=HEAD
  fi
fi

run_id=$(date +%Y%m%d-%H%M%S)
if [ -z "$out" ]; then
  out="$ROOT/.verify-evidence/$run_id/gates"
else
  case "$out" in
    /*|[A-Za-z]:/*|[A-Za-z]:\\*) ;;
    *) out="$ROOT/$out" ;;
  esac
fi

mkdir -p "$out"

GOTOOLCHAIN="go$(sed -n 's/^go //p' go.mod)"
export GOTOOLCHAIN

tmpparent="${XDG_CACHE_HOME:-$HOME/.cache}/apm-go-verify"
TMPDIR="$tmpparent/tmp"
export TMPDIR
mkdir -p "$tmpparent"
(cd "$tmpparent" && rm -rf tmp)
mkdir -p "$TMPDIR"

fail=0
summary="$out/summary.txt"
: > "$summary"

record() {
  printf '%s\n' "$*" | tee -a "$summary"
}

step() {
  name=$1
  shift
  if "$@" > "$out/$name.log" 2>&1; then
    record "ok    $name"
  else
    rc=$?
    record "FAIL  $name (rc=$rc); log: $out/$name.log"
    tail -15 "$out/$name.log" | sed 's/^/      /'
    fail=1
  fi
}

silent() {
  "$@" > "$out/findings.tmp" 2>&1
  rc=$?
  cat "$out/findings.tmp"
  [ "$rc" -eq 0 ] && [ ! -s "$out/findings.tmp" ]
}

run_gofmt() {
  files=$(git ls-files '*.go')
  [ -n "$files" ] || { echo "no .go file listed"; return 2; }
  silent gofmt -l $files
}

run_vet() {
  go mod download >/dev/null 2>&1 || return 1
  silent go vet ./...
}

run_staticcheck() {
  checks=$(sed -n 's/^checks *= *\[\(.*\)\].*/\1/p' staticcheck.conf | tr -d ' "')
  [ -n "$checks" ] || { echo "staticcheck.conf has no checks list"; return 2; }
  go run "honnef.co/go/tools/cmd/staticcheck@$STATICCHECK_VERSION" -version >/dev/null 2>&1 || return 1
  silent go run "honnef.co/go/tools/cmd/staticcheck@$STATICCHECK_VERSION" -checks "$checks" ./...
}

run_test() {
  if [ -n "$race" ]; then
    go test -count=1 -shuffle="$seed" -race ./...
  else
    go test -count=1 -shuffle="$seed" ./...
  fi
}

run_realexec() {
  mkdir -p "$out/realexec"
  go build -o "$out/realexec/apm-go" ./cmd/apm-go || return 1
  REALEXEC_ART="$out/realexec" REALEXEC_BIN="$out/realexec/apm-go" sh tools/realexec.sh > "$out/realexec.out" 2>&1
  rc=$?
  cat "$out/realexec.out"
  [ "$rc" -eq 0 ] && grep -q '^real-execution:' "$out/realexec.out" && ! grep -q '^FAIL' "$out/realexec.out"
}

run_triage() {
  tlog="$out/triage.log"
  : > "$tlog"

  changed=$(
    {
      git diff --name-only "$base...HEAD" 2>/dev/null || true
      git diff --name-only 2>/dev/null || true
      git diff --cached --name-only 2>/dev/null || true
      git ls-files --others --exclude-standard 2>/dev/null || true
    } | sort -u
  )

  added_lines=$(
    {
      git diff -U0 "$base...HEAD" 2>/dev/null || true
      git diff -U0 2>/dev/null || true
      git diff -U0 --cached 2>/dev/null || true
    } | grep '^+[^+]' || true
  )

  tier=T0
  t2_hits=""
  rule_hits=""
  auth_hits=""

  for f in $changed; do
    case "$f" in
      internal/resolver/*|internal/lockfile/*|internal/semver/*|internal/security/*|internal/credsec/*|internal/rootfs/*|internal/deploy/*|internal/gitops/*|internal/yamlcore/*)
        tier=T2
        t2_hits="$t2_hits $f"
        ;;
    esac
    case "$f" in
      REVIEW.md|staticcheck.conf|.github/workflows/ci.yml|.github/workflows/mutation.yml|tools/check.sh|tools/realexec.sh|spec/conformance/*|.agents/skills/verify-apm-go/scripts/verify.sh|.claude/skills/verify-apm-go/scripts/verify.sh)
        rule_hits="$rule_hits $f"
        ;;
    esac
    case "$f" in
      PRODUCT.md|ARCHITECTURE.md|AGENTS.md|GLOSSARY.md|REVIEW.md)
        auth_hits="$auth_hits $f"
        [ "$tier" = "T0" ] && tier=T1
        ;;
      *.go|go.mod|go.sum|tools/*|.github/workflows/*)
        [ "$tier" = "T0" ] && tier=T1
        ;;
    esac
  done

  {
    echo "base: $base"
    echo "risk_tier: $tier"
    if [ -n "$t2_hits" ]; then
      echo "t2_paths:$t2_hits"
    fi
    if [ -n "$auth_hits" ]; then
      echo "authority_docs:$auth_hits"
    fi
    if [ -n "$rule_hits" ]; then
      echo "rule_files_require_human_decision:$rule_hits"
    fi

    r_hits=0
    for f in $changed; do
      case "$f" in
        internal/rootfs/*|internal/deploy/*|internal/globalskill/*|internal/archive/*)
          if printf '%s\n' "$added_lines" | grep -Eq 'filepath\.|os\.Lstat|EvalSymlinks|strings\.Split'; then
            echo "reliability_hit: R-01 ($f)"
            r_hits=1
            break
          fi
          ;;
      esac
    done
    for f in $changed; do
      case "$f" in
        internal/lockfile/*|cmd/apm-go/install*.go|cmd/apm-go/uninstall*.go|cmd/apm-go/update*.go)
          echo "reliability_hit: R-02 ($f)"
          r_hits=1
          break
          ;;
      esac
    done
    for f in $changed; do
      case "$f" in
        cmd/apm-go/install*.go|internal/deploy/*|internal/lockfile/*)
          echo "reliability_hit: R-03 ($f)"
          r_hits=1
          break
          ;;
      esac
    done
    if [ "$r_hits" -eq 0 ]; then
      echo "reliability_hit: none"
    fi
  } > "$tlog"

  record "info  triage: tier=$tier (log: $tlog)"
  if [ -n "$rule_hits" ]; then
    record "note  rule-governing files changed (human decision required):$rule_hits"
  fi
  if grep -q '^reliability_hit: R-' "$tlog"; then
    grep '^reliability_hit: R-' "$tlog" | while IFS= read -r line; do
      record "note  $line"
    done
  fi
}

seed=$(date +%s)
record "toolchain $GOTOOLCHAIN, shuffle seed $seed, race=${race:-0}, logs in $out"

step gofmt run_gofmt
step vet run_vet
step staticcheck run_staticcheck
step build go build ./...
step test run_test
step realexec run_realexec

if [ -n "$offline" ]; then
  record "skip  govulncheck (--offline: it downloads the vulnerability database)"
elif go run "golang.org/x/vuln/cmd/govulncheck@$GOVULNCHECK_VERSION" ./... > "$out/govulncheck.log" 2>&1; then
  record "ok    govulncheck"
else
  count=$(grep -c '^Vulnerability #' "$out/govulncheck.log" 2>/dev/null || echo 0)
  record "note  govulncheck: $count finding(s) that the code calls, or the scan did not run; log: $out/govulncheck.log"
fi

run_triage

rm -f "$out/findings.tmp"
(cd "$tmpparent" && rm -rf tmp) 2>/dev/null || true

if [ "$fail" -eq 0 ]; then
  record "check: all steps passed"
else
  record "check: at least one step failed"
  exit 1
fi
