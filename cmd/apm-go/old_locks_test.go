package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
		".agents/skills/greet/SKILL.md", ".claude/skills/greet/SKILL.md",
		".claude/agents/host.md", ".github/agents/host.agent.md",
	},
	".": {".claude/agents/own.md", ".github/agents/own.agent.md"},
}

var oldLockFormerPaths = map[string]string{".github/hooks/notify.json": "acme/tools"}

var oldLockUserFiles = []string{".claude/agents/mine.md", ".github/agents/mine.agent.md"}

var oldLockUnrecorded = []string{".claude/settings.json", ".github/mcp.json", ".github/mcp-config.json", ".mcp.json"}

var oldLockFrozenOnCleanClone = map[string]string{
	"apm-go-v0.3.0": "content-integrity violation: .mcp.json expected sha256:6cb265ae08c667e196180a9b0a59884c42aae7deeef6941a92010d4569936d95, observed <missing>",
	"apm-go-v0.4.0": "content-integrity violation: .claude/commands/ship.md expected <not in lockfile>",
	"apm-go-v0.4.1": "content-integrity violation: .github/hooks/tools-notify.json expected <not in lockfile>",
	"apm-go-v0.4.2": "content-integrity violation: .github/hooks/tools-notify.json expected sha256:78922a784ee78e9e50587e93628cd3b9d4dfbe49087adc4514e6781cea38cbb9, observed sha256:d8ced3d6d8663b11ef8f3f6c27cf7ee2c25dec21be12c94bf498bccc209a90cc",
	"apm-go-v0.4.3": "content-integrity violation: .github/hooks/tools-notify.json expected sha256:78922a784ee78e9e50587e93628cd3b9d4dfbe49087adc4514e6781cea38cbb9, observed sha256:d8ced3d6d8663b11ef8f3f6c27cf7ee2c25dec21be12c94bf498bccc209a90cc",
	"apm-go-v0.4.4": "content-integrity violation: .github/hooks/tools-notify.json expected sha256:78922a784ee78e9e50587e93628cd3b9d4dfbe49087adc4514e6781cea38cbb9, observed sha256:d8ced3d6d8663b11ef8f3f6c27cf7ee2c25dec21be12c94bf498bccc209a90cc",
}

var (
	movedLegacyLocal = knownIssue{id: "v0.3.0 lock of a moved project", got: "left behind: .agents/skills/greet/SKILL.md\nleft behind: .claude/agents/host.md\nleft behind: .claude/skills/greet/SKILL.md\nleft behind: .github/agents/host.agent.md\nlock: _local/house-69a568e5 acme/mono/skills/alpha acme/tools"}
	clonedLegacy     = knownIssue{id: "v0.3.0 lock of a cloned project", got: "\nlock: _local/house-69a568e5 acme/mono/skills/alpha acme/tools"}
)

