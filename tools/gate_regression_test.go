package tools_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func requireSH(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("sh not available on PATH: %v", err)
	}
	return p
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(wd)
}

func parallelOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Parallel()
	}
}

func isolatedGitEnv(home, cache, pathEnv string) []string {
	env := []string{
		"PATH=" + pathEnv,
		"HOME=" + home,
		"XDG_CACHE_HOME=" + cache,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	}
	if runtime.GOOS == "windows" {
		for _, k := range []string{"SYSTEMROOT", "WINDIR", "COMSPEC", "TEMP", "TMP", "USERPROFILE", "PATHEXT"} {
			if v := os.Getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	}
	return env
}

func runGit(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	full := append([]string{"-c", "maintenance.auto=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func writeTextFile(t *testing.T, p, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func setupFakeCheckRepo(t *testing.T, initBranch string, fakeGoScript string) (string, string, string, []string) {
	t.Helper()
	root := repoRoot(t)
	checkBytes, err := os.ReadFile(filepath.Join(root, "tools", "check.sh"))
	if err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	fakeBin := filepath.Join(base, "bin")
	home := filepath.Join(base, "home")
	cache := filepath.Join(base, "cache")
	for _, d := range []string{repo, fakeBin, home, cache} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if fakeGoScript == "" {
		fakeGoScript = `#!/bin/sh
case "$1" in
  env)
    if [ "${2:-}" = "GOEXE" ]; then echo ""; exit 0; fi
    ;;
  install)
    if [ -n "${GOBIN:-}" ]; then
      mkdir -p "$GOBIN"
      printf '#!/bin/sh\nexit 0\n' > "$GOBIN/staticcheck"
      chmod +x "$GOBIN/staticcheck"
    fi
    exit 0
    ;;
  build)
    while [ $# -gt 0 ]; do
      if [ "$1" = "-o" ] && [ $# -ge 2 ]; then
        printf '#!/bin/sh\nexit 0\n' > "$2"
        chmod +x "$2"
      fi
      shift
    done
    exit 0
    ;;
  list)
    printf 'example.com/fake/%s\n' cmd/apm-go internal/globalskill internal/globalskill/projector internal/rootfs
    exit 0
    ;;
  mod|vet|test|run)
    exit 0
    ;;
esac
exit 0
`
	}
	writeTextFile(t, filepath.Join(fakeBin, "go"), fakeGoScript, 0o755)
	writeTextFile(t, filepath.Join(fakeBin, "gofmt"), "#!/bin/sh\nexit 0\n", 0o755)

	pathEnv := fakeBin + string(os.PathListSeparator) + os.Getenv("PATH")
	env := isolatedGitEnv(home, cache, pathEnv)

	writeTextFile(t, filepath.Join(repo, "tools", "check.sh"), string(checkBytes), 0o755)
	writeTextFile(t, filepath.Join(repo, "tools", "realexec.sh"), "#!/bin/sh\necho 'real-execution: 1/1 ok'\n", 0o755)
	writeTextFile(t, filepath.Join(repo, "go.mod"), "module example.com/fake\n\ngo 1.26.12\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "staticcheck.conf"), "checks = [\"all\"]\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "a.go"), "package fake\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "README.md"), "readme\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "install.sh"), "#!/bin/sh\n", 0o755)
	writeTextFile(t, filepath.Join(repo, "REVIEW.md"), "review\n", 0o644)
	engineSH, err := os.ReadFile(filepath.Join(root, "tools", "engine.sh"))
	if err != nil {
		t.Fatal(err)
	}
	writeTextFile(t, filepath.Join(repo, "tools", "engine.sh"), string(engineSH), 0o755)
	writeTextFile(t, filepath.Join(repo, ".gitignore"), ".verify-engine/\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "VERIFY.yaml"), "preset: go\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "verification", "replay.json"), "{}\n", 0o644)
	writeTextFile(t, filepath.Join(repo, ".github", "CODEOWNERS"), "* @owner\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "internal", "archive", "clean_test.go"), "package archive\n\nfunc TestClean(t *testing.T) {\n\tt.Error(1)\n\tt.Error(2)\n}\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "spec", "conformance", "a.md"), "spec\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "internal", "rootfs", "a.go"), "package rootfs\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "internal", "archive", "clean.go"), "package archive\n", 0o644)
	writeTextFile(t, filepath.Join(repo, ".apm", "skills", "verify-apm-go", "scripts", "verify.sh"), "#!/bin/sh\n", 0o755)
	writeTextFile(t, filepath.Join(repo, ".agents", "skills", "verify-apm-go", "scripts", "verify.sh"), "#!/bin/sh\n", 0o755)
	writeTextFile(t, filepath.Join(repo, ".claude", "skills", "verify-apm-go", "scripts", "verify.sh"), "#!/bin/sh\n", 0o755)
	for _, root := range []string{".apm", ".agents", ".claude"} {
		skills := filepath.Join(repo, root, "skills")
		writeTextFile(t, filepath.Join(skills, "verify-globalskill", "scripts", "mutants.py"), "pass\n", 0o644)
		writeTextFile(t, filepath.Join(skills, "verify-deploy-ownership", "scripts", "check.py"), "pass\n", 0o644)
		writeTextFile(t, filepath.Join(skills, "verify-deploy-ownership", "model", "DeployOwnership.tla"), "model\n", 0o644)
	}
	engine := filepath.Join(repo, ".verify-engine")
	runGit(t, root, env, "init", "-q", engine)
	pinEngine(t, repo, commitEngine(t, engine, env, engineSays("risk_tier: low", "probe: not required")))
	writeTextFile(t, filepath.Join(repo, ".github", "workflows", "mutation.yml"), "name: mut\n", 0o644)

	runGit(t, repo, env, "init", "-q", "-b", initBranch)
	runGit(t, repo, env, "add", ".")
	runGit(t, repo, env, "commit", "-q", "-m", "init")
	if initBranch == "main" {
		runGit(t, repo, env, "checkout", "-q", "-b", "feat")
	}
	return repo, fakeBin, cache, env
}

const enginePath = ".apm/skills/superagent/scripts/verify_engine.py"

func engineSays(lines ...string) string {
	return fmt.Sprintf("import sys\nsys.stdout.reconfigure(newline='\\n')\nprint(%q)\nsys.exit(%q.count('fix: ') > 0)\n", strings.Join(lines, "\n"), strings.Join(lines, "\n"))
}

func commitEngine(t *testing.T, dir string, env []string, script string) string {
	t.Helper()
	writeTextFile(t, filepath.Join(dir, filepath.FromSlash(enginePath)), script, 0o644)
	runGit(t, dir, env, "add", "-A")
	runGit(t, dir, env, "commit", "-q", "-m", "engine")
	return headOf(t, dir)
}

func headOf(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func pinEngine(t *testing.T, repo, commit string) {
	t.Helper()
	step := "name: ci\n      - uses: actions/checkout@v4\n        with:\n          repository: gn00678465/agent-home\n          ref: " + commit + "  # main\n          path: .verify-engine\n"
	writeTextFile(t, filepath.Join(repo, ".github", "workflows", "ci.yml"), step, 0o644)
}

func useRealEngine(t *testing.T, repo string, env []string) {
	t.Helper()
	root := repoRoot(t)
	source := filepath.Join(root, ".verify-engine")
	if _, err := os.Stat(filepath.Join(source, ".git")); err != nil {
		t.Skip("the verification engine is not here; `sh tools/engine.sh register` gets it")
	}
	engine := filepath.Join(repo, ".verify-engine")
	if err := os.RemoveAll(engine); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(engine, os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	pinEngine(t, repo, headOf(t, source))
	for _, name := range []string{"VERIFY.yaml", "verification/contract-extra.md", "verification/probe-extra.md", "verification/replay.json"} {
		text, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if name == "verification/replay.json" {
			var register map[string]any
			if err := json.Unmarshal(text, &register); err != nil {
				t.Fatal(err)
			}
			register["cases"] = []any{}
			if text, err = json.Marshal(register); err != nil {
				t.Fatal(err)
			}
		}
		writeTextFile(t, filepath.Join(repo, filepath.FromSlash(name)), string(text), 0o644)
		writeOneFilePerPattern(t, repo, text)
	}
	runGit(t, repo, env, "add", "-A")
	runGit(t, repo, env, "commit", "-q", "-m", "settings")
	runGit(t, repo, env, "branch", "-f", "main")
}

const fakeToolNotUsed = 97

const withFakeToolsFirst = `dir=$(cd "$1" && pwd) || exit 97
shift
PATH="$dir:$PATH"
export PATH
for fake in "$dir"/*; do
  name=${fake##*/}
  found=$(command -v "$name")
  [ "$found" = "$fake" ] || { echo "$name is $found, not the fake $fake"; exit 97; }
done
exec /bin/sh "$@"`

func runCheckSH(t *testing.T, shPath, repo string, env []string, args ...string) (int, string, string) {
	t.Helper()
	outDir := filepath.Join(t.TempDir(), "gates")
	fakeBin := filepath.ToSlash(filepath.Join(filepath.Dir(repo), "bin"))
	fullArgs := append([]string{"-c", withFakeToolsFirst, "sh", fakeBin, "tools/check.sh", "--out", filepath.ToSlash(outDir)}, args...)
	cmd := exec.Command(shPath, fullArgs...)
	cmd.Dir = repo
	cmd.Env = env
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	rc := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			rc = ee.ExitCode()
		} else {
			t.Fatalf("failed to run sh tools/check.sh: %v", err)
		}
	}
	if rc == fakeToolNotUsed {
		t.Fatalf("%s does not run the fake tools: %s", shPath, buf.String())
	}
	return rc, buf.String(), outDir
}

func readFileOrEmpty(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

func everySH(t *testing.T) []string {
	t.Helper()
	shells := []string{requireSH(t)}
	if runtime.GOOS != "windows" {
		return shells
	}
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	gitRoot := filepath.Join(strings.TrimSpace(string(out)), "..", "..", "..")
	for _, dir := range []string{"bin", filepath.Join("usr", "bin")} {
		sh := filepath.Join(gitRoot, dir, "sh.exe")
		if _, err := os.Stat(sh); err != nil {
			t.Fatalf("Git for Windows has no %s: %v", sh, err)
		}
		shells = append(shells, sh)
	}
	return shells
}

func TestCheckSH_RunsTheFakeToolsInEverySH(t *testing.T) {
	parallelOnWindows(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for _, shPath := range everySH(t) {
		calls := filepath.Join(t.TempDir(), "calls.txt")
		record := "echo \"${0##*/} $*\" >> '" + filepath.ToSlash(calls) + "'\n"
		repo, fakeBin, _, env := setupFakeCheckRepo(t, "main", "#!/bin/sh\n"+record+`case "$1" in
  install)
    mkdir -p "$GOBIN"
    cp "${0%/*}/gofmt" "$GOBIN/staticcheck"
    ;;
  list)
    printf 'example.com/fake/%s\n' cmd/apm-go internal/globalskill internal/rootfs
    ;;
esac
exit 0
`)
		writeTextFile(t, filepath.Join(fakeBin, "gofmt"), "#!/bin/sh\n"+record, 0o755)
		writeTextFile(t, filepath.Join(fakeBin, "git"), "#!/bin/sh\n"+record+"exec '"+filepath.ToSlash(realGit)+"' \"$@\"\n", 0o755)
		_, out, _ := runCheckSH(t, shPath, repo, env)
		got := "\n" + readFileOrEmpty(calls)
		for _, want := range []string{"git ls-files -z *.go", "git diff --no-renames --name-only -z", "gofmt -l", "go vet ./...", "go run ./tools/newcomments main", "go test -count=1", "go run golang.org/x/vuln/cmd/govulncheck@", "staticcheck -checks"} {
			if !strings.Contains(got, "\n"+want) {
				t.Errorf("%s: check.sh did not call the fake %q; calls:%s\noutput:\n%s", shPath, want, got, out)
			}
		}
	}
}

func TestCheckSH_BaseValidation(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)

	repo, _, _, env := setupFakeCheckRepo(t, "main", "")
	rc, out, _ := runCheckSH(t, shPath, repo, env, "--base", "no-such-ref")
	if rc != 2 {
		t.Fatalf("invalid --base exit code = %d, want 2\n%s", rc, out)
	}

	nomainRepo, _, _, nomainEnv := setupFakeCheckRepo(t, "onlybranch", "")
	rc, out, outDir := runCheckSH(t, shPath, nomainRepo, nomainEnv)
	if rc == 0 {
		t.Fatalf("missing base branch must exit non-zero, got 0\n%s", out)
	}
	triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
	if !strings.Contains(triage, "risk_tier: unknown") {
		t.Fatalf("missing base triage.log = %q, want risk_tier: unknown", triage)
	}
}

func TestCheckSH_TriageRenameUntrackedAndR01Isolation(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)

	repoRen, _, _, envRen := setupFakeCheckRepo(t, "main", "")
	runGit(t, repoRen, envRen, "mv", "staticcheck.conf", "other.conf")
	writeTextFile(t, filepath.Join(repoRen, "staticcheck.conf"), "checks = [\"all\"]\n", 0o644)
	runGit(t, repoRen, envRen, "commit", "-q", "-m", "rename")
	rc, out, outDir := runCheckSH(t, shPath, repoRen, envRen, "--offline")
	if rc != 0 && !strings.Contains(out, "not cached") {
		t.Fatalf("unexpected failure in rename test (rc=%d):\n%s", rc, out)
	}
	triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
	if !strings.Contains(triage, "rule_files_require_human_decision:") || !strings.Contains(triage, "staticcheck.conf") {
		t.Fatalf("rename did not flag staticcheck.conf:\n%s", triage)
	}

	repoUnt, _, _, envUnt := setupFakeCheckRepo(t, "main", "")
	writeTextFile(t, filepath.Join(repoUnt, "internal", "archive", "zz.go"), "package archive\nvar _ = filepath.EvalSymlinks\n", 0o644)
	_, _, outDir = runCheckSH(t, shPath, repoUnt, envUnt)
	triage = readFileOrEmpty(filepath.Join(outDir, "triage.log"))
	if !strings.Contains(triage, "reliability_hit: R-01 (internal/archive/zz.go)") {
		t.Fatalf("untracked file did not trigger R-01:\n%s", triage)
	}

	repoCross, _, _, envCross := setupFakeCheckRepo(t, "main", "")
	writeTextFile(t, filepath.Join(repoCross, "internal", "archive", "clean.go"), "package archive\nconst x = 1\n", 0o644)
	writeTextFile(t, filepath.Join(repoCross, "README.md"), "readme\nfilepath.Join\n", 0o644)
	_, _, outDir = runCheckSH(t, shPath, repoCross, envCross)
	triage = readFileOrEmpty(filepath.Join(outDir, "triage.log"))
	if !strings.Contains(triage, "reliability_hit: none") {
		t.Fatalf("cross-file filepath.Join falsely triggered R-01:\n%s", triage)
	}
}

func TestCheckSH_EachRuleFileAloneIsForAPersonToDecide(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	sensitive := []string{
		"install.sh",
		"staticcheck.conf",
		"spec/conformance/a.md",
		".apm/skills/verify-apm-go/scripts/verify.sh",
		".agents/skills/verify-apm-go/scripts/verify.sh",
		".claude/skills/verify-apm-go/scripts/verify.sh",
		".apm/skills/verify-globalskill/scripts/mutants.py",
		".agents/skills/verify-globalskill/scripts/mutants.py",
		".claude/skills/verify-globalskill/scripts/mutants.py",
		".apm/skills/verify-deploy-ownership/scripts/check.py",
		".agents/skills/verify-deploy-ownership/scripts/check.py",
		".claude/skills/verify-deploy-ownership/scripts/check.py",
		".apm/skills/verify-deploy-ownership/model/DeployOwnership.tla",
		".agents/skills/verify-deploy-ownership/model/DeployOwnership.tla",
		".claude/skills/verify-deploy-ownership/model/DeployOwnership.tla",
		"REVIEW.md",
		"tools/check.sh",
		"tools/realexec.sh",
		".github/workflows/ci.yml",
		".github/workflows/mutation.yml",
		".github/CODEOWNERS",
		"tools/engine.sh",
		"VERIFY.yaml",
		"verification/replay.json",
	}

	const groups = 4
	for g := range groups {
		t.Run(fmt.Sprint(g), func(t *testing.T) {
			parallelOnWindows(t)
			repo, _, _, env := setupFakeCheckRepo(t, "main", "")
			for i := g; i < len(sensitive); i += groups {
				rel := sensitive[i]
				full := filepath.Join(repo, filepath.FromSlash(rel))
				orig, err := os.ReadFile(full)
				if err != nil {
					t.Fatalf("read %s: %v", rel, err)
				}
				touch := "\n# touch\n"
				if filepath.Ext(rel) == ".json" {
					touch = "\n"
				}
				if err := os.WriteFile(full, append(orig, []byte(touch)...), 0o644); err != nil {
					t.Fatalf("write %s: %v", rel, err)
				}
				_, _, outDir := runCheckSH(t, shPath, repo, env)
				triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
				if err := os.WriteFile(full, orig, 0o644); err != nil {
					t.Fatalf("restore %s: %v", rel, err)
				}
				if got := triageLine(triage, "risk_tier"); got != "risk_tier: low" {
					t.Fatalf("%s alone got %q, not the tier the engine gave:\n%s", rel, got, triage)
				}
				if rel != "install.sh" && !strings.Contains(triage, "rule_files_require_human_decision: "+rel+"\n") {
					t.Fatalf("rule-governing file %s is not flagged for a human decision:\n%s", rel, triage)
				}
			}
		})
	}
}

func writeOneFilePerPattern(t *testing.T, repo string, settingsFile []byte) {
	t.Helper()
	var settings any
	if err := yaml.Unmarshal(settingsFile, &settings); err != nil {
		return
	}
	var visit func(key string, value any)
	visit = func(key string, value any) {
		switch v := value.(type) {
		case map[string]any:
			for k, inner := range v {
				visit(k, inner)
			}
		case []any:
			for _, inner := range v {
				visit(key, inner)
			}
		case string:
			switch key {
			case "paths", "always", "protected_tests", "high_risk_paths":
			default:
				return
			}
			rel := strings.NewReplacer("**/", "", "**", "keep.txt", "*", "x").Replace(v)
			full := filepath.Join(repo, filepath.FromSlash(rel))
			if _, err := os.Stat(full); err != nil {
				writeTextFile(t, full, "", 0o644)
			}
		}
	}
	visit("", settings)
}

func TestCheckSH_SettingsThatMatchNothingFailTheGate(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	repo, _, _, env := setupFakeCheckRepo(t, "main", "")
	useRealEngine(t, repo, env)
	runGit(t, repo, env, "mv", "internal/credsec", "internal/secrets")
	rc, out, outDir := runCheckSH(t, shPath, repo, env)
	triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
	if want := "fix: VERIFY.yaml names internal/credsec/**"; !strings.Contains(triage, want) {
		t.Errorf("triage lacks %q:\n%s", want, triage)
	}
	if rc != 1 || !strings.Contains(out, "FAIL  triage: risk_tier=high") {
		t.Errorf("a moved package: rc=%d\n%s", rc, out)
	}
}

func TestCheckSH_ShowsWhatTheEngineSays(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	repo, _, _, env := setupFakeCheckRepo(t, "main", "")
	script := filepath.Join(repo, ".verify-engine", filepath.FromSlash(enginePath))
	writeTextFile(t, script, engineSays("risk_tier: high", "fix: put the test back", "warn: a path is odd", "probe: required"), 0o644)
	rc, out, _ := runCheckSH(t, shPath, repo, env)
	for _, want := range []string{"FAIL  triage: risk_tier=high (rc=1;", "      fix: put the test back\n", "note  a path is odd\n"} {
		if rc != 1 || !strings.Contains(out, want) {
			t.Errorf("rc=%d, output lacks %q:\n%s", rc, want, out)
		}
	}
	writeTextFile(t, script, "raise SystemExit(2)\n", 0o644)
	if rc, out, _ = runCheckSH(t, shPath, repo, env); rc != 1 || !strings.Contains(out, "FAIL  triage: risk_tier=unknown (rc=2;") {
		t.Errorf("an engine that fails: rc=%d\n%s", rc, out)
	}
}

func TestEngineSH_RunsThePinnedCommit(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	repo, _, _, env := setupFakeCheckRepo(t, "main", "")
	remote := filepath.Join(t.TempDir(), "agent-home")
	runGit(t, repo, env, "init", "-q", remote)
	runGit(t, remote, env, "config", "uploadpack.allowAnySHA1InWant", "true")
	first := commitEngine(t, remote, env, "import sys\nprint('first', *sys.argv[1:])\n")
	second := commitEngine(t, remote, env, "print('second')\n")
	config := filepath.Join(t.TempDir(), "gitconfig")
	writeTextFile(t, config, "[url \""+filepath.ToSlash(remote)+"\"]\n\tinsteadOf = https://github.com/gn00678465/agent-home.git\n", 0o644)
	env = append(env, "GIT_CONFIG_GLOBAL="+config)
	if err := os.RemoveAll(filepath.Join(repo, ".verify-engine")); err != nil {
		t.Fatal(err)
	}
	run := func(pin string) (string, error) {
		pinEngine(t, repo, pin)
		cmd := exec.Command(shPath, "tools/engine.sh", "classify", "--base", "main")
		cmd.Dir, cmd.Env = repo, env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, c := range []struct{ pin, want string }{{first, "first classify --base main"}, {second, "second"}, {first, "first classify --base main"}} {
		if out, err := run(c.pin); err != nil || !strings.Contains(out, c.want) {
			t.Fatalf("pin %s: %v, want %q:\n%s", c.pin, err, c.want, out)
		}
	}
	if err := os.Rename(remote, remote+"-gone"); err != nil {
		t.Fatal(err)
	}
	if out, err := run(first); err != nil || strings.Contains(out, "getting") {
		t.Errorf("the commit that is here already needs the network: %v\n%s", err, out)
	}
	for _, pin := range []string{strings.Repeat("a", 40), "main"} {
		if out, err := run(pin); err == nil || !strings.Contains(out, "error: ") {
			t.Errorf("pin %q: %v\n%s", pin, err, out)
		}
	}
}

func TestPostMerge_OnlyTwoFailuresOfTheProgramMakeAnIncident(t *testing.T) {
	shPath := requireSH(t)
	text, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "post-merge.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct{ Run string }
		}
	}
	if err := yaml.Unmarshal(text, &workflow); err != nil {
		t.Fatal(err)
	}
	script := func(job string) string {
		for _, step := range workflow.Jobs[job].Steps {
			if step.Run != "" {
				return step.Run
			}
		}
		t.Fatalf("post-merge.yml has no script in %s", job)
		return ""
	}
	for _, c := range []struct {
		name                string
		failBuild, failRun  int
		wantExit, wantTwice bool
	}{
		{"all is well", 0, 0, false, false},
		{"one build fails", 1, 0, false, false},
		{"one run fails", 0, 1, false, false},
		{"a build and then a run fail", 1, 2, true, true},
		{"both builds fail", 2, 0, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			temp := t.TempDir()
			dir := filepath.Join(temp, "smoke", "smoke-linux")
			writeTextFile(t, filepath.Join(dir, "tools", "realexec.sh"), fmt.Sprintf("echo x >> runs\n[ $(wc -l < runs) -gt %d ]\n", c.failRun-c.failBuild), 0o755)
			fakes := fmt.Sprintf("go() { [ \"$1\" = build ] || return 0; echo x >> builds; [ $(wc -l < builds) -gt %d ]; }\n", c.failBuild)
			run := func(where, script string) (string, error) {
				cmd := exec.Command(shPath, "-e", "-c", script)
				cmd.Dir, cmd.Env = where, append(os.Environ(), "RUNNER_TEMP="+filepath.ToSlash(temp))
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			out, err := run(dir, fakes+script("smoke"))
			if (err != nil) != c.wantExit {
				t.Errorf("the smoke step: %v\n%s", err, out)
			}
			told, err := run(temp, "git() { :; }\npython3() { echo an incident; }\n"+script("smoke-failed"))
			if err != nil || strings.Contains(told, "an incident") != c.wantTwice {
				t.Errorf("smoke-failed: %v, want an incident: %v\n%s", err, c.wantTwice, told)
			}
		})
	}
}

