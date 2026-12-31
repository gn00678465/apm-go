package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/yamlcore"
)

const oldLocksDir = "testdata/oldlocks"

var oldLockProducers = []string{
	"apm-go-v0.3.0", "apm-go-v0.4.0", "apm-go-v0.4.1", "apm-go-v0.4.2", "apm-go-v0.4.3", "apm-go-v0.4.4", "oracle-0.33.0",
}

var oldLockDeployed = map[string][]string{
	"acme/tools": {
		".agents/skills/lint/SKILL.md", ".agents/skills/lint/references/rules.md",
		".claude/agents/reviewer.md", ".claude/commands/ship.md", ".claude/rules/style.md",
		".claude/skills/lint/SKILL.md", ".claude/skills/lint/references/rules.md",
		".github/agents/reviewer.agent.md", ".github/hooks/tools-notify.json",
		".github/instructions/style.instructions.md", ".github/prompts/ship.prompt.md",
	},
	"acme/mono/skills/alpha": {".agents/skills/alpha/SKILL.md", ".claude/skills/alpha/SKILL.md"},
	"_local/house": {
		".agents/skills/greet/SKILL.md", ".claude/agents/host.md",
		".claude/skills/greet/SKILL.md", ".github/agents/host.agent.md",
	},
	".": {".claude/agents/own.md", ".github/agents/own.agent.md"},
}

var oldLockFormerPaths = map[string]string{".github/hooks/notify.json": "acme/tools"}

var oldLockUserFiles = []string{".claude/agents/mine.md", ".github/agents/mine.agent.md"}

var oldLockMCPConfigs = map[string]string{
	".mcp.json":               "{\n  \"mcpServers\": {\n    \"demo\": {\n      \"type\": \"stdio\",\n      \"command\": \"demo-server\",\n      \"args\": []\n    }\n  }\n}\n",
	".github/mcp-config.json": "{\n  \"mcpServers\": {\n    \"demo\": {\n      \"command\": \"demo-server\",\n      \"type\": \"local\"\n    }\n  }\n}",
}

var oldLockKeptConfigs = []string{".claude/settings.json", ".github/mcp.json", ".gitignore"}

type frozenRefusal struct {
	reason  string
	fetched bool
}

var oldLockFrozenOnCleanClone = map[string]frozenRefusal{
	"apm-go-v0.3.0": {"content-integrity violation: .mcp.json expected sha256:6cb265ae08c667e196180a9b0a59884c42aae7deeef6941a92010d4569936d95, observed <missing>", false},
	"apm-go-v0.4.0": {"content-integrity violation: .claude/commands/ship.md expected <not in lockfile>", true},
	"apm-go-v0.4.1": {"content-integrity violation: .github/hooks/tools-notify.json expected <not in lockfile>", true},
	"apm-go-v0.4.2": {"content-integrity violation: .github/hooks/tools-notify.json expected sha256:78922a784ee78e9e50587e93628cd3b9d4dfbe49087adc4514e6781cea38cbb9, observed sha256:d8ced3d6d8663b11ef8f3f6c27cf7ee2c25dec21be12c94bf498bccc209a90cc", true},
	"apm-go-v0.4.3": {"content-integrity violation: .github/hooks/tools-notify.json expected sha256:78922a784ee78e9e50587e93628cd3b9d4dfbe49087adc4514e6781cea38cbb9, observed sha256:d8ced3d6d8663b11ef8f3f6c27cf7ee2c25dec21be12c94bf498bccc209a90cc", true},
	"apm-go-v0.4.4": {"content-integrity violation: .github/hooks/tools-notify.json expected sha256:78922a784ee78e9e50587e93628cd3b9d4dfbe49087adc4514e6781cea38cbb9, observed sha256:d8ced3d6d8663b11ef8f3f6c27cf7ee2c25dec21be12c94bf498bccc209a90cc", true},
}

var (
	movedLegacyLocal = knownIssue{id: "v0.3.0 lock of a moved project", got: "left behind: " + strings.Join(oldLockDeployed["_local/house"], "\nleft behind: ") + "\n" + legacyLockState + `
left behind: apm_modules/_local/house-69a568e5/
left behind: apm_modules/_local/house-69a568e5/.apm/
left behind: apm_modules/_local/house-69a568e5/.apm/agents/
left behind: apm_modules/_local/house-69a568e5/.apm/agents/host.agent.md
left behind: apm_modules/_local/house-69a568e5/.apm/skills/
left behind: apm_modules/_local/house-69a568e5/.apm/skills/greet/
left behind: apm_modules/_local/house-69a568e5/.apm/skills/greet/SKILL.md
left behind: apm_modules/_local/house-69a568e5/apm.yml`}
	clonedLegacy = knownIssue{id: "v0.3.0 lock of a cloned project", got: legacyLockState}
)

