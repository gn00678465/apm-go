package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
)

const (
	nestedOuter = "    - acme/remote#main\n"
	nestedNext  = "    - acme/remote#next\n"
	nestedInner = "    - acme/remote/child#child\n"
	nestedLast  = "    - acme/zeta#main\n"
)

type stopAfterLoader struct {
	subdirPathLoader
	repo string
	stop func()
}

func (l stopAfterLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	m, err := l.subdirPathLoader.LoadPackage(ref, resolvedRef)
	if ref.RepoURL == l.repo {
		l.stop()
	}
	return m, err
}

type nestedShape struct {
	name, before, order string
	inner, outer        bool
	innerLast           bool
}

var nestedShapes = []nestedShape{
	{"both there, outer first", nestedOuter + nestedInner, nestedNext + nestedInner, true, true, true},
	{"both there, inner first", nestedOuter + nestedInner, nestedInner + nestedNext, true, true, false},
	{"outer there alone", nestedOuter, nestedNext + nestedInner, false, true, true},
	{"inner there alone", nestedInner, nestedNext + nestedInner, true, false, true},
	{"neither there, outer first", "", nestedNext + nestedInner, false, false, true},
	{"neither there, inner first", "", nestedInner + nestedNext, false, false, false},
}

func nestedManifest(deps, rest string) string {
	if deps != "" {
		deps = "dependencies:\n  apm:\n" + deps
	}
	return "name: proj\nversion: 1.0.0\ntargets: [claude]\n" + deps + rest
}

func nestedModules(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := treeOf(t, dir)
	for path := range files {
		if strings.Contains(filepath.ToSlash(path)+"/", ".git/") {
			delete(files, path)
		}
	}
	return files
}

func nestedPackages(t *testing.T, s nestedShape) (before map[string]string) {
	t.Helper()
	summaryProject(t, map[string]string{
		"apm.yml":                          nestedManifest(s.before, ""),
		"catalog/marketplace.json":         `{"name":"shop","owner":{"name":"o"},"plugins":[` + listing("office", `"./office"`, `["./skills/nope"]`) + `]}`,
		"catalog/office/apm.yml":           "name: office\nversion: 1.0.0\n",
		"catalog/office/skills/a/SKILL.md": testSkillFile("a", "a"),
	})
	useLocalGitRemotes(t)
	mustRunCLI(t, "marketplace", "add", filepath.Join(cwd86(t), "catalog"), "--name", "shop")
	outer := filepath.Join("acme", "remote")
	summaryGitRepo(t, outer, map[string]string{"apm.yml": "name: remote\nversion: 1.0.0\n", "README.md": "old\n"})
	gitCmd(t, outer, "checkout", "-q", "-b", "child")
	commitChange(t, outer, "child/apm.yml", "name: child\nversion: 1.0.0\n")
	gitCmd(t, outer, "checkout", "-q", "-b", "next", "main")
	commitChange(t, outer, "README.md", "new\n")
	summaryGitRepo(t, filepath.Join("acme", "zeta"), map[string]string{
		"apm.yml":                             "name: zeta\nversion: 1.0.0\n",
		".apm/instructions/z.instructions.md": "---\napplyTo: \"**\"\n---\nzeta\n",
		".apm/agents/z.agent.md":              testAgentFile("z", "zeta"),
	})
	if s.before != "" {
		mustRunCLI(t, "install")
	}
	if s.outer {
		writeTestFile(t, "apm_modules/acme/remote/notes.txt", "mine")
	}
	if s.inner {
		writeTestFile(t, "apm_modules/acme/remote/child/notes.txt", "mine")
	}
	return nestedModules(t, "apm_modules")
}

type nestedFailure struct {
	name, deps, rest, says string
	afterLock              bool
	arrange                func(t *testing.T)
}

func linkNestedRule(t *testing.T) {
	writeTestFile(t, ".claude/shared/z.md", "mine\n")
	if err := os.RemoveAll(".claude/rules/z.md"); err != nil {
		t.Fatal(err)
	}
	link86(t, filepath.FromSlash("../shared/z.md"), ".claude/rules/z.md")
}

func interruptAfterNested(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(gitops.UseContext(ctx))
	newGitPackageLoader = func(modulesDir string) resolver.PackageLoader {
		return stopAfterLoader{subdirPathLoader{&gitops.RealPackageLoader{ModulesDir: modulesDir}}, "acme/zeta", cancel}
	}
}

func brokenMCPRegistry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("MCP_REGISTRY_URL", srv.URL)
	t.Setenv("MCP_REGISTRY_ALLOW_HTTP", "1")
}

const nestedServer = "  mcp:\n    - name: io.example/demo\n"

var nestedFailures = []nestedFailure{
	{name: "interrupt", deps: nestedLast, says: "interrupted", arrange: interruptAfterNested},
	{name: "fetch", deps: "    - acme/zgone#main\n", says: "acme/zgone"},
	{name: "refused", deps: nestedLast, says: "Cannot verify containment", arrange: linkNestedRule},
	{name: "skill list", deps: nestedLast + "    - name: office\n      marketplace: shop\n", says: `lists the skill "./skills/nope"`},
	{name: "lock write", deps: nestedLast, says: "injected failure", arrange: func(t *testing.T) { failProjectWriteAt(t, "apm.lock.yaml") }},
	{name: "MCP registry", deps: nestedLast, rest: nestedServer, says: "Could not reach MCP registry", afterLock: true, arrange: brokenMCPRegistry},
}