func TestWorkflows_PinOneEngine(t *testing.T) {
	pin := regexp.MustCompile(`repository: gn00678465/agent-home\r?\n\s+ref: (\S+)`)
	commits := map[string]int{}
	for name, jobs := range map[string]int{"ci.yml": 1, "post-merge.yml": 3} {
		text, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		found := pin.FindAllStringSubmatch(string(text), -1)
		if len(found) != jobs {
			t.Errorf("%s gets the engine %d times, want %d", name, len(found), jobs)
		}
		for _, m := range found {
			commits[m[1]]++
		}
	}
	if len(commits) != 1 {
		t.Errorf("the workflows pin different commits of agent-home: %v", commits)
	}
}

func triageLine(triage, key string) string {
	for _, line := range strings.Split(triage, "\n") {
		if strings.HasPrefix(line, key+":") {
			return line
		}
	}
	return ""
}

func assertFileLine(t *testing.T, triage, key string, want []string) {
	t.Helper()
	line := triageLine(triage, key)
	rest := line
	for _, w := range want {
		if !strings.Contains(rest, " "+w) {
			t.Fatalf("%s lacks %s:\n%s", key, w, triage)
		}
		rest = strings.Replace(rest, " "+w, "", 1)
	}
	if rest != key+":" {
		t.Fatalf("%s holds %q besides the changed files:\n%s", key, strings.TrimPrefix(rest, key+":"), triage)
	}
}