const legacyLockState = `lock: _local/house-69a568e5 acme/mono/skills/alpha acme/tools
lock file: .agents/skills/greet/SKILL.md
lock file: .claude/agents/host.md
lock file: .claude/skills/greet/SKILL.md
lock file: .github/agents/host.agent.md`

type oldLockState struct {
	LockSHA string            `json:"lock_sha256"`
	Files   map[string]string `json:"files"`
}

type oldLockFixture struct {
	upstreams map[string]map[string]string
	tags      map[string][]string
	project   map[string]string
	states    map[string]oldLockState
	locks     map[string]string
	contents  map[string]string
}

func loadOldLockFixture(t *testing.T) oldLockFixture {
	t.Helper()
	var raw struct {
		Upstreams map[string]struct {
			Tags  []string          `json:"tags"`
			Files map[string]string `json:"files"`
		} `json:"upstreams"`
		Project map[string]string `json:"project"`
	}
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(oldLocksDir, "fixture.json"))), &raw); err != nil {
		t.Fatal(err)
	}
	fx := oldLockFixture{upstreams: map[string]map[string]string{}, tags: map[string][]string{}, project: raw.Project,
		states: map[string]oldLockState{}, locks: map[string]string{}, contents: map[string]string{}}
	for name, up := range raw.Upstreams {
		fx.upstreams[name], fx.tags[name] = up.Files, up.Tags
	}
	for _, p := range oldLockProducers {
		var st oldLockState
		if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(oldLocksDir, p, "state.json"))), &st); err != nil {
			t.Fatal(err)
		}
		fx.states[p] = st
		fx.locks[p] = readTestFile(t, filepath.Join(oldLocksDir, p, "apm.lock.yaml"))
		if sum := fmt.Sprintf("%x", sha256.Sum256([]byte(fx.locks[p]))); sum != st.LockSHA {
			t.Fatalf("the lock of %s has the SHA-256 %s, state.json records %s", p, sum, st.LockSHA)
		}
	}
	for _, files := range oldLockDeployed {
		for _, f := range files {
			content, ok := fx.states["oracle-0.33.0"].Files[f]
			if !ok {
				t.Fatalf("Oracle 0.33.0 did not deploy %s", f)
			}
			fx.contents[f] = strings.ReplaceAll(content, "\r\n", "\n")
		}
	}
	return fx
}

func fixtureGit(dir string, args ...string) (string, error) {
	return runFixtureGit(dir, gitops.ApplySecureGitEnv, args...)
}

func fixtureClone(dir, url, into string, options ...string) error {
	args := append(append([]string{"clone", "-q"}, options...), url, into)
	_, err := runFixtureGit(dir, func(cmd *exec.Cmd) { gitops.ApplyCloneEnv(cmd, url) }, args...)
	return err
}

func runFixtureGit(dir string, harden func(*exec.Cmd), args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "maintenance.auto=false"}, args...)...)
	cmd.Dir = dir
	harden(cmd)
	restrictions := cmd.Env[len(os.Environ()):]
	cmd.Env = append(isolatedEnv(dir, restrictions...),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com", "GIT_AUTHOR_DATE=2026-01-02T03:04:05Z",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com", "GIT_COMMITTER_DATE=2026-01-02T03:04:05Z")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func (fx oldLockFixture) makeRemotes(t *testing.T, root string) {
	t.Helper()
	for name, files := range fx.upstreams {
		dir := filepath.Join(root, filepath.FromSlash(name))
		for rel, content := range files {
			writeTestFile(t, filepath.Join(dir, filepath.FromSlash(rel)), content)
		}
		steps := [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}}
		for _, tag := range fx.tags[name] {
			steps = append(steps, []string{"tag", tag})
		}
		for _, args := range steps {
			if _, err := fixtureGit(dir, args...); err != nil {
				t.Fatal(err)
			}
		}
		head, err := fixtureGit(dir, "rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		if lock := fx.locks["oracle-0.33.0"]; !strings.Contains(lock, "resolved_commit: "+head+"\n") {
			t.Fatalf("%s is at %s, which the recorded locks do not pin", name, head)
		}
	}
	for checkout, config := range map[string][]string{"checkout": nil, "checkout-autocrlf-false": {"-c", "core.autocrlf=false"}} {
		if err := fixtureClone(root, "acme/tools", checkout, append([]string{"--branch", "v1.0.0"}, config...)...); err != nil {
			t.Fatal(err)
		}
	}
}