func failsNested(t *testing.T, says string, args ...string) {
	t.Helper()
	stdout, stderr, code := runCompileCLI(t, args...)
	if code == 0 || !strings.Contains(stdout+stderr, says) {
		t.Fatalf("%v: exit %d, want a failure that says %q\n%s%s", args, code, says, stdout, stderr)
	}
}

func isThere(t *testing.T, path string) bool {
	t.Helper()
	there, err := present(filepath.FromSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	return there
}

func putsBackNested(t *testing.T, command string, failures ...string) {
	for _, f := range nestedFailures {
		if !slices.Contains(failures, f.name) {
			continue
		}
		for _, s := range nestedShapes {
			t.Run(f.name+"/"+s.name, func(t *testing.T) {
				before := nestedPackages(t, s)
				writeTestFile(t, "apm.yml", nestedManifest(s.order+f.deps, f.rest))
				if f.arrange != nil {
					f.arrange(t)
				}
				failsNested(t, f.says, command)
				if !f.afterLock {
					sameTree(t, command, nestedModules(t, "apm_modules"), before)
					return
				}
				kept := command == "update"
				for path, want := range map[string]bool{
					"acme/remote/child": s.innerLast && (kept || s.inner),
					"acme/remote":       kept || s.inner || s.outer,
					"acme/zeta":         kept,
				} {
					if got := isThere(t, "apm_modules/"+path); got != want {
						t.Errorf("apm_modules/%s is there: %v, want %v", path, got, want)
					}
				}
			})
		}
	}
}

func TestNestedPackages_InstallFailurePutsBackWhatWasThere(t *testing.T) {
	putsBackNested(t, "install", "interrupt", "fetch", "refused", "skill list", "lock write", "MCP registry")
}

func TestNestedPackages_UpdateFailurePutsBackWhatWasThere(t *testing.T) {
	putsBackNested(t, "update", "interrupt", "refused", "MCP registry")
}

func TestNestedPackages_FrozenFailurePutsBackWhatWasThere(t *testing.T) {
	for _, f := range nestedFailures {
		if f.name == "skill list" || f.name == "lock write" {
			continue
		}
		for _, s := range nestedShapes {
			t.Run(f.name+"/"+s.name, func(t *testing.T) {
				before := nestedPackages(t, s)
				if s.before != "" {
					if err := os.Rename("apm_modules", "kept"); err != nil {
						t.Fatal(err)
					}
				}
				writeTestFile(t, "apm.yml", nestedManifest(s.order+nestedLast, ""))
				mustRunCLI(t, "install")
				rule := readTestFile(t, ".claude/rules/z.md")
				if err := os.RemoveAll("apm_modules"); err != nil {
					t.Fatal(err)
				}
				if s.before != "" {
					if err := os.Rename("kept", "apm_modules"); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Remove(".claude/agents/z.md"); err != nil {
					t.Fatal(err)
				}
				says := f.says
				switch f.name {
				case "fetch":
					says = "acme/zeta"
					if err := os.Rename("acme/zeta", "acme/gone"); err != nil {
						t.Fatal(err)
					}
				case "MCP registry":
					writeTestFile(t, "apm.yml", nestedManifest(s.order+nestedLast, nestedServer))
				}
				if f.arrange != nil {
					f.arrange(t)
				}
				if f.name == "refused" {
					writeTestFile(t, ".claude/shared/z.md", rule)
				}
				failsNested(t, says, "install", "--frozen")
				if f.name == "interrupt" {
					sameTree(t, "install --frozen", nestedModules(t, "apm_modules"), before)
					return
				}
				if s.inner || s.outer {
					for path := range before {
						if !strings.HasPrefix(filepath.ToSlash(path), "acme/remote") {
							delete(before, path)
						}
					}
					after := nestedModules(t, "apm_modules")
					for path := range after {
						if !strings.HasPrefix(filepath.ToSlash(path), "acme/remote") {
							delete(after, path)
						}
					}
					sameTree(t, "install --frozen", after, before)
					return
				}
				if !isThere(t, "apm_modules/acme/remote/apm.yml") {
					t.Error("the package fetched where there was none is gone")
				}
			})
		}
	}
}

func TestNestedPackages_FailureKeepsADirectoryOfTheOuterPackage(t *testing.T) {
	s := nestedShapes[2]
	nestedPackages(t, s)
	commitChange(t, filepath.Join("acme", "remote"), "child/apm.yml", "name: own\nversion: 1.0.0\n")
	writeTestFile(t, "apm.yml", nestedManifest(s.order+nestedLast, nestedServer))
	brokenMCPRegistry(t)
	failsNested(t, "Could not reach MCP registry", "install")
	if !isThere(t, "apm_modules/acme/remote/child/apm.yml") {
		t.Error("the failed install removed a directory acme/remote has itself")
	}
	if isThere(t, "apm_modules/acme/zeta") {
		t.Error("the failed install left acme/zeta")
	}
}

func TestNestedPackages_ALocalCopyInsideAnAliasIsRefused(t *testing.T) {
	nestedPackages(t, nestedShapes[4])
	writeTestFile(t, "dep/apm.yml", "name: dep\nversion: 1.0.0\n")
	writeTestFile(t, "apm_modules/_local/dep/notes.txt", "mine")
	before := nestedModules(t, "apm_modules")
	writeTestFile(t, "apm.yml", nestedManifest("    - git: https://github.com/acme/remote.git\n      ref: next\n      alias: _local\n    - ./dep\n", ""))
	for _, command := range []string{"install", "update"} {
		failsNested(t, "overlap", command)
		sameTree(t, command, nestedModules(t, "apm_modules"), before)
	}
}