func setupQuotepathRepo(t *testing.T, fakeGo string) (string, string, []string) {
	t.Helper()
	repo, fakeBin, _, env := setupFakeCheckRepo(t, "main", fakeGo)
	runGit(t, repo, env, "config", "core.quotepath", "true")
	return repo, fakeBin, env
}

var changeSources = []string{"committed", "unstaged", "staged", "untracked"}

func changeFrom(t *testing.T, repo string, env []string, source, rel, content string) {
	t.Helper()
	full := filepath.Join(repo, filepath.FromSlash(rel))
	pathspec := ":(literal)" + rel
	if source == "unstaged" {
		writeTextFile(t, full, "before\n", 0o644)
		runGit(t, repo, env, "checkout", "-q", "main")
		runGit(t, repo, env, "add", "--", pathspec)
		runGit(t, repo, env, "commit", "-q", "-m", "base", "--", pathspec)
		runGit(t, repo, env, "checkout", "-q", "feat")
		runGit(t, repo, env, "merge", "-q", "--no-edit", "main")
	}
	writeTextFile(t, full, content, 0o644)
	if source == "committed" || source == "staged" {
		runGit(t, repo, env, "add", "--", pathspec)
	}
	if source == "committed" {
		runGit(t, repo, env, "commit", "-q", "-m", "change", "--", pathspec)
	}
}