func oldLockCheckout(producer string) string {
	if producer == "apm-go-v0.3.0" || producer == "apm-go-v0.4.0" {
		return "checkout"
	}
	return "checkout-autocrlf-false"
}

func writeAll(root string, files map[string]string, keep func(rel string) bool) error {
	for rel, content := range files {
		if keep != nil && !keep(rel) {
			continue
		}
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

const recordedLegacyHouse = "_local/house-69a568e5"

func legacyHouseKey(project string) string {
	sum := sha256.Sum256([]byte(filepath.Join(project, "packages", "house")))
	return fmt.Sprintf("_local/house-%x", sum[:4])
}

func isModuleFile(rel string) bool { return strings.HasPrefix(rel, "apm_modules/") }

func (fx oldLockFixture) prepare(project, remotes, producer, kind string) error {
	if err := os.CopyFS(filepath.Join(project, "acme"), os.DirFS(filepath.Join(remotes, "acme"))); err != nil {
		return err
	}
	if err := writeAll(project, fx.project, nil); err != nil {
		return err
	}
	lock, state := fx.locks[producer], maps.Clone(fx.states[producer].Files)
	if kind == "in place" || kind == "no apm_modules" {
		house := legacyHouseKey(project)
		lock = strings.ReplaceAll(lock, recordedLegacyHouse, house)
		for rel, content := range fx.states[producer].Files {
			if moved := strings.Replace(rel, recordedLegacyHouse, house, 1); moved != rel {
				delete(state, rel)
				state[moved] = content
			}
		}
	}
	if err := os.WriteFile(filepath.Join(project, "apm.lock.yaml"), []byte(lock), 0o644); err != nil {
		return err
	}
	switch kind {
	case "in place", "moved":
		if err := writeAll(project, state, nil); err != nil {
			return err
		}
		if producer == "oracle-0.33.0" {
			return nil
		}
		checkout := filepath.Join(project, "apm_modules", "acme", "tools")
		if err := os.RemoveAll(checkout); err != nil {
			return err
		}
		return os.CopyFS(checkout, os.DirFS(filepath.Join(remotes, oldLockCheckout(producer))))
	case "no apm_modules":
		return writeAll(project, state, func(rel string) bool { return !isModuleFile(rel) })
	}
	return nil
}

func readTree(base string, roots ...string) (map[string]string, error) {
	tree := map[string]string{}
	for _, root := range roots {
		root = filepath.Join(base, filepath.FromSlash(root))
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if path == root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(base, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				tree[rel+"/"] = ""
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			data, err := os.ReadFile(path)
			tree[rel] = string(data)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return tree, nil
}

func oldLockTree(project string) (map[string]string, error) {
	tree, err := readTree(project, ".claude", ".github", ".agents", ".mcp.json", ".gitignore")
	maps.DeleteFunc(tree, func(rel, _ string) bool { return strings.HasSuffix(rel, "/") })
	return tree, err
}

func diffTrees(got, want map[string]string) string {
	var lines []string
	for _, rel := range slices.Sorted(maps.Keys(got)) {
		if w, ok := want[rel]; !ok {
			lines = append(lines, "left behind: "+rel)
		} else if got[rel] != w {
			lines = append(lines, fmt.Sprintf("changed: %s\n  got  %q\n  want %q", rel, got[rel], w))
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(want)) {
		if _, ok := got[rel]; !ok {
			lines = append(lines, "missing: "+rel)
		}
	}
	return strings.Join(lines, "\n")
}

func changedLeftovers(got, want, was map[string]string) string {
	var lines []string
	for _, rel := range slices.Sorted(maps.Keys(got)) {
		if _, wanted := want[rel]; !wanted && got[rel] != was[rel] {
			lines = append(lines, fmt.Sprintf("left behind with other content: %s\n  got  %q\n  want %q", rel, got[rel], was[rel]))
		}
	}
	return strings.Join(lines, "\n")
}

func withoutPaths(tree map[string]string, paths []string) map[string]string {
	out := maps.Clone(tree)
	for _, p := range paths {
		delete(out, p)
	}
	return out
}

func oldLockOwner(rel string) string {
	if owner, ok := oldLockFormerPaths[rel]; ok {
		return owner
	}
	for owner, files := range oldLockDeployed {
		if slices.Contains(files, rel) {
			return owner
		}
	}
	return ""
}

type oldLockOp struct {
	name    string
	args    []string
	dropped string
	entry   string
}

var oldLockOps = []oldLockOp{
	{name: "install", args: []string{"install"}},
	{name: "update", args: []string{"update"}},
	{name: "frozen install", args: []string{"install", "--frozen"}},
	{name: "install without a git package", args: []string{"install"}, dropped: "acme/tools", entry: "    - acme/tools#v1.0.0\n"},
	{name: "install without a local package", args: []string{"install"}, dropped: "_local/house", entry: "    - ./packages/house\n"},
	{name: "uninstall a git package", args: []string{"uninstall", "acme/tools"}, dropped: "acme/tools", entry: "    - acme/tools#v1.0.0\n"},
	{name: "uninstall a subdirectory package", args: []string{"uninstall", "acme/mono/skills/alpha"}, dropped: "acme/mono/skills/alpha", entry: "    - acme/mono/skills/alpha\n"},
	{name: "uninstall a local package", args: []string{"uninstall", "./packages/house"}, dropped: "_local/house", entry: "    - ./packages/house\n"},
}

type oldLockRun struct {
	producer, kind string
	op             oldLockOp
	project, home  string
	before, after  map[string]string
	lockBefore     string
	lock, manifest string
	modulesBefore  map[string]string
	modules        map[string]string
	result, frozen childResult
	err            error
}

func (r *oldLockRun) execute(fx oldLockFixture, remotes string) {
	if r.err = os.MkdirAll(r.home, 0o755); r.err != nil {
		return
	}
	if r.err = fx.prepare(r.project, remotes, r.producer, r.kind); r.err != nil {
		return
	}
	manifestPath := filepath.Join(r.project, "apm.yml")
	lockPath := filepath.Join(r.project, "apm.lock.yaml")
	data, err := os.ReadFile(lockPath)
	if err != nil {
		r.err = err
		return
	}
	r.lockBefore = string(data)
	if r.op.entry != "" && r.op.args[0] == "install" {
		edited := strings.Replace(fx.project["apm.yml"], r.op.entry, "", 1)
		if r.err = os.WriteFile(manifestPath, []byte(edited), 0o644); r.err != nil {
			return
		}
	}
	if r.before, r.err = oldLockTree(r.project); r.err != nil {
		return
	}
	if r.modulesBefore, r.err = readTree(r.project, "apm_modules"); r.err != nil {
		return
	}
	if r.result, r.err = runChild(r.project, r.home, nil, r.op.args...); r.err != nil {
		return
	}
	if r.after, r.err = oldLockTree(r.project); r.err != nil {
		return
	}
	for path, into := range map[string]*string{lockPath: &r.lock, manifestPath: &r.manifest} {
		data, err := os.ReadFile(path)
		if err != nil {
			r.err = err
			return
		}
		*into = string(data)
	}
	if r.modules, r.err = readTree(r.project, "apm_modules"); r.err != nil {
		return
	}
	if r.result.code == 0 && (r.op.args[0] == "install" || r.op.args[0] == "update") {
		r.frozen, r.err = runChild(r.project, r.home, nil, "install", "--frozen")
	}
}

func (r *oldLockRun) wantModules(fx oldLockFixture) map[string]string {
	frozen := r.op.name == "frozen install"
	house := "_local/house"
	if frozen {
		if refusal, refused := oldLockFrozenOnCleanClone[r.producer]; refused && r.kind == "clean clone" && !refusal.fetched {
			return r.modulesBefore
		}
		if r.producer == "apm-go-v0.3.0" && r.kind != "moved" {
			house = legacyHouseKey(r.project)
		}
	}
	want := map[string]string{}
	add := func(rel, content string) {
		want[rel] = content
		for i, c := range strings.TrimSuffix(rel, "/") {
			if c == '/' {
				want[rel[:i+1]] = ""
			}
		}
	}
	for _, pkg := range []struct {
		owner, key, from string
		files            map[string]string
	}{
		{"acme/tools", "acme/tools", "", fx.upstreams["acme/tools"]},
		{"acme/mono/skills/alpha", "acme/mono/skills/alpha", "skills/alpha/", fx.upstreams["acme/mono"]},
		{"_local/house", house, "packages/house/", fx.project},
	} {
		if pkg.owner == r.op.dropped {
			continue
		}
		for rel, content := range pkg.files {
			if below, ok := strings.CutPrefix(rel, pkg.from); ok {
				add("apm_modules/"+pkg.key+"/"+below, content)
			}
		}
	}
	if r.op.dropped != "acme/tools" {
		add("apm_modules/acme/tools/.git/", "")
	}
	for rel, content := range r.modulesBefore {
		droppedStays := r.op.dropped != "" && strings.HasPrefix(rel, "apm_modules/"+r.op.dropped+"/")
		legacyStays := frozen && r.kind == "moved" && strings.HasPrefix(rel, "apm_modules/"+recordedLegacyHouse+"/")
		reused := r.op.args[0] == "install" && rel == "apm_modules/acme/mono/skills/alpha/.apm-pin"
		if droppedStays || legacyStays || reused {
			add(rel, content)
		}
	}
	return want
}

func (r *oldLockRun) moduleProblem(fx oldLockFixture) string {
	if diff := diffTrees(r.modules, r.wantModules(fx)); diff != "" {
		return fmt.Sprintf("apm_modules after exit %d:\n%s\noutput:\n%s", r.result.code, diff, r.result.text())
	}
	return ""
}

func (r *oldLockRun) wantTree(fx oldLockFixture) map[string]string {
	want := map[string]string{}
	if r.op.args[0] == "uninstall" {
		for rel, content := range r.before {
			if oldLockOwner(rel) != r.op.dropped {
				want[rel] = content
			}
		}
		return want
	}
	for owner, files := range oldLockDeployed {
		if owner == r.op.dropped {
			continue
		}
		for _, f := range files {
			want[f] = fx.contents[f]
		}
	}
	for _, f := range oldLockUserFiles {
		want[f] = fx.project[f]
	}
	maps.Copy(want, oldLockMCPConfigs)
	if _, written := r.after[".gitignore"]; r.op.name != "frozen install" && (r.op.args[0] == "install" || written) {
		want[".gitignore"] = "\n# APM dependencies\napm_modules/\n"
	}
	for _, f := range oldLockKeptConfigs {
		if was, ok := r.before[f]; ok {
			want[f] = was
		}
	}
	return want
}

func recordedFiles(t *testing.T, lockText string) (keys, files []string) {
	t.Helper()
	node, err := yamlcore.SafeLoad([]byte(lockText))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := lockfile.ParseLockfile(node)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range lock.Dependencies {
		keys = append(keys, d.UniqueKey())
		for f := range d.DeployedHashes {
			files = append(files, f)
		}
	}
	for f := range lock.LocalDeployedHashes {
		files = append(files, f)
	}
	slices.Sort(keys)
	slices.Sort(files)
	return keys, files
}

func TestOldLocks_NothingLeftBehindAndNothingLost(t *testing.T) {
	t.Parallel()
	fx := loadOldLockFixture(t)
	base := t.TempDir()
	remotes := filepath.Join(base, "remotes")
	fx.makeRemotes(t, remotes)
	var runs []*oldLockRun
	for _, producer := range oldLockProducers {
		kinds := []string{"in place", "no apm_modules", "clean clone"}
		if producer == "apm-go-v0.3.0" {
			kinds = append(kinds, "moved")
		}
		for _, kind := range kinds {
			for _, op := range oldLockOps {
				dir := filepath.Join(base, fmt.Sprint(len(runs)))
				runs = append(runs, &oldLockRun{producer: producer, kind: kind, op: op, project: filepath.Join(dir, "p"), home: filepath.Join(dir, "h")})
			}
		}
	}
	eachConcurrently(len(runs), func(i int) { runs[i].execute(fx, remotes) })
	for _, r := range runs {
		t.Run(r.producer+"/"+r.kind+"/"+r.op.name, func(t *testing.T) {
			if r.err != nil {
				t.Fatal(r.err)
			}
			if r.op.name == "frozen install" {
				for _, problem := range r.frozenProblems(fx) {
					t.Error(problem)
				}
				return
			}
			if r.result.code != 0 {
				t.Fatalf("exit %d\n%s", r.result.code, r.result.text())
			}
			if known := r.legacyKnown(); known != nil {
				for _, problem := range r.legacyProblems(t, fx, known) {
					t.Error(problem)
				}
				return
			}
			if diff := diffTrees(r.after, r.wantTree(fx)); diff != "" {
				t.Errorf("deployed files:\n%s\noutput:\n%s", diff, r.result.text())
			}
			r.checkRecords(t, fx)
			if r.op.args[0] != "uninstall" && r.frozen.code != 0 {
				t.Errorf("a frozen install after it: exit %d\n%s", r.frozen.code, r.frozen.text())
			}
		})
	}
}

func (r *oldLockRun) legacyKnown() *knownIssue {
	if r.producer != "apm-go-v0.3.0" || r.op.name != "uninstall a local package" {
		return nil
	}
	switch r.kind {
	case "moved":
		return &movedLegacyLocal
	case "clean clone":
		return &clonedLegacy
	}
	return nil
}

func (r *oldLockRun) legacyState(t *testing.T, fx oldLockFixture) string {
	t.Helper()
	keys, files := recordedFiles(t, r.lock)
	_, old := recordedFiles(t, fx.locks[r.producer])
	lines := []string{diffTrees(r.after, r.wantTree(fx)), "lock: " + strings.Join(keys, " ")}
	for _, f := range files {
		if oldLockOwner(f) == r.op.dropped {
			lines = append(lines, "lock file: "+f)
		}
	}
	for _, f := range old {
		if oldLockOwner(f) != r.op.dropped && !slices.Contains(files, f) {
			lines = append(lines, "lock file lost: "+f)
		}
	}
	wantModules := maps.Clone(r.modulesBefore)
	maps.DeleteFunc(wantModules, func(rel, _ string) bool { return strings.HasPrefix(rel, "apm_modules/"+recordedLegacyHouse+"/") })
	lines = append(lines, diffTrees(r.modules, wantModules),
		changedLeftovers(r.after, r.wantTree(fx), r.before), changedLeftovers(r.modules, wantModules, r.modulesBefore))
	return strings.Join(slices.DeleteFunc(lines, func(l string) bool { return l == "" }), "\n")
}

func (r *oldLockRun) legacyProblems(t *testing.T, fx oldLockFixture, known *knownIssue) []string {
	t.Helper()
	var problems []string
	if problem := r.manifestProblem(fx); problem != "" {
		problems = append(problems, problem)
	}
	if problem := knownVerdict(r.legacyState(t, fx), "lock: acme/mono/skills/alpha acme/tools", known); problem != "" {
		problems = append(problems, "uninstall of a local package in a project at another path: "+problem)
	}
	return problems
}

func (r *oldLockRun) manifestProblem(fx oldLockFixture) string {
	want := fx.project["apm.yml"]
	if r.op.entry != "" {
		want = strings.Replace(want, r.op.entry, "", 1)
	}
	if r.manifest != want {
		return fmt.Sprintf("apm.yml:\n%s\nwant:\n%s", r.manifest, want)
	}
	return ""
}

func (r *oldLockRun) checkRecords(t *testing.T, fx oldLockFixture) {
	t.Helper()
	keys, files := recordedFiles(t, r.lock)
	if problem := r.manifestProblem(fx); problem != "" {
		t.Error(problem)
	}
	house := "_local/house"
	if r.op.args[0] == "uninstall" && r.producer == "apm-go-v0.3.0" {
		house = recordedLegacyHouse
		if r.kind == "in place" || r.kind == "no apm_modules" {
			house = legacyHouseKey(r.project)
		}
	}
	wantKeys := slices.DeleteFunc([]string{house, "acme/mono/skills/alpha", "acme/tools"}, func(k string) bool {
		return k == r.op.dropped || (k == house && r.op.dropped == "_local/house")
	})
	if !slices.Equal(keys, wantKeys) {
		t.Errorf("the lock records %q, want %q", keys, wantKeys)
	}
	if r.op.args[0] == "uninstall" {
		_, old := recordedFiles(t, fx.locks[r.producer])
		want := slices.DeleteFunc(old, func(f string) bool { return oldLockOwner(f) == r.op.dropped })
		if !slices.Equal(files, want) {
			t.Errorf("the lock records the files\n%q\nwant\n%q", files, want)
		}
		removed := r.op.dropped
		if removed == "_local/house" {
			removed = house
		}
		wantModules := maps.Clone(r.modulesBefore)
		maps.DeleteFunc(wantModules, func(rel, _ string) bool {
			return strings.HasPrefix(rel, "apm_modules/"+removed+"/") || strings.HasPrefix("apm_modules/"+removed+"/", rel)
		})
		got := maps.Clone(r.modules)
		maps.DeleteFunc(got, func(rel, _ string) bool {
			return strings.HasPrefix("apm_modules/"+removed+"/", rel) && rel != "apm_modules/"+removed+"/"
		})
		if diff := diffTrees(got, wantModules); diff != "" {
			t.Errorf("apm_modules:\n%s", diff)
		}
		return
	}
	unrecorded := slices.Concat(oldLockUserFiles, oldLockKeptConfigs, slices.Collect(maps.Keys(oldLockMCPConfigs)))
	want := slices.Sorted(maps.Keys(withoutPaths(r.wantTree(fx), unrecorded)))
	if !slices.Equal(files, want) {
		t.Errorf("the lock records the files\n%q\nwant\n%q", files, want)
	}
	if problem := r.moduleProblem(fx); problem != "" {
		t.Error(problem)
	}
}

func (r *oldLockRun) frozenProblems(fx oldLockFixture) (problems []string) {
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if r.lock != r.lockBefore {
		report("the frozen install wrote the lock:\n%s", r.lock)
	}
	if r.manifest != fx.project["apm.yml"] {
		report("the frozen install wrote apm.yml:\n%s", r.manifest)
	}
	want := r.before
	if r.kind == "clean clone" && r.result.code == 0 {
		want = r.wantTree(fx)
	}
	if diff := diffTrees(r.after, want); diff != "" {
		report("deployed files after exit %d:\n%s\noutput:\n%s", r.result.code, diff, r.result.text())
	}
	if problem := r.moduleProblem(fx); problem != "" {
		problems = append(problems, problem)
	}
	if r.kind == "clean clone" {
		if refusal, refused := oldLockFrozenOnCleanClone[r.producer]; refused {
			if r.result.code != 1 || !strings.Contains(r.result.stdout, refusal.reason) {
				report("exit %d, want 1 with %q\n%s", r.result.code, refusal.reason, r.result.text())
			}
			return problems
		}
	}
	if r.result.code != 0 {
		report("exit %d\n%s", r.result.code, r.result.text())
	}
	return problems
}

func TestOldLocks_ChangedFileIsFound(t *testing.T) {
	t.Parallel()
	fx := loadOldLockFixture(t)
	base := t.TempDir()
	remotes := filepath.Join(base, "remotes")
	fx.makeRemotes(t, remotes)
	install, update, frozen, uninstallLocal := oldLockOps[0], oldLockOps[1], oldLockOps[2], oldLockOps[len(oldLockOps)-1]
	for i, tc := range []struct {
		producer, kind string
		op             oldLockOp
		configs        []string
		modules        []string
	}{
		{"apm-go-v0.4.4", "in place", frozen, []string{".mcp.json", ".github/mcp-config.json", ".github/hooks/tools-notify.json", ".gitignore"}, []string{"_local/house/apm.yml", "acme/tools/apm.yml"}},
		{"apm-go-v0.4.4", "clean clone", frozen, nil, []string{"_local/house/apm.yml", "acme/mono/skills/alpha/SKILL.md"}},
		{"apm-go-v0.4.4", "in place", install, nil, []string{"_local/house/apm.yml", "acme/tools/apm.yml", "acme/mono/skills/alpha/SKILL.md"}},
		{"apm-go-v0.4.4", "clean clone", update, nil, []string{"_local/house/apm.yml", "acme/tools/apm.yml", "acme/mono/skills/alpha/SKILL.md"}},
		{"apm-go-v0.4.0", "clean clone", frozen, nil, []string{"_local/house/apm.yml", "acme/tools/apm.yml"}},
		{"apm-go-v0.3.0", "clean clone", frozen, nil, nil},
		{"apm-go-v0.3.0", "moved", frozen, nil, []string{"_local/house/apm.yml", recordedLegacyHouse + "/apm.yml", "acme/tools/apm.yml"}},
		{"oracle-0.33.0", "clean clone", frozen, []string{".mcp.json", ".github/mcp-config.json", ".github/hooks/tools-notify.json"}, []string{"_local/house/apm.yml", "acme/tools/apm.yml", "acme/mono/skills/alpha/SKILL.md"}},
		{"oracle-0.33.0", "in place", frozen, []string{".mcp.json", ".github/mcp.json", ".claude/settings.json", ".github/hooks/tools-notify.json", ".gitignore"}, []string{"_local/house/apm.yml", "acme/tools/apm.yml", "acme/mono/skills/alpha/.apm-pin"}},
		{"apm-go-v0.3.0", "moved", uninstallLocal, []string{".mcp.json", ".github/mcp-config.json", ".github/hooks/notify.json", ".gitignore", ".claude/agents/host.md"}, []string{recordedLegacyHouse + "/apm.yml", "acme/tools/apm.yml"}},
	} {
		t.Run(tc.producer+"/"+tc.kind+"/"+tc.op.name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(base, fmt.Sprint(i))
			r := &oldLockRun{producer: tc.producer, kind: tc.kind, op: tc.op, project: filepath.Join(dir, "p"), home: filepath.Join(dir, "h")}
			if r.execute(fx, remotes); r.err != nil {
				t.Fatal(r.err)
			}
			problems := func() []string {
				if known := r.legacyKnown(); known != nil {
					return r.legacyProblems(t, fx, known)
				}
				if r.op.name == "frozen install" {
					return r.frozenProblems(fx)
				}
				if problem := r.moduleProblem(fx); problem != "" {
					return []string{problem}
				}
				return nil
			}
			if got := problems(); len(got) > 0 {
				t.Fatalf("before any change: %q", got)
			}
			after := r.after
			for _, config := range tc.configs {
				if _, ok := after[config]; !ok {
					t.Fatalf("the project has no %s", config)
				}
				r.after = withoutPaths(after, []string{config})
				if len(problems()) == 0 {
					t.Errorf("a run that deletes %s passes", config)
				}
				r.after = maps.Clone(after)
				r.after[config] += " "
				if len(problems()) == 0 {
					t.Errorf("a run that changes %s passes", config)
				}
			}
			r.after = after
			modules := r.modules
			for _, file := range tc.modules {
				rel := "apm_modules/" + file
				if _, ok := modules[rel]; !ok {
					t.Fatalf("the project has no %s", rel)
				}
				r.modules = withoutPaths(modules, []string{rel})
				if len(problems()) == 0 {
					t.Errorf("a run that deletes %s passes", rel)
				}
				r.modules = maps.Clone(modules)
				r.modules[rel] += " "
				if len(problems()) == 0 {
					t.Errorf("a run that changes %s passes", rel)
				}
			}
			r.modules = maps.Clone(modules)
			r.modules["apm_modules/partial/apm.yml"] = ""
			if len(problems()) == 0 {
				t.Error("a run that leaves apm_modules/partial/apm.yml passes")
			}
		})
	}
}

func TestFixtureGit_StaysInItsDirectoryAndReachesNoRemote(t *testing.T) {
	outer := newOuterRepo(t)
	t.Setenv("GIT_DIR", outer.gitDir)
	t.Setenv("GIT_WORK_TREE", outer.dir)
	pathRuleRepos(t)
	loadOldLockFixture(t).makeRemotes(t, filepath.Join(t.TempDir(), "remotes"))
	outer.checkUnchanged(t)
	dir := t.TempDir()
	source := "file:///" + strings.TrimPrefix(filepath.ToSlash(outer.dir), "/")
	if _, err := fixtureGit(dir, "clone", source, "copy"); err == nil || !strings.Contains(err.Error(), "transport 'file' not allowed") {
		t.Errorf("fixtureGit clones %s: %v", source, err)
	}
	for _, url := range []string{source, "http://127.0.0.1:9/x.git", "ext::sh"} {
		if err := fixtureClone(dir, url, "copy"); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("fixtureClone clones %s: %v", url, err)
		}
	}
}

type outerRepo struct {
	dir, gitDir string
	tree        map[string]string
}

func newOuterRepo(t *testing.T) outerRepo {
	t.Helper()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "kept.txt"), "kept\n")
	for _, args := range [][]string{{"init", "-q", "-b", "outer"}, {"add", "-A"}, {"commit", "-q", "-m", "outer"}} {
		if _, err := fixtureGit(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	return outerRepo{dir: dir, gitDir: filepath.Join(dir, ".git"), tree: outerRepoTree(t, dir)}
}

func outerRepoTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree, err := readTree(dir, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"HEAD", "config", "index", "refs", "logs", "objects"} {
		part, err := readTree(filepath.Join(dir, ".git"), sub)
		if err != nil {
			t.Fatal(err)
		}
		for rel, content := range part {
			tree[".git/"+rel] = content
		}
	}
	return tree
}

func (o outerRepo) checkUnchanged(t *testing.T) {
	t.Helper()
	if diff := diffTrees(outerRepoTree(t, o.dir), o.tree); diff != "" {
		t.Errorf("the repository of GIT_DIR and GIT_WORK_TREE changed:\n%s", diff)
	}
}
