#!/bin/sh
# Single-entry G1 verification gate for apm-go (local and CI).
#
#   sh tools/check.sh [--race] [--offline] [--base REF] [--out DIR]
#
# Runs every G1 gate in order, continues after failures so one run reports
# everything that is wrong, and writes all logs into .verify-evidence/<run>/gates/
# (or --out DIR).
set -eu

ROOT=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
cd "$ROOT"

STATICCHECK_VERSION=2026.2.1
GOVULNCHECK_VERSION=v1.7.0
SLOW_PACKAGES="cmd/apm-go internal/globalskill"
SLOW_TIMEOUT=30m

race=
offline=
base=
base_explicit=
out=

die() { echo "check: $*" >&2; exit 2; }

while [ $# -gt 0 ]; do
  case "$1" in
    --race) race=1; shift ;;
    --offline) offline=1; shift ;;
    --base) [ $# -ge 2 ] || die "--base requires a ref"; base=$2; base_explicit=1; shift 2 ;;
    --out) [ $# -ge 2 ] || die "--out requires a directory"; out=$2; shift 2 ;;
    -h|--help)
      sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *) die "unknown option: $1 (usage: tools/check.sh [--race] [--offline] [--base REF] [--out DIR])" ;;
  esac
done

if [ -n "$base_explicit" ]; then
  git rev-parse --verify -q "$base^{commit}" >/dev/null 2>&1 || die "invalid --base ref: $base (does not resolve to a commit)"
  git merge-base "$base" HEAD >/dev/null 2>&1 || die "invalid --base ref: $base (no merge-base with HEAD)"
else
  if git rev-parse --verify -q "origin/main^{commit}" >/dev/null 2>&1 && git merge-base origin/main HEAD >/dev/null 2>&1; then
    base=origin/main
  elif git rev-parse --verify -q "main^{commit}" >/dev/null 2>&1 && git merge-base main HEAD >/dev/null 2>&1; then
    base=main
  else
    base=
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

cacheparent="${XDG_CACHE_HOME:-$HOME/.cache}/apm-go-verify"
TMPDIR="$cacheparent/tmp"
export TMPDIR
mkdir -p "$cacheparent"
(cd "$cacheparent" && rm -rf tmp)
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
  git ls-files -z '*.go' > "$out/go-files.tmp" || { echo "git ls-files failed"; return 2; }
  [ -s "$out/go-files.tmp" ] || { echo "no .go file listed"; return 2; }
  silent xargs -0 gofmt -l < "$out/go-files.tmp"
}

run_vet() {
  if [ -z "$offline" ]; then
    if ! go mod download > "$out/prewarm-vet.tmp" 2>&1; then
      cat "$out/prewarm-vet.tmp"
      rm -f "$out/prewarm-vet.tmp"
      return 1
    fi
    rm -f "$out/prewarm-vet.tmp"
  fi
  silent go vet ./...
}

run_staticcheck() {
  checks=$(sed -n 's/^checks *= *\[\(.*\)\].*/\1/p' staticcheck.conf | tr -d ' "')
  [ -n "$checks" ] || { echo "staticcheck.conf has no checks list"; return 2; }
  goexe=$(go env GOEXE)
  sc_dir="$cacheparent/bin/staticcheck-$STATICCHECK_VERSION-$GOTOOLCHAIN"
  sc_bin="$sc_dir/staticcheck$goexe"
  if [ ! -x "$sc_bin" ]; then
    if [ -n "$offline" ]; then
      echo "staticcheck $STATICCHECK_VERSION ($GOTOOLCHAIN) not cached at $sc_bin; run once online to populate cache"
      return 1
    fi
    mkdir -p "$sc_dir"
    if ! GOBIN="$sc_dir" go install "honnef.co/go/tools/cmd/staticcheck@$STATICCHECK_VERSION" > "$out/prewarm-sc.tmp" 2>&1; then
      cat "$out/prewarm-sc.tmp"
      rm -f "$out/prewarm-sc.tmp"
      return 1
    fi
    rm -f "$out/prewarm-sc.tmp"
  fi
  silent "$sc_bin" -checks "$checks" ./...
}

go_test() {
  go test -count=1 -shuffle="$seed" ${race:+-race} "$@"
}