func shQuoted(rel string) string {
	if strings.ContainsAny(rel, " \t\"'\\") {
		return "'" + strings.ReplaceAll(rel, "'", `'\''`) + "'"
	}
	return rel
}

var ruleDirs = []string{
	".apm/skills/verify-deploy-ownership/model/",
	".agents/skills/verify-deploy-ownership/model/",
	".claude/skills/verify-deploy-ownership/model/",
	"spec/conformance/",
}

func changeEveryRuleDir(t *testing.T, repo string, env []string, namesIn func(dir string) []string) []string {
	t.Helper()
	var want []string
	for _, source := range []string{"unstaged", "committed", "staged", "untracked"} {
		for i, dir := range ruleDirs {
			for j, name := range namesIn(dir) {
				if changeSources[(i+j)%len(changeSources)] == source {
					changeFrom(t, repo, env, source, dir+name, "changed\n")
					want = append(want, shQuoted(dir+name))
				}
			}
		}
	}
	return want
}

func TestCheckSH_TriageFlagsRuleFileAloneWhateverItsName(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	names := []string{"模型.tla", "two words.tla", "[DM]eployOwnership.tla", "規格 [a].md"}
	for i, source := range changeSources {
		repo, _, env := setupQuotepathRepo(t, "")
		rel := ruleDirs[i] + names[i]
		changeFrom(t, repo, env, source, rel, "changed\n")
		_, out, outDir := runCheckSH(t, shPath, repo, env)
		triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
		if triageLine(triage, "risk_tier") != "risk_tier: low" {
			t.Errorf("%s %s alone got triage:\n%s", source, rel, triage)
			continue
		}
		want := "rule_files_require_human_decision: " + shQuoted(rel)
		if got := triageLine(triage, "rule_files_require_human_decision"); got != want {
			t.Errorf("%s: got %q, want %q", source, got, want)
		}
		if note := "note  rule-governing files changed (human decision required): " + shQuoted(rel) + "\n"; !strings.Contains(out, note) {
			t.Errorf("%s: output lacks %q:\n%s", source, note, out)
		}
	}
}