type oldLockState struct {
	Files map[string]string `json:"files"`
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
	cmd := exec.Command("git", append([]string{"-c", "maintenance.auto=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = isolatedEnv(dir,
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
		args := append(append([]string{"clone", "-q", "--branch", "v1.0.0"}, config...), "acme/tools", checkout)
		if _, err := fixtureGit(root, args...); err != nil {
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

func oldLockTree(project string) (map[string]string, error) {
	tree := map[string]string{}
	for _, root := range []string{".claude", ".github", ".agents", ".mcp.json"} {
		err := filepath.WalkDir(filepath.Join(project, root), func(path string, d fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(project, path)
			tree[filepath.ToSlash(rel)] = string(data)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return tree, nil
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
	modules        []string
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
	for _, dir := range []string{"_local/house", "acme/tools", "acme/mono/skills/alpha", recordedLegacyHouse, legacyHouseKey(r.project)} {
		if _, err := os.Stat(filepath.Join(r.project, "apm_modules", filepath.FromSlash(dir))); err == nil {
			r.modules = append(r.modules, dir)
		}
	}
	if r.result.code == 0 && (r.op.args[0] == "install" || r.op.args[0] == "update") {
		r.frozen, r.err = runChild(r.project, r.home, nil, "install", "--frozen")
	}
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
				r.checkFrozen(t, fx)
				return
			}
			if r.result.code != 0 {
				t.Fatalf("exit %d\n%s", r.result.code, r.result.text())
			}
			if known := r.legacyKnown(); known != nil {
				keys, _ := recordedFiles(t, r.lock)
				got := diffTrees(withoutPaths(r.after, oldLockUnrecorded), withoutPaths(r.wantTree(fx), oldLockUnrecorded))
				checkKnown(t, "uninstall of a local package in a project at another path", got+"\nlock: "+strings.Join(keys, " "), "\nlock: acme/mono/skills/alpha acme/tools", known)
				return
			}
			if diff := diffTrees(withoutPaths(r.after, oldLockUnrecorded), withoutPaths(r.wantTree(fx), oldLockUnrecorded)); diff != "" {
				t.Errorf("deployed files:\n%s\noutput:\n%s", diff, r.result.text())
			}
			r.checkUnrecorded(t)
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

func (r *oldLockRun) checkUnrecorded(t *testing.T) {
	t.Helper()
	for _, rel := range oldLockUnrecorded {
		if was, ok := r.before[rel]; ok {
			if now, still := r.after[rel]; !still || (r.op.args[0] == "uninstall" && now != was) || !strings.Contains(now, map[bool]string{true: "demo-server", false: "hooks"}[strings.Contains(rel, "mcp")]) {
				t.Errorf("%s was %q and is %q (present %v)", rel, was, now, still)
			}
		}
	}
	if r.op.args[0] != "uninstall" && !strings.Contains(r.after[".mcp.json"], "demo-server") {
		t.Errorf(".mcp.json does not configure the declared server: %q", r.after[".mcp.json"])
	}
}

func (r *oldLockRun) checkRecords(t *testing.T, fx oldLockFixture) {
	t.Helper()
	keys, files := recordedFiles(t, r.lock)
	wantManifest := fx.project["apm.yml"]
	if r.op.entry != "" {
		wantManifest = strings.Replace(wantManifest, r.op.entry, "", 1)
	}
	if r.manifest != wantManifest {
		t.Errorf("apm.yml:\n%s\nwant:\n%s", r.manifest, wantManifest)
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
		if gone := slices.Contains(r.modules, r.op.dropped) || (r.op.dropped == "_local/house" && slices.Contains(r.modules, house)); gone {
			t.Errorf("apm_modules still holds %s: %q", r.op.dropped, r.modules)
		}
		return
	}
	want := slices.Sorted(maps.Keys(withoutPaths(r.wantTree(fx), oldLockUserFiles)))
	if !slices.Equal(files, want) {
		t.Errorf("the lock records the files\n%q\nwant\n%q", files, want)
	}
	if slices.Contains(r.modules, recordedLegacyHouse) || slices.Contains(r.modules, legacyHouseKey(r.project)) {
		t.Errorf("apm_modules keeps the directory of the old lock: %q", r.modules)
	}
	for _, key := range wantKeys {
		if !slices.Contains(r.modules, key) {
			t.Errorf("apm_modules has no %s: %q", key, r.modules)
		}
	}
}

func (r *oldLockRun) checkFrozen(t *testing.T, fx oldLockFixture) {
	t.Helper()
	if r.lock != r.lockBefore {
		t.Errorf("the frozen install wrote the lock:\n%s", r.lock)
	}
	if r.manifest != fx.project["apm.yml"] {
		t.Errorf("the frozen install wrote apm.yml:\n%s", r.manifest)
	}
	want := r.before
	if r.kind == "clean clone" && r.result.code == 0 {
		want = r.wantTree(fx)
	}
	if diff := diffTrees(withoutPaths(r.after, oldLockUnrecorded), withoutPaths(want, oldLockUnrecorded)); diff != "" {
		t.Errorf("deployed files after exit %d:\n%s\noutput:\n%s", r.result.code, diff, r.result.text())
	}
	if r.kind == "clean clone" {
		if refusal := oldLockFrozenOnCleanClone[r.producer]; refusal != "" {
			if r.result.code != 1 || !strings.Contains(r.result.stdout, refusal) {
				t.Errorf("exit %d, want 1 with %q\n%s", r.result.code, refusal, r.result.text())
			}
			return
		}
	}
	if r.result.code != 0 {
		t.Errorf("exit %d\n%s", r.result.code, r.result.text())
	}
	if r.kind == "moved" {
		return
	}
	house := "_local/house"
	if r.producer == "apm-go-v0.3.0" {
		house = legacyHouseKey(r.project)
	}
	local := slices.DeleteFunc(slices.Clone(r.modules), func(dir string) bool { return !strings.HasPrefix(dir, "_local/") })
	if !slices.Equal(local, []string{house}) {
		t.Errorf("apm_modules holds the local package as %q, want %q, the key of the lock", local, house)
	}
}