run_test() {
  module=$(sed -n 's/^module //p' go.mod)
  packages=$(go list ./...) || { echo "go list ./... failed"; return 1; }
  slow=
  for p in $SLOW_PACKAGES; do
    printf '%s\n' "$packages" | grep -qxF "$module/$p" || { echo "go list ./... does not list $module/$p"; return 1; }
    slow="$slow $module/$p"
  done
  rest=
  for p in $packages; do
    case "$slow " in *" $p "*) ;; *) rest="$rest $p" ;; esac
  done
  [ -n "$rest" ] || { echo "go list ./... lists no package besides$slow"; return 1; }

  rest_rc=0
  slow_rc=0
  go_test $rest || rest_rc=$?
  go_test -timeout "$SLOW_TIMEOUT" $slow || slow_rc=$?
  [ "$rest_rc" -eq 0 ] && [ "$slow_rc" -eq 0 ] && return 0
  failures=$(grep -E '^(FAIL|--- FAIL|panic:)' "$out/test.log")
  printf '%s\n' "$failures" "go test failed: rc=$slow_rc for$slow, rc=$rest_rc for the other packages"
  return 1
}

run_realexec() {
  mkdir -p "$out/realexec"
  go build -o "$out/realexec/apm-go" ./cmd/apm-go || return 1
  REALEXEC_ART="$out/realexec" REALEXEC_BIN="$out/realexec/apm-go" sh tools/realexec.sh > "$out/realexec.out" 2>&1
  rc=$?
  cat "$out/realexec.out"
  [ "$rc" -eq 0 ] && grep -q '^real-execution:' "$out/realexec.out" && ! grep -q '^FAIL' "$out/realexec.out"
}

run_comments() {
  silent go run ./tools/newcomments "$base"
}

run_classify() {
  py=
  for name in python3 python; do
    if "$name" -c '' >/dev/null 2>&1; then py=$name; break; fi
  done
  [ -n "$py" ] || { echo "error: no python3 on PATH"; return 2; }
  git show "$base:verification/verify.py" > "$out/verify.py" 2>/dev/null || cp verification/verify.py "$out/verify.py" || return 2
  "$py" "$out/verify.py" classify --base "$base" --json "$out/classify.json"
}

file_added_lines() {
  f=$1
  if ! git --literal-pathspecs ls-files --error-unmatch "$f" >/dev/null 2>&1; then
    [ -f "$f" ] && cat "$f" || true
    return 0
  fi
  git --literal-pathspecs diff -U0 --no-renames "$base" -- "$f" | grep '^+[^+]' || true
}

list_changed() {
  {
    git diff --no-renames --name-only -z "$base...HEAD" &&
      git diff --no-renames --name-only -z &&
      git diff --no-renames --cached --name-only -z &&
      git ls-files --others --exclude-standard -z
  } > "$out/changed-nul.tmp" &&
    tr '\n\000' '\001\n' < "$out/changed-nul.tmp" > "$out/changed-lines.tmp" &&
    LC_ALL=C sort -u "$out/changed-lines.tmp" > "$changed" &&
    ! grep -q "$(printf '\001')" "$changed"
}

shown_name() {
  case "$1" in
    *[[:space:]\"\'\\]*) printf "'%s'" "$(printf '%s\n' "$1" | sed "s/'/'\\\\''/g")" ;;
    *) printf '%s' "$1" ;;
  esac
}