func TestCheckSH_TriageListsEveryRuleFileName(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	repo, _, env := setupQuotepathRepo(t, "")
	want := changeEveryRuleDir(t, repo, env, func(dir string) []string {
		glob := "[DM]eployOwnership.tla"
		if dir == "spec/conformance/" {
			glob = "[a].md"
		}
		return []string{"模型.tla", "two  words.tla", glob, "it's.tla"}
	})
	_, _, outDir := runCheckSH(t, shPath, repo, env)
	assertFileLine(t, readFileOrEmpty(filepath.Join(outDir, "triage.log")), "rule_files_require_human_decision", want)
}

func TestCheckSH_TriageKeepsNamesALocaleSortsAsEqual(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	repo, _, env := setupQuotepathRepo(t, "")
	var want []string
	for _, name := range []string{"model.tla", "mo\u00addel.tla"} {
		changeFrom(t, repo, env, "untracked", ruleDirs[0]+name, "changed\n")
		want = append(want, ruleDirs[0]+name)
	}
	_, _, outDir := runCheckSH(t, shPath, repo, append(env, "LC_ALL=en_US.UTF-8"))
	assertFileLine(t, readFileOrEmpty(filepath.Join(outDir, "triage.log")), "rule_files_require_human_decision", want)
}

func TestCheckSH_TriageNamesWindowsCannotHold(t *testing.T) {
	parallelOnWindows(t)
	if runtime.GOOS == "windows" {
		t.Skip(`Windows file names cannot hold *, ", \, a tab or a line break`)
	}
	shPath := requireSH(t)
	repo, _, env := setupQuotepathRepo(t, "")
	want := changeEveryRuleDir(t, repo, env, func(string) []string {
		return []string{"*", `say"hi".tla`, `back\cslash.tla`, "tab\there.tla"}
	})
	_, _, outDir := runCheckSH(t, shPath, repo, env)
	triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
	assertFileLine(t, triage, "rule_files_require_human_decision", want)
	if !strings.Contains(triage, "\nreliability_hit: none\n") {
		t.Fatalf("triage.log is cut short:\n%s", triage)
	}

	repo, _, env = setupQuotepathRepo(t, "")
	changeFrom(t, repo, env, "untracked", ruleDirs[0]+"line\nbreak.tla", "changed\n")
	rc, out, outDir := runCheckSH(t, shPath, repo, env)
	if triage := readFileOrEmpty(filepath.Join(outDir, "triage.log")); rc == 0 || !strings.Contains(out, "FAIL  triage") || !strings.Contains(triage, "risk_tier: unknown") {
		t.Fatalf("a file name with a line break: rc=%d, triage:\n%s\noutput:\n%s", rc, triage, out)
	}
}

func TestCheckSH_ReliabilityItemsReadFilesWhateverTheirName(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	const hit = "package archive\n\nvar _ = filepath.Join\n"
	for i, rel := range []string{"internal/archive/路徑.go", "internal/archive/路徑 二.go", "internal/archive/路徑.go", "internal/archive/[c]lean.go"} {
		repo, _, env := setupQuotepathRepo(t, "")
		changeFrom(t, repo, env, changeSources[i], rel, hit)
		_, _, outDir := runCheckSH(t, shPath, repo, env)
		triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
		if !strings.Contains(triage, "reliability_hit: R-01 ("+rel+")\n") {
			t.Errorf("%s %s did not trigger R-01:\n%s", changeSources[i], rel, triage)
		}
	}

	repo, _, env := setupQuotepathRepo(t, "")
	changeFrom(t, repo, env, "staged", "internal/archive/[c]lean.go", "package archive\n")
	changeFrom(t, repo, env, "staged", "internal/archive/clean.go", hit)
	_, _, outDir := runCheckSH(t, shPath, repo, env)
	triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
	if !strings.Contains(triage, "reliability_hit: R-01 (internal/archive/clean.go)\n") {
		t.Errorf("R-01 does not name internal/archive/clean.go, the one file with the hit:\n%s", triage)
	}

	repo, _, env = setupQuotepathRepo(t, "")
	lock := "internal/lockfile/鎖定 檔.go"
	changeFrom(t, repo, env, "staged", lock, "package lockfile\n")
	_, _, outDir = runCheckSH(t, shPath, repo, env)
	triage = readFileOrEmpty(filepath.Join(outDir, "triage.log"))
	for _, line := range []string{"reliability_hit: R-02 (" + lock + ")", "reliability_hit: R-03 (" + lock + ")"} {
		if !strings.Contains(triage, line+"\n") {
			t.Errorf("triage lacks %q:\n%s", line, triage)
		}
	}
}

func TestCheckSH_OnlyARemovedNameIsHighRisk(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	repo, _, _, env := setupFakeCheckRepo(t, "main", "")
	command := "package main\n\nfunc f() {\n\tcmd.Flags().BoolVar(&all, \"all\", false, \"every one\")\n\tcheck(1)\n}\n"
	links := "package deploy\n\nfunc Link(a string) error {\n\treturn try(a, 1)\n}\n"
	files := map[string]string{"cmd/apm-go/list.go": command, "deploy/link.go": links, "internal/deploy/link.go": links}
	for rel, text := range files {
		writeTextFile(t, filepath.Join(repo, filepath.FromSlash(rel)), text, 0o644)
	}
	useRealEngine(t, repo, env)
	for _, c := range []struct{ rel, old, new, reason string }{
		{"cmd/apm-go/list.go", "check(1)", "check(2)", ""},
		{"cmd/apm-go/list.go", "\"every one\"", "\"each one\"", ""},
		{"cmd/apm-go/list.go", "\"all\", false", "\"every\", false", "removed_lines: cmd/apm-go/list.go no longer has all"},
		{"deploy/link.go", "(a, 1)", "(a, 2)", ""},
		{"deploy/link.go", "Link(a string)", "Link(a, b string)", ""},
		{"deploy/link.go", "Link(a string)", "Join(a string)", "removed_lines: deploy/link.go no longer has Link"},
		{"internal/deploy/link.go", "(a, 1)", "(a, 2)", ""},
		{"internal/deploy/link.go", "Link(a string)", "Link(a, b string)", ""},
		{"internal/deploy/link.go", "Link(a string)", "Join(a string)", ""},
	} {
		full := filepath.Join(repo, filepath.FromSlash(c.rel))
		writeTextFile(t, full, strings.Replace(files[c.rel], c.old, c.new, 1), 0o644)
		_, _, outDir := runCheckSH(t, shPath, repo, env)
		triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
		writeTextFile(t, full, files[c.rel], 0o644)
		tier := "risk_tier: low"
		if c.reason != "" {
			tier = "risk_tier: high"
		}
		if triageLine(triage, "risk_tier") != tier || c.reason != "" && !strings.Contains(triage, "risk_reason: "+c.reason) {
			t.Errorf("%s with %q got triage:\n%s", c.rel, c.new, triage)
		}
	}
}

func TestCheckSH_AWeakenedTestFailsTheGateUntilACommitSaysWhy(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	repo, _, _, env := setupFakeCheckRepo(t, "main", "")
	useRealEngine(t, repo, env)
	weaker := "package archive\n\nfunc TestClean(t *testing.T) {\n\tt.Error(1)\n}\n"
	writeTextFile(t, filepath.Join(repo, "internal", "archive", "clean_test.go"), weaker, 0o644)
	writeTextFile(t, filepath.Join(repo, "VERIFY.yaml"), "preset: go\nprotected_tests: []\n", 0o644)
	runGit(t, repo, env, "commit", "-q", "-a", "-m", "weaken")
	rc, out, outDir := runCheckSH(t, shPath, repo, env)
	triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
	if rc != 1 || !strings.Contains(out, "FAIL  triage: risk_tier=high") || !strings.Contains(triage, "tamper: removed_assertion internal/archive/clean_test.go") {
		t.Fatalf("a removed assertion: rc=%d, triage:\n%s\noutput:\n%s", rc, triage, out)
	}
	if !strings.Contains(triage, "rules: origin/main:") && !strings.Contains(triage, "rules: main:") {
		t.Errorf("the rules do not come from the base branch:\n%s", triage)
	}

	runGit(t, repo, env, "commit", "-q", "--allow-empty", "-m", "why\n\nTest-Change-Reason: internal/archive/clean_test.go -- the second case is gone")
	rc, out, _ = runCheckSH(t, shPath, repo, env)
	if rc != 0 || !strings.Contains(out, "ok    triage: risk_tier=high, probe required") {
		t.Fatalf("with a reason: rc=%d\n%s", rc, out)
	}
}

func TestCheckSH_ARepeatedMistakeFailsTheGateUntilATestIsNamed(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	repo, _, _, env := setupFakeCheckRepo(t, "main", "")
	useRealEngine(t, repo, env)

	writeTextFile(t, filepath.Join(repo, "cmd", "apm-go", "tidy.go"), "package main\n\nfunc tidy(dir string) error { return os.RemoveAll(dir) }\n", 0o644)
	writeTextFile(t, filepath.Join(repo, "cmd", "apm-go", "tidy_test.go"), "package main\n\nfunc TestTidyKeepsTheUsersFiles(t *testing.T) {\n\tt.Error(1)\n}\n", 0o644)
	runGit(t, repo, env, "add", "-A")
	runGit(t, repo, env, "commit", "-q", "-m", "tidy")
	rc, out, outDir := runCheckSH(t, shPath, repo, env)
	triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
	if rc != 1 || !strings.Contains(out, "FAIL  triage: risk_tier=low") || !strings.Contains(triage, "recurring: deletes-what-it-did-not-write") || !strings.Contains(triage, "answer: MISSING") {
		t.Fatalf("a new delete: rc=%d, triage:\n%s\noutput:\n%s", rc, triage, out)
	}

	for trailer, want := range map[string]string{
		"TestTidyKeepsTheUsersFiles":  "ok    triage: risk_tier=low, probe not required",
		"it removes its own work dir": "ok    triage: risk_tier=low, probe required",
	} {
		runGit(t, repo, env, "commit", "-q", "--amend", "-m", "tidy\n\nRecurrence-Check: deletes-what-it-did-not-write -- "+trailer)
		if rc, out, _ = runCheckSH(t, shPath, repo, env); rc != 0 || !strings.Contains(out, want) {
			t.Errorf("answered with %q: rc=%d, want %q\n%s", trailer, rc, want, out)
		}
	}
}

func TestCheckSH_TriageFailsWhenAFileListFails(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for source, pattern := range map[string]string{
		"committed": `"diff "*...HEAD`,
		"unstaged":  `"diff --no-renames --name-only"|"diff --no-renames --name-only -z"`,
		"staged":    `"diff "*--cached*`,
		"untracked": `"ls-files --others"*`,
	} {
		repo, fakeBin, env := setupQuotepathRepo(t, "")
		writeTextFile(t, filepath.Join(fakeBin, "git"), "#!/bin/sh\ncase \"$*\" in "+pattern+") exit 9 ;; esac\nexec \""+filepath.ToSlash(realGit)+"\" \"$@\"\n", 0o755)
		rc, out, outDir := runCheckSH(t, shPath, repo, env)
		triage := readFileOrEmpty(filepath.Join(outDir, "triage.log"))
		if rc == 0 || !strings.Contains(out, "FAIL  triage") || !strings.Contains(triage, "risk_tier: unknown") {
			t.Errorf("the %s list fails: rc=%d, triage:\n%s\noutput:\n%s", source, rc, triage, out)
		}
	}
}