run_triage() {
  tlog="$out/triage.log"
  changed="$out/changed.tmp"
  : > "$tlog"

  if [ -z "$base" ]; then
    {
      echo "base: none"
      echo "risk_tier: unknown"
      echo "error: no valid base branch (origin/main or main) with a merge-base with HEAD; pass --base REF"
    } > "$tlog"
    record "FAIL  triage: risk_tier=unknown (no valid base ref; log: $tlog)"
    fail=1
    return 0
  fi

  if ! list_changed; then
    {
      echo "base: $base"
      echo "risk_tier: unknown"
      echo "error: git could not list the changed files, or a changed file has a line break in its name"
    } > "$tlog"
    record "FAIL  triage: risk_tier=unknown (no list of changed files; log: $tlog)"
    fail=1
    return 0
  fi

  classify_rc=0
  run_classify > "$out/classify.log" 2>&1 || classify_rc=$?
  tier=$(sed -n 's/^risk_tier: //p' "$out/classify.log")

  rule_hits=""
  while IFS= read -r f; do
    case "$f" in
      REVIEW.md|staticcheck.conf|verification/*|tools/newcomments/*|\
      .github/workflows/ci.yml|.github/workflows/mutation.yml|.github/workflows/post-merge.yml|\
      tools/check.sh|tools/realexec.sh|spec/conformance/*|\
      .apm/skills/verify-apm-go/scripts/verify.sh|.agents/skills/verify-apm-go/scripts/verify.sh|.claude/skills/verify-apm-go/scripts/verify.sh|\
      .apm/skills/verify-globalskill/scripts/mutants.py|.agents/skills/verify-globalskill/scripts/mutants.py|.claude/skills/verify-globalskill/scripts/mutants.py|\
      .apm/skills/verify-deploy-ownership/scripts/check.py|.agents/skills/verify-deploy-ownership/scripts/check.py|.claude/skills/verify-deploy-ownership/scripts/check.py|\
      .apm/skills/verify-deploy-ownership/model/*|.agents/skills/verify-deploy-ownership/model/*|.claude/skills/verify-deploy-ownership/model/*)
        rule_hits="$rule_hits $(shown_name "$f")"
        ;;
    esac
  done < "$changed"

  {
    echo "base: $base"
    [ -n "$tier" ] || echo "risk_tier: unknown"
    cat "$out/classify.log"
    if [ -n "$rule_hits" ]; then
      printf '%s\n' "rule_files_require_human_decision:$rule_hits"
    fi

    r_hits=0
    while IFS= read -r f; do
      case "$f" in
        internal/rootfs/*|internal/deploy/*|internal/globalskill/*|internal/archive/*)
          if file_added_lines "$f" | grep -Eq 'filepath\.|os\.Lstat|EvalSymlinks|strings\.Split'; then
            printf '%s\n' "reliability_hit: R-01 ($f)"
            r_hits=1
            break
          fi
          ;;
      esac
    done < "$changed"
    while IFS= read -r f; do
      case "$f" in
        internal/lockfile/*|cmd/apm-go/install*.go|cmd/apm-go/uninstall*.go|cmd/apm-go/update*.go)
          printf '%s\n' "reliability_hit: R-02 ($f)"
          r_hits=1
          break
          ;;
      esac
    done < "$changed"
    while IFS= read -r f; do
      case "$f" in
        cmd/apm-go/install*.go|internal/deploy/*|internal/lockfile/*)
          printf '%s\n' "reliability_hit: R-03 ($f)"
          r_hits=1
          break
          ;;
      esac
    done < "$changed"
    if [ "$r_hits" -eq 0 ]; then
      echo "reliability_hit: none"
    fi
  } > "$tlog"

  if [ "$classify_rc" -eq 0 ]; then
    record "ok    triage: risk_tier=$tier, $(sed -n 's/^probe: /probe /p' "$out/classify.log")"
  else
    record "FAIL  triage: risk_tier=${tier:-unknown} (rc=$classify_rc; log: $tlog)"
    grep -E '^(tamper|fix|verify|error): ' "$out/classify.log" | sed 's/^/      /'
    fail=1
  fi
  if [ -n "$rule_hits" ]; then
    record "note  rule-governing files changed (human decision required):$rule_hits"
  fi
  sed -n 's/^warn: //p' "$out/classify.log" | while IFS= read -r line; do
    record "note  $line"
  done
  sed -n '/^reliability_hit: R-/p' "$tlog" | while IFS= read -r line; do
    record "note  $line"
  done
}

seed=$(date +%s)
record "toolchain $GOTOOLCHAIN, shuffle seed $seed, race=${race:-0}, logs in $out"

step gofmt run_gofmt
step vet run_vet
step staticcheck run_staticcheck
step build go build ./...
[ -z "$base" ] || step comments run_comments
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
(cd "$cacheparent" && rm -rf tmp) 2>/dev/null || true

if [ "$fail" -eq 0 ]; then
  record "check: all steps passed"
else
  record "check: at least one step failed"
  exit 1
fi