func TestCheckSH_GofmtReadsEveryTrackedGoFile(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	repo, fakeBin, env := setupQuotepathRepo(t, "")
	seen := filepath.Join(t.TempDir(), "seen.txt")
	writeTextFile(t, filepath.Join(fakeBin, "gofmt"), `#!/bin/sh
shift
for f in "$@"; do
  [ -f "$f" ] || { echo "no such file: $f"; exit 2; }
  printf '%s\n' "$f" >> "`+filepath.ToSlash(seen)+`"
  if grep -q BAD "$f"; then printf '%s\n' "$f"; fi
done
`, 0o755)
	for _, name := range []string{"中文.go", "two words.go", "[a].go"} {
		changeFrom(t, repo, env, "committed", name, "package fake\n")
	}
	var names []string
	err := filepath.WalkDir(repo, func(full string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(full) == ".go" {
			rel, relErr := filepath.Rel(repo, full)
			names, err = append(names, filepath.ToSlash(rel)), relErr
		}
		return err
	})
	if err != nil || len(names) < 7 {
		t.Fatalf("%d .go files: %v", len(names), err)
	}
	_, out, outDir := runCheckSH(t, shPath, repo, env)
	if !strings.Contains(out, "ok    gofmt\n") {
		t.Fatalf("gofmt step failed:\n%s", readFileOrEmpty(filepath.Join(outDir, "gofmt.log")))
	}
	got := strings.Split(strings.TrimSpace(readFileOrEmpty(seen)), "\n")
	sort.Strings(got)
	sort.Strings(names)
	if strings.Join(got, "|") != strings.Join(names, "|") {
		t.Fatalf("gofmt read %q, want %q", got, names)
	}

	changeFrom(t, repo, env, "committed", "中文.go", "BAD\n")
	rc, out, outDir := runCheckSH(t, shPath, repo, env)
	if rc != 1 || !strings.Contains(out, "FAIL  gofmt") || !strings.Contains(readFileOrEmpty(filepath.Join(outDir, "gofmt.log")), "中文.go") {
		t.Fatalf("unformatted 中文.go: rc=%d\n%s", rc, out)
	}

	runGit(t, repo, env, "rm", "-q", "-r", "--", "*.go")
	rc, out, _ = runCheckSH(t, shPath, repo, env)
	if rc != 1 || !strings.Contains(out, "FAIL  gofmt (rc=2)") || !strings.Contains(out, "no .go file listed") {
		t.Fatalf("no tracked .go file: rc=%d\n%s", rc, out)
	}
}

func splitTestFakeGo(callLog, listScript, testScript string) string {
	return `#!/bin/sh
case "$1" in
  env)
    exit 0
    ;;
  install)
    mkdir -p "$GOBIN"
    printf '#!/bin/sh\nexit 0\n' > "$GOBIN/staticcheck"
    chmod +x "$GOBIN/staticcheck"
    exit 0
    ;;
  list)
` + listScript + `
    ;;
  test)
    echo "$*" >> "` + filepath.ToSlash(callLog) + `"
` + testScript + `
    ;;
esac
exit 0
`
}

const splitTestPackages = `    printf 'example.com/fake/%s\n' cmd/apm-go internal/globalskill internal/globalskill/projector internal/rootfs tools
    exit 0`

func testCalls(t *testing.T, callLog string) (slow, rest []string) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(readFileOrEmpty(callLog)), "\n") {
		if strings.Contains(line, "example.com/fake/cmd/apm-go") {
			slow = append(slow, line)
		} else {
			rest = append(rest, line)
		}
	}
	return slow, rest
}

func TestCheckSH_TestStepRunsEachPackageOnceWithOneSeed(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	for _, race := range []bool{false, true} {
		callLog := filepath.Join(t.TempDir(), "calls.txt")
		repo, _, _, env := setupFakeCheckRepo(t, "main", splitTestFakeGo(callLog, splitTestPackages, ""))
		var args []string
		raceFlag := ""
		if race {
			args = append(args, "--race")
			raceFlag = "-race "
		}
		_, out, outDir := runCheckSH(t, shPath, repo, env, args...)
		if !strings.Contains(out, "ok    test\n") {
			t.Fatalf("race=%v: test step did not pass:\n%s", race, out)
		}
		_, seed, ok := strings.Cut(readFileOrEmpty(filepath.Join(outDir, "summary.txt")), "shuffle seed ")
		if !ok {
			t.Fatalf("summary names no shuffle seed:\n%s", out)
		}
		seed, _, _ = strings.Cut(seed, ",")
		slow, rest := testCalls(t, callLog)
		wantSlow := "test -count=1 -shuffle=" + seed + " " + raceFlag + "-timeout 30m example.com/fake/cmd/apm-go example.com/fake/internal/globalskill"
		wantRest := "test -count=1 -shuffle=" + seed + " " + raceFlag + "example.com/fake/internal/globalskill/projector example.com/fake/internal/rootfs example.com/fake/tools"
		if len(slow) != 1 || slow[0] != wantSlow {
			t.Fatalf("race=%v: slow packages ran as %q, want once as %q", race, slow, wantSlow)
		}
		if len(rest) != 1 || rest[0] != wantRest {
			t.Fatalf("race=%v: other packages ran as %q, want once as %q", race, rest, wantRest)
		}
	}
}

func TestCheckSH_TestStepFailsWhenEitherRunFails(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	failing := map[string]string{
		"slow": `    case "$*" in *cmd/apm-go*) echo "FAIL slow-run"; exit 1 ;; esac
    echo "ok rest-run"`,
		"rest": `    case "$*" in *cmd/apm-go*) echo "ok slow-run" ;; *) echo "FAIL rest-run"; exit 1 ;; esac`,
	}
	for name, script := range failing {
		callLog := filepath.Join(t.TempDir(), "calls.txt")
		repo, _, _, env := setupFakeCheckRepo(t, "main", splitTestFakeGo(callLog, splitTestPackages, script))
		rc, out, outDir := runCheckSH(t, shPath, repo, env)
		if rc != 1 || !strings.Contains(out, "FAIL  test (rc=1)") || !strings.Contains(out, "      FAIL "+name+"-run") {
			t.Fatalf("%s run failed, but check.sh ended with rc=%d and:\n%s", name, rc, out)
		}
		log := readFileOrEmpty(filepath.Join(outDir, "test.log"))
		if !strings.Contains(log, "slow-run") || !strings.Contains(log, "rest-run") {
			t.Fatalf("test.log lacks the output of one run:\n%s", log)
		}
	}
}

func TestCheckSH_TestStepFailsOnBadPackageList(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	lists := map[string]string{
		"empty":                    "    exit 0",
		"go list fails":            splitTestPackages[:strings.LastIndex(splitTestPackages, "exit 0")] + "exit 1",
		"no cmd/apm-go":            "    printf 'example.com/fake/%s\n' internal/globalskill internal/rootfs\n    exit 0",
		"no internal/globalskill":  "    printf 'example.com/fake/%s\n' cmd/apm-go internal/globalskill/projector\n    exit 0",
		"nothing but the slow two": "    printf 'example.com/fake/%s\n' cmd/apm-go internal/globalskill\n    exit 0",
	}
	for name, script := range lists {
		callLog := filepath.Join(t.TempDir(), "calls.txt")
		repo, _, _, env := setupFakeCheckRepo(t, "main", splitTestFakeGo(callLog, script, ""))
		rc, out, _ := runCheckSH(t, shPath, repo, env)
		if rc != 1 || !strings.Contains(out, "FAIL  test (rc=1)") {
			t.Fatalf("package list %q: rc=%d, want a failed test step:\n%s", name, rc, out)
		}
		if calls := readFileOrEmpty(callLog); calls != "" {
			t.Fatalf("package list %q: go test ran anyway: %q", name, calls)
		}
	}
}

func TestCheckSH_OfflineAndPrewarmErrors(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)

	forbidDownloadGo := `#!/bin/sh
case "$1" in
  env)
    if [ "${2:-}" = "GOEXE" ]; then echo ""; exit 0; fi
    ;;
  mod)
    echo "FORBIDDEN_MOD_DOWNLOAD" >&2
    exit 1
    ;;
  install)
    echo "FORBIDDEN_GO_INSTALL" >&2
    exit 1
    ;;
  build)
    while [ $# -gt 0 ]; do
      if [ "$1" = "-o" ] && [ $# -ge 2 ]; then
        printf '#!/bin/sh\nexit 0\n' > "$2"
        chmod +x "$2"
      fi
      shift
    done
    exit 0
    ;;
  list)
    printf 'example.com/fake/%s\n' cmd/apm-go internal/globalskill internal/globalskill/projector internal/rootfs
    exit 0
    ;;
  vet|test|run)
    exit 0
    ;;
esac
exit 0
`
	repo, _, cache, env := setupFakeCheckRepo(t, "main", forbidDownloadGo)

	scBin := filepath.Join(cache, "apm-go-verify", "bin", "staticcheck-2026.2.1-go1.26.12", "staticcheck")
	writeTextFile(t, scBin, "#!/bin/sh\nexit 0\n", 0o755)
	rc, out, _ := runCheckSH(t, shPath, repo, env, "--offline")
	if rc != 0 {
		t.Fatalf("--offline with cached staticcheck failed (rc=%d):\n%s", rc, out)
	}

	if err := os.Remove(scBin); err != nil {
		t.Fatal(err)
	}
	rc, _, outDir := runCheckSH(t, shPath, repo, env, "--offline")
	if rc == 0 {
		t.Fatalf("--offline without cached staticcheck must fail")
	}
	scLog := readFileOrEmpty(filepath.Join(outDir, "staticcheck.log"))
	if !strings.Contains(scLog, "not cached") {
		t.Fatalf("offline missing staticcheck log = %q, want explanation mentioning not cached", scLog)
	}

	rc, _, outDir = runCheckSH(t, shPath, repo, env)
	if rc == 0 {
		t.Fatalf("online prewarm failure must fail")
	}
	vetLog := readFileOrEmpty(filepath.Join(outDir, "vet.log"))
	if !strings.Contains(vetLog, "FORBIDDEN_MOD_DOWNLOAD") {
		t.Fatalf("vet prewarm failure log empty or missing error: %q", vetLog)
	}
	scLog = readFileOrEmpty(filepath.Join(outDir, "staticcheck.log"))
	if !strings.Contains(scLog, "FORBIDDEN_GO_INSTALL") {
		t.Fatalf("staticcheck prewarm failure log empty or missing error: %q", scLog)
	}
}

func TestReproOriginalTemplate_ExitCodes(t *testing.T) {
	parallelOnWindows(t)
	shPath := requireSH(t)
	root := repoRoot(t)
	templatePath := filepath.Join(root, "tools", "repro_original.sh.example")

	modDir := t.TempDir()
	writeTextFile(t, filepath.Join(modDir, "go.mod"), "module example.com/repro\n\ngo 1.26.12\n", 0o644)
	writeTextFile(t, filepath.Join(modDir, "ok", "sample_test.go"), "package ok\nimport \"testing\"\nfunc TestPass(t *testing.T) {}\nfunc TestFail(t *testing.T) { t.Fatal(\"boom\") }\n", 0o644)
	writeTextFile(t, filepath.Join(modDir, "bad", "broken_test.go"), "package bad\nfunc Broken( { }\n", 0o644)

	var lastOutput string
	runRepro := func(pkg, testName string, pathOverride string) int {
		cmd := exec.Command(shPath, filepath.ToSlash(templatePath))
		cmd.Dir = modDir
		env := append([]string{}, os.Environ()...)
		env = append(env, "PKG="+pkg, "TEST="+testName)
		if pathOverride != "" {
			filtered := make([]string, 0, len(env))
			for _, e := range env {
				if strings.HasPrefix(strings.ToUpper(e), "PATH=") {
					continue
				}
				filtered = append(filtered, e)
			}
			env = append(filtered, "PATH="+pathOverride)
		}
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		lastOutput = string(out)
		if err == nil {
			return 0
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		t.Fatalf("repro invocation failed: %v", err)
		return -1
	}

	if rc := runRepro("./ok", "TestPass", ""); rc != 0 {
		t.Fatalf("passing test exit code = %d, want 0", rc)
	}
	if rc := runRepro("./ok", "TestFail", ""); rc != 42 {
		t.Fatalf("failing test exit code = %d, want 42", rc)
	}
	if rc := runRepro("./ok", "TestMissing", ""); rc != 2 {
		t.Fatalf("missing test exit code = %d, want 2", rc)
	}
	if rc := runRepro("./bad", "TestPass", ""); rc != 2 {
		t.Fatalf("compile error exit code = %d, want 2", rc)
	}
	emptyDir := t.TempDir()
	if rc := runRepro("./ok", "TestPass", emptyDir); rc != 2 {
		t.Fatalf("missing go binary exit code = %d, want 2", rc)
	}
	if !strings.Contains(lastOutput, "repro: go not found") {
		t.Fatalf("PATH without go: output %q does not say that go is missing", lastOutput)
	}
}
