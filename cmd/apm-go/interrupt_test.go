package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/selfupdate"
)

const (
	interruptHead = "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n"
	interruptSHA  = "0123456789012345678901234567890123456789"
	interruptMCP  = "  apm:\n    - ./lib/a\n  mcp:\n    - io.example/demo\n"
)

func interruptPackage(p *dryRunProject, dir, name string) {
	p.write(map[string]string{
		dir + "/apm.yml": "name: " + name + "\nversion: 1.0.0\n",
		dir + "/.apm/agents/" + name + ".agent.md":              "---\nname: " + name + "\ndescription: d\n---\nbody\n",
		dir + "/.apm/instructions/" + name + ".instructions.md": "---\napplyTo: '**/*.go'\n---\nrule\n",
		dir + "/.apm/skills/" + name + "/SKILL.md":              "---\nname: " + name + "\ndescription: d\n---\nskill\n",
		dir + "/.apm/skills/" + name + "/ref/a.md":              "a\n",
	})
}

func (p *dryRunProject) must(args ...string) {
	p.t.Helper()
	if res := p.run(args...); res.code != 0 {
		p.t.Fatalf("%v: exit %d\n%s", args, res.code, res.text())
	}
}

func (p *dryRunProject) inHome(rel, text string) {
	p.t.Helper()
	writeTestFile(p.t, filepath.Join(p.home, filepath.FromSlash(rel)), text)
}

func withDeps(lines string) func(p *dryRunProject, addr string) {
	return func(p *dryRunProject, addr string) {
		interruptPackage(p, "lib/a", "a")
		p.write(map[string]string{"apm.yml": interruptHead + "dependencies:\n" + strings.ReplaceAll(lines, "ADDR", addr)})
	}
}

func withInstalled(p *dryRunProject) {
	withDeps("  apm:\n    - ./lib/a\n")(p, "")
	p.must("install")
}

func withMarketplaces(p *dryRunProject, addr string) {
	p.inHome(".apm/marketplaces.json", `{"marketplaces":[{"name":"mk","url":"https://`+addr+`/o/mk.git","ref":"main"},{"name":"mk2","url":"https://`+addr+`/o/mk2.git","ref":"main"}]}`)
}

func withAuthoring(ref string) func(p *dryRunProject, addr string) {
	return func(p *dryRunProject, _ string) {
		p.write(map[string]string{"apm.yml": "name: p\nversion: 1.0.0\ndescription: d\nmarketplace:\n  owner:\n    name: o\n  packages:\n    - name: x\n      source: o/x\n      " + ref + "\n    - name: y\n      source: o/y\n      " + ref + "\n"})
	}
}

func withGlobalSkills(p *dryRunProject, addr string) {
	p.inHome(".apm/global/config.yaml", "schema_version: 1\nskills:\n  g1:\n    name: g1\n    source:\n      type: git\n      ref: https://"+addr+"/o/g1.git\n    enabled: true\n  g2:\n    name: g2\n    source:\n      type: git\n      ref: https://"+addr+"/o/g2.git\n    enabled: true\ntargets:\n  claude:\n    enabled: true\n    skills: [g1, g2]\n")
	p.inHome(".apm/global/state.lock", "")
	if err := os.MkdirAll(filepath.Join(p.home, ".apm", "global", "staging"), 0o755); err != nil {
		p.t.Fatal(err)
	}
}

func withNothing(*dryRunProject, string) {}

type interruptedWait struct {
	name  string
	setup func(p *dryRunProject, addr string)
	args  []string
	proxy bool
	temp  string
}

func interruptedWaits() []interruptedWait {
	args := func(a ...string) []string { return a }
	return []interruptedWait{
		{"install of a branch", withDeps("  apm:\n    - ./lib/a\n    - git: https://ADDR/o/r.git\n      ref: main\n"), args("install"), false, "proj/apm_modules/_local/a"},
		{"install of a commit", withDeps("  apm:\n    - git: https://ADDR/o/r.git\n      ref: " + interruptSHA + "\n"), args("install"), false, "proj/apm_modules/.apm-install-backup-*/0/new"},
		{"install of a subdirectory", withDeps("  apm:\n    - git: https://ADDR/o/r.git\n      path: sub/dir\n"), args("install"), false, "tmp/apm-subdir-*"},
		{"install of a file", withDeps("  apm:\n    - git: https://ADDR/o/r.git\n      path: x.prompt.md\n"), args("install"), false, "tmp/apm-file-*"},
		{"install of a range", withDeps("  apm:\n    - git: https://ADDR/o/r.git\n      ref: ^1.0.0\n"), args("install"), false, ""},
		{"install that makes apm.yml", withNothing, args("install", "https://ADDR/o/r.git", "--target", "claude"), false, "proj/apm.yml"},
		{"install from a registry", func(p *dryRunProject, addr string) {
			p.inHome(".apm/config.json", `{"experimental":{"registries":true}}`)
			p.write(map[string]string{"apm.yml": interruptHead + "registries:\n  local:\n    url: http://" + addr + "\n    insecure: true\n  default: local\ndependencies:\n  apm:\n    - id: acme/sample\n      version: 1.0.0\n"})
		}, args("install"), false, ""},
		{"install with a registry server", withDeps(interruptMCP), args("install"), false, "proj/apm_modules/_local/a"},
		{"install that adds to apm.yml", func(p *dryRunProject, addr string) {
			interruptPackage(p, "lib/b", "b")
			withDeps(interruptMCP)(p, addr)
		}, args("install", "./lib/b"), false, "proj/apm_modules/_local/b"},
		{"install of a package with a registry server that makes apm.yml", func(p *dryRunProject, _ string) {
			interruptPackage(p, "lib/m", "m")
			p.write(map[string]string{"lib/m/apm.yml": "name: m\nversion: 1.0.0\ndependencies:\n  mcp:\n    - io.example/demo\n"})
		}, args("install", "./lib/m", "--target", "claude"), false, "proj/apm.yml"},
		{"install --mcp", withDeps("  apm: []\n"), args("install", "--mcp", "io.example/demo"), false, ""},
		{"install from a marketplace", func(p *dryRunProject, addr string) {
			withDeps("  apm:\n    - ./lib/a\n")(p, addr)
			withMarketplaces(p, addr)
		}, args("install", "pk@mk"), false, "tmp/apm-marketplace-git-*"},
		{"frozen install of a branch", func(p *dryRunProject, addr string) {
			host, port, _ := strings.Cut(addr, ":")
			p.write(map[string]string{
				"apm.yml":       interruptHead + "dependencies:\n  apm:\n    - git: https://" + addr + "/o/r.git\n      ref: main\n",
				"apm.lock.yaml": "lockfile_version: '1'\ndependencies:\n- repo_url: o/r\n  host: " + host + "\n  port: " + port + "\n  resolved_commit: " + interruptSHA + "\n  resolved_ref: main\n  package_type: apm_package\n",
			})
		}, args("install", "--frozen"), false, "proj/apm_modules/.apm-install-backup-*/0/new"},
		{"frozen install with a registry server", func(p *dryRunProject, _ string) {
			withInstalled(p)
			p.write(map[string]string{"apm.yml": interruptHead + "dependencies:\n" + interruptMCP})
			for _, gone := range []string{".claude/agents/a.md", "apm_modules"} {
				if err := os.RemoveAll(filepath.Join(p.dir, filepath.FromSlash(gone))); err != nil {
					p.t.Fatal(err)
				}
			}
		}, args("install", "--frozen"), false, "tmp/apm-go-frozen-*"},
		{"update of a branch", withDeps("  apm:\n    - ./lib/a\n    - git: https://ADDR/o/r.git\n      ref: main\n"), args("update"), false, "proj/apm_modules/_local/a"},
		{"update with a registry server", func(p *dryRunProject, _ string) {
			withInstalled(p)
			p.write(map[string]string{"apm.yml": interruptHead + "dependencies:\n" + interruptMCP, "lib/a/.apm/skills/a/ref/a.md": "changed\n"})
		}, args("update"), false, "proj/apm_modules/.apm-update-backup-*"},
		{"uninstall from a marketplace", func(p *dryRunProject, addr string) {
			withInstalled(p)
			withMarketplaces(p, addr)
		}, args("uninstall", "pk@mk", "./lib/a"), false, "tmp/apm-marketplace-git-*"},
		{"marketplace add of a repository", withNothing, args("marketplace", "add", "https://ADDR/o/mk.git", "--name", "mk"), false, "tmp/apm-marketplace-git-*"},
		{"marketplace add of a URL", withNothing, args("marketplace", "add", "https://ADDR/marketplace.json", "--name", "mk"), false, ""},
		{"marketplace add from GitHub", withNothing, args("marketplace", "add", "o/mk", "--name", "mk"), true, ""},
		{"marketplace update", withMarketplaces, args("marketplace", "update"), false, "tmp/apm-marketplace-git-*"},
		{"marketplace update of one", withMarketplaces, args("marketplace", "update", "mk"), false, "tmp/apm-marketplace-git-*"},
		{"marketplace browse", withMarketplaces, args("marketplace", "browse", "mk"), false, "tmp/apm-marketplace-git-*"},
		{"marketplace validate", withMarketplaces, args("marketplace", "validate", "mk"), false, "tmp/apm-marketplace-git-*"},
		{"marketplace audit", withMarketplaces, args("marketplace", "audit", "mk"), false, "tmp/apm-marketplace-git-*"},
		{"marketplace audit of the plugins", func(p *dryRunProject, _ string) {
			p.write(map[string]string{"mk/.claude-plugin/marketplace.json": `{"name":"mk","owner":{"name":"o"},"plugins":[{"name":"p1","source":{"type":"github","repo":"o/p1","ref":"main"}},{"name":"p2","source":{"type":"github","repo":"o/p2","ref":"main"}}]}`})
			p.must("marketplace", "add", "./mk", "--name", "mk")
		}, args("marketplace", "audit", "mk"), true, ""},
		{"search", withMarketplaces, args("search", "x@mk"), false, "tmp/apm-marketplace-git-*"},
		{"marketplace check", withAuthoring("version: ^1.0.0"), args("marketplace", "check"), true, ""},
		{"marketplace check of a commit", withAuthoring("ref: " + interruptSHA), args("marketplace", "check"), true, ""},
		{"marketplace outdated", withAuthoring("version: ^1.0.0"), args("marketplace", "outdated"), true, ""},
		{"marketplace package add", withAuthoring("version: ^1.0.0"), args("marketplace", "package", "add", "o/z", "--name", "z", "--ref", "main"), true, ""},
		{"marketplace package update", withAuthoring("ref: " + interruptSHA), args("marketplace", "package", "update"), true, ""},
		{"pack that asks for refs", withAuthoring("version: ^1.0.0"), args("pack"), true, ""},
		{"pack that reads a package", withAuthoring("ref: " + interruptSHA), args("pack"), true, "tmp/apm-pack-metadata-*"},
		{"doctor", withNothing, args("doctor"), true, ""},
		{"global install", withNothing, args("global", "install", "https://ADDR/o/g.git", "--target", "claude"), false, "tmp/apm-go-global-fetch-*"},
		{"global upgrade", withGlobalSkills, args("global", "upgrade", "--all"), false, "home/.apm/global/staging/stage-*"},
		{"global upgrade --check", withGlobalSkills, args("global", "upgrade", "--check", "--all"), false, ""},
		{"global install from a registry", withNothing, args("global", "install", "http://ADDR/acme/sk", "--registry", "--target", "claude"), false, "tmp/apm-go-global-fetch-*"},
		{"self-update --check", func(p *dryRunProject, addr string) {
			p.env = append(p.env, childReleasesEnv+"=http://"+addr)
		}, args("self-update", "--check"), false, ""},
	}
}

func (p *dryRunProject) waitForTemp(pattern string) {
	p.t.Helper()
	if pattern == "" {
		return
	}
	root := filepath.Dir(p.dir)
	for range 100 {
		if found, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern))); len(found) > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	p.t.Fatalf("there is no %s to remove", pattern)
}

func (p *dryRunProject) noTemporaryFiles(what string) {
	p.t.Helper()
	left, err := os.ReadDir(p.tmp)
	if err != nil {
		p.t.Fatal(err)
	}
	for _, entry := range left {
		p.t.Errorf("%s left %s in the temporary directory", what, entry.Name())
	}
}

const (
	stopLimit   = 20 * time.Second
	finishLimit = 2 * time.Minute
)

func endsSoon(t *testing.T, what string, stopped chan struct{}) {
	t.Helper()
	endsWithin(t, stopLimit, what, stopped)
}

func endsWithin(t *testing.T, limit time.Duration, what string, stopped chan struct{}) {
	t.Helper()
	select {
	case <-stopped:
	case <-time.After(limit):
		t.Fatalf("%s went on for %s after the interrupt", what, limit)
	}
}

func TestInterrupt_WhileACommandWaits(t *testing.T) {
	t.Parallel()
	for _, tc := range interruptedWaits() {
		for how, interrupt := range interruptions {
			t.Run(tc.name+"/"+how, func(t *testing.T) {
				t.Parallel()
				srv := newSilentServer(t)
				addr := srv.Addr().String()
				p := newDryRunProject(t, nil)
				tc.setup(p, addr)
				args := make([]string, len(tc.args))
				for i, arg := range tc.args {
					args[i] = strings.ReplaceAll(arg, "ADDR", addr)
				}
				if tc.proxy {
					p.env = append(p.env, "HTTPS_PROXY=http://"+addr, "https_proxy=http://"+addr)
				}
				before := p.state()
				cmd, stopped, out := p.runUntilReached(srv, childAsShipped, args...)
				p.waitForTemp(tc.temp)
				if err := interrupt(cmd); err != nil {
					t.Fatal(err)
				}
				endsSoon(t, tc.name, stopped)
				if code := cmd.ProcessState.ExitCode(); code != 130 {
					t.Errorf("exit = %d, want 130\n%s", code, out.String())
				}
				if text := out.String(); strings.Contains(text, " x ") || strings.Contains(text, "Error") || strings.Contains(text, " + g1") {
					t.Errorf("an interrupted command reports a result:\n%s", text)
				}
				p.sameState(tc.name, before)
				p.noTemporaryFiles(tc.name)
				for range 100 {
					if srv.open.Load() == 0 {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
				t.Error("a process of the interrupted command still holds a connection")
			})
		}
	}
}

func TestInterrupt_WhileSelfUpdateDownloads(t *testing.T) {
	t.Parallel()
	for how, interrupt := range interruptions {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			body := []byte("new binary")
			asset := selfupdate.PlatformAssetName()
			reached, release := make(chan struct{}), make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasPrefix(r.URL.Path, "/repos/"):
					fmt.Fprintf(w, `{"tag_name":"v0.4.0","assets":[{"name":%q,"browser_download_url":%q,"size":%d},{"name":"SHA256SUMS","browser_download_url":%q}]}`,
						asset, "http://"+r.Host+"/dl/asset", len(body), "http://"+r.Host+"/dl/sums")
				case r.URL.Path == "/dl/sums":
					fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(body), asset)
				default:
					w.Header().Set("Content-Length", fmt.Sprint(len(body)))
					_, _ = w.Write(body[:3])
					w.(http.Flusher).Flush()
					close(reached)
					select {
					case <-r.Context().Done():
					case <-release:
					}
				}
			}))
			t.Cleanup(srv.Close)
			t.Cleanup(func() { close(release) })
			p := newDryRunProject(t, nil)
			p.inHome("bin/apm-go", "old binary")
			before := p.state()
			p.env = append(p.env, childReleasesEnv+"="+srv.URL)
			cmd, stopped, out := p.start(childAsShipped, "self-update")
			select {
			case <-reached:
			case <-stopped:
				t.Fatalf("self-update ended before it downloaded:\n%s", out.String())
			}
			p.waitForTemp("home/bin/.apm-go-self-update-*")
			if err := interrupt(cmd); err != nil {
				t.Fatal(err)
			}
			endsSoon(t, "self-update", stopped)
			if code := cmd.ProcessState.ExitCode(); code != 130 || strings.Contains(out.String(), " x ") {
				t.Errorf("exit = %d, want 130 and no error line\n%s", code, out.String())
			}
			p.sameState("an interrupted self-update", before)
		})
	}
}

var changingText = regexp.MustCompile(`"(created_at|updated_at|last_checked_at|synced_at|installed_at)": "[^"]*"|\d{4}-\d\d-\d\dT[\d:.]+(Z|[+-]\d\d:?\d\d)|"registered_at":[^,}]*`)

func (p *dryRunProject) result() map[string]string {
	p.t.Helper()
	root := filepath.Dir(p.dir)
	out := map[string]string{}
	for path, entry := range contentsOf(p.state()) {
		if strings.HasSuffix(path, ".zip") {
			entry = zipNames(p.t, path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			p.t.Fatal(err)
		}
		for _, spelled := range []string{strings.ReplaceAll(root, `\`, `\\`), root, filepath.ToSlash(root)} {
			entry = strings.ReplaceAll(entry, spelled, "<root>")
		}
		out[filepath.ToSlash(rel)] = changingText.ReplaceAllString(entry, "<time>")
	}
	return out
}

func zipNames(t *testing.T, path string) string {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var b strings.Builder
	for _, f := range r.File {
		c, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s ", f.Name)
		if _, err := io.Copy(&b, c); err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	return b.String()
}

func withPack(p *dryRunProject) {
	interruptPackage(p, "lib/a", "a")
	p.write(map[string]string{
		"apm.yml":                             interruptHead + "description: d\nlicense: MIT\ndependencies:\n  apm: []\nmarketplace:\n  owner:\n    name: o\n  packages:\n    - name: a\n      source: ./lib/a\n      version: 1.0.0\n",
		".apm/agents/own.agent.md":            "---\nname: own\ndescription: d\n---\nbody\n",
		".apm/skills/own/SKILL.md":            "---\nname: own\ndescription: d\n---\nbody\n",
		".apm/instructions/o.instructions.md": "---\napplyTo: '**/*.go'\n---\nrule\n",
	})
}

func withLocalMarketplace(p *dryRunProject) {
	interruptPackage(p, "mk/pk", "pk")
	p.write(map[string]string{
		"mk/.claude-plugin/marketplace.json": `{"name":"mk","owner":{"name":"o"},"plugins":[{"name":"pk","source":"./pk","version":"1.0.0"}]}`,
		"apm.yml":                            interruptHead,
	})
}

func withHomeMarketplace(p *dryRunProject) {
	p.write(map[string]string{"apm.yml": interruptHead})
	p.inHome("mk/marketplace.json", `{"name":"mk","owner":{"name":"o"},"plugins":[{"name":"pk","source":"./pk","version":"1.0.0"}]}`)
}

func withGlobalSkill(p *dryRunProject) {
	p.write(map[string]string{"sk/SKILL.md": "---\nname: sk\ndescription: d\n---\nx\n", "sk/ref/a.md": "a\n"})
}

type interruptedWrite struct {
	name  string
	setup func(p *dryRunProject)
	args  []string
	stops bool
}

func interruptedWrites() []interruptedWrite {
	args := func(a ...string) []string { return a }
	after := func(setup func(p *dryRunProject), a ...string) func(p *dryRunProject) {
		return func(p *dryRunProject) {
			setup(p)
			p.must(a...)
		}
	}
	bare := func(p *dryRunProject) { p.write(map[string]string{"apm.yml": interruptHead}) }
	return []interruptedWrite{
		{"install", func(p *dryRunProject) {
			withDeps("  apm:\n    - ./lib/a\n  mcp:\n    - name: s\n      registry: false\n      transport: stdio\n      command: run\n")(p, "")
		}, args("install"), false},
		{"install of a new package", func(p *dryRunProject) { interruptPackage(p, "lib/a", "a") }, args("install", "./lib/a", "--target", "claude"), false},
		{"install without a target", func(p *dryRunProject) {
			withInstalled(p)
			p.write(map[string]string{"apm.yml": interruptHead + "dependencies:\n  apm: []\n"})
		}, args("install"), false},
		{"frozen install", withoutClaudeFiles, args("install", "--frozen"), false},
		{"frozen install of hooks and MCP servers", withoutDeployedHooksAndServers, args("install", "--frozen"), false},
		{"uninstall of hooks", withHooksAndServers, args("uninstall", "./lib/a"), false},
		{"install of changed MCP servers beside the user's", func(p *dryRunProject) {
			server := func(name, command string) string {
				return "    - name: " + name + "\n      registry: false\n      transport: stdio\n      command: " + command + "\n"
			}
			p.write(map[string]string{
				".mcp.json":          `{"mcpServers":{"mine":{"command":"own"},"taken":{"command":"own"}}}`,
				".codex/config.toml": "[mcp_servers.mine]\ncommand = \"own\"\n",
				"apm.yml":            interruptHead + "dependencies:\n  mcp:\n" + server("changed", "run") + server("dropped", "run"),
			})
			p.must("install")
			p.write(map[string]string{"apm.yml": interruptHead + "dependencies:\n  mcp:\n" + server("changed", "other") + server("taken", "run")})
		}, args("install"), false},
		{"install --mcp", bare, args("install", "--mcp", "s", "--", "run"), false},
		{"install of a bundle", after(withPack, "pack"), args("install", "./build/p-1.0.0"), false},
		{"install of a bundle archive", after(withPack, "pack", "--archive"), args("install", "./build/p-1.0.0.zip"), false},
		{"update", func(p *dryRunProject) {
			withInstalled(p)
			p.write(map[string]string{"lib/a/.apm/skills/a/ref/a.md": "changed\n"})
		}, args("update"), false},
		{"uninstall", func(p *dryRunProject) {
			interruptPackage(p, "lib/b", "a")
			withDeps("  apm:\n    - ./lib/a\n    - ./lib/b\n")(p, "")
			p.must("install")
		}, args("uninstall", "./lib/a"), false},
		{"uninstall from a shared directory", func(p *dryRunProject) {
			writeSharedLocalProject(p.t, p.dir, false)
			withSharedAgent(p.t, p.dir)
			writeCompileFile(p.t, p.dir, "b/dep/.apm/agents/rb.agent.md", sharedAgentNewB)
		}, args("uninstall", "./a/dep"), false},
		{"pack", withPack, args("pack"), false},
		{"pack over its own output", after(withPack, "pack"), args("pack"), false},
		{"pack --archive", withPack, args("pack", "--archive"), false},
		{"init", withNothingWritten, args("init", "-y"), false},
		{"plugin init", withNothingWritten, args("plugin", "init", "-y"), false},
		{"global install", withGlobalSkill, args("global", "install", "./sk", "--target", "claude,codex"), false},
		{"global upgrade", func(p *dryRunProject) {
			after(withGlobalSkill, "global", "install", "./sk", "--target", "claude,codex")(p)
			p.write(map[string]string{"sk/ref/a.md": "changed\n"})
		}, args("global", "upgrade", "sk"), false},
		{"global disable", after(withGlobalSkill, "global", "install", "./sk", "--target", "claude,codex"), args("global", "disable", "sk", "--target", "codex"), false},
		{"global uninstall", after(withGlobalSkill, "global", "install", "./sk", "--target", "claude,codex"), args("global", "uninstall", "sk"), false},
		{"compile", func(p *dryRunProject) {
			p.write(map[string]string{"apm.yml": interruptHead, ".apm/instructions/o.instructions.md": "rule\n"})
		}, args("compile"), false},
		{"compile over its own output", func(p *dryRunProject) {
			p.write(map[string]string{"apm.yml": interruptHead, ".apm/instructions/o.instructions.md": "rule\n"})
			p.must("compile")
			p.write(map[string]string{".apm/instructions/o.instructions.md": "changed\n"})
		}, args("compile"), false},
		{"marketplace add", withLocalMarketplace, args("marketplace", "add", "./mk", "--name", "mk"), false},
		{"marketplace add to the project", withHomeMarketplace, args("marketplace", "add", "~/mk", "--scope", "project"), false},
		{"marketplace remove", after(withLocalMarketplace, "marketplace", "add", "./mk", "--name", "mk"), args("marketplace", "remove", "mk", "-y"), false},
		{"install from a marketplace", after(withLocalMarketplace, "marketplace", "add", "./mk", "--name", "mk"), args("install", "pk@mk"), false},
		{"marketplace migrate", func(p *dryRunProject) {
			p.write(map[string]string{"apm.yml": interruptHead, "marketplace.yml": "name: mk\nowner:\n  name: o\npackages:\n  - name: a\n    source: ./lib/a\n    version: 1.0.0\n"})
		}, args("marketplace", "migrate", "-y"), false},
		{"marketplace init", bare, args("marketplace", "init"), false},
		{"marketplace package set", withPack, args("marketplace", "package", "set", "a", "--version", "1.1.0"), false},
		{"experimental enable", withNothingWritten, args("experimental", "enable", "registries"), false},
	}
}

func withNothingWritten(*dryRunProject) {}

func (p *dryRunProject) start(mode string, args ...string) (cmd *exec.Cmd, stopped chan struct{}, out *bytes.Buffer) {
	p.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		p.t.Fatal(err)
	}
	cmd, stopped, out = exec.Command(exe, args...), make(chan struct{}), &bytes.Buffer{}
	cmd.Dir = p.dir
	cmd.Env = append(isolatedEnv(p.home, p.env...), childProcessEnv+"="+mode)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = time.Second
	inOwnGroup(cmd)
	if err := cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	go func() {
		_ = cmd.Wait()
		close(stopped)
	}()
	p.t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-stopped
	})
	return cmd, stopped, out
}

func (p *dryRunProject) interruptedAt(limit time.Duration, at, how string, args ...string) (code int, text string) {
	p.t.Helper()
	env := p.env
	p.env = append(env[:len(env):len(env)], childInterruptEnv+"="+at, childInterruptEnv+"_HOW="+how)
	cmd, stopped, out := p.start(childAsShipped, args...)
	p.env = env
	endsWithin(p.t, limit, strings.Join(args, " "), stopped)
	return cmd.ProcessState.ExitCode(), out.String()
}

func sameResult(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	for path, text := range want {
		if have, ok := got[path]; !ok || have != text {
			t.Errorf("%s: %s is %q, want %q", what, path, have, text)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			t.Errorf("%s made %s", what, path)
		}
	}
}

func TestInterrupt_WhileACommandWrites(t *testing.T) {
	t.Parallel()
	const late = "Interrupted too late to stop: the command has finished, and nothing is left half done"
	for _, tc := range interruptedWrites() {
		for how := range interruptions {
			t.Run(tc.name+"/"+how, func(t *testing.T) {
				t.Parallel()
				whole := newDryRunProject(t, nil)
				tc.setup(whole)
				whole.must(tc.args...)
				want := whole.result()

				p := newDryRunProject(t, nil)
				tc.setup(p)
				before := p.result()
				code, text := p.interruptedAt(stopLimit, "start", how, tc.args...)
				p.noTemporaryFiles("an interrupt at the start")
				if code != 130 {
					t.Errorf("an interrupt at the start: exit = %d, want 130\n%s", code, text)
				}
				sameResult(t, "an interrupt before the first write", withoutLock(p.result()), withoutLock(before))
				if strings.Contains(text, late) {
					t.Errorf("a command that stopped says that it finished:\n%s", text)
				}
				limit := finishLimit
				if tc.stops {
					limit = stopLimit
				}
				code, text = p.interruptedAt(limit, "write", how, tc.args...)
				p.noTemporaryFiles("an interrupt while it writes")
				if tc.stops {
					if code != 130 || strings.Contains(text, late) || strings.Contains(text, " + ") {
						t.Errorf("a stop before the first skill: exit = %d, want 130 and no result\n%s", code, text)
					}
					sameResult(t, "a command that stopped before the first skill", withoutLock(p.result()), withoutLock(before))
					return
				}
				if code != 130 || !strings.Contains(text, late) {
					t.Errorf("an interrupt while it writes: exit = %d, want 130 and the line that it finished\n%s", code, text)
				}
				sameResult(t, "a command that was interrupted while it wrote", p.result(), want)
			})
		}
	}
}

func TestInterrupt_BetweenSkillsListsTheFinishedOnes(t *testing.T) {
	t.Parallel()
	for how := range interruptions {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			p := newDryRunProject(t, nil)
			withLinkedAndCopiedSkills(p)
			p.write(map[string]string{"yy/SKILL.md": "---\nname: yy\ndescription: d\n---\nx\n"})
			p.must("global", "install", "./yy", "--target", "claude")
			p.write(map[string]string{"yy/ref/a.md": "changed\n", "zz/ref/a.md": "changed\n"})
			code, text := p.interruptedAt(finishLimit, "write", how, "global", "upgrade", "--all")
			if code != 130 || !strings.Contains(text, " i aa: skipped") || !strings.Contains(text, " + yy: ") || strings.Contains(text, "zz") {
				t.Errorf("exit = %d, want 130, the skipped aa, the finished yy and nothing of zz:\n%s", code, text)
			}
			if got := readTestFile(t, filepath.Join(p.home, ".claude", "skills", "zz", "ref", "a.md")); got != "a\n" {
				t.Errorf("zz was upgraded after the interrupt: %q", got)
			}
		})
	}
}

func TestInterrupt_WhenAFileCannotBeWritten(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes read-only files")
	}
	const failed = "1 file could not be written:\n  - .claude/agents/a.md: "
	setup := func(p *dryRunProject) {
		withInstalled(p)
		p.write(map[string]string{"lib/a/.apm/agents/a.agent.md": "---\nname: a\ndescription: d\n---\nchanged\n"})
		if err := os.Chmod(filepath.Join(p.dir, ".claude", "agents", "a.md"), 0o444); err != nil {
			p.t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"install"}, {"update"}, {"update", "--dry-run"}} {
		for how := range interruptions {
			t.Run(strings.Join(args, " ")+"/"+how, func(t *testing.T) {
				t.Parallel()
				whole, p := newDryRunProject(t, nil), newDryRunProject(t, nil)
				setup(whole)
				setup(p)
				if res := whole.run(args...); res.code != 1 || !strings.Contains(res.text(), failed) {
					t.Fatalf("exit = %d, want 1 and the file\n%s", res.code, res.text())
				}
				before := p.result()
				code, text := p.interruptedAt(stopLimit, "start", how, args...)
				if code != 130 || strings.Contains(text, "could not be written") {
					t.Errorf("an interrupt at the start: exit = %d, want 130 and no file that could not be written\n%s", code, text)
				}
				sameResult(t, "an interrupt before the first write", p.result(), before)
				if len(args) > 1 {
					return
				}
				code, text = p.interruptedAt(finishLimit, "write", how, args...)
				if code != 130 || !strings.Contains(text, failed) || strings.Contains(text, "Interrupted too late") {
					t.Errorf("an interrupt while it writes: exit = %d, want 130 and the file that could not be written\n%s", code, text)
				}
				sameResult(t, "a command that was interrupted while it wrote", p.result(), whole.result())
				p.noTemporaryFiles("an interrupt while it writes")
			})
		}
	}
}

func withoutLock(files map[string]string) map[string]string {
	files = maps.Clone(files)
	for _, path := range []string{"home/.apm/global/state.lock", "home/.apm/global", "home/.apm"} {
		delete(files, path)
	}
	return files
}

func TestInterrupt_SecondEndsAtOnce(t *testing.T) {
	t.Parallel()
	for how := range interruptions {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			p := newDryRunProject(t, nil)
			withDeps("  apm:\n    - ./lib/a\n")(p, "")
			start := time.Now()
			code, text := p.interruptedAt(stopLimit, "write twice", how, "install")
			if took := time.Since(start); code != 130 || took > 15*time.Second {
				t.Errorf("exit = %d after %s, want 130 at once\n%s", code, took, text)
			}
		})
	}
}

func TestInterrupt_JSONKeepsStdoutWhole(t *testing.T) {
	t.Parallel()
	how := "ctrl-break"
	if runtime.GOOS != "windows" {
		how = "interrupt"
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		setup func(p *dryRunProject)
		args  []string
	}{
		{withPack, []string{"pack", "--json"}},
		{withoutSkillLinks, []string{"global", "doctor", "--fix", "--json"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			t.Parallel()
			p := newDryRunProject(t, nil)
			tc.setup(p)
			p.env = append(p.env, childInterruptEnv+"=write", childInterruptEnv+"_HOW="+how)
			cmd := exec.Command(exe, tc.args...)
			cmd.Dir, cmd.Env = p.dir, append(isolatedEnv(p.home, p.env...), childProcessEnv+"="+childAsShipped)
			var stdout, stderr strings.Builder
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			inOwnGroup(cmd)
			_ = cmd.Run()
			if code := cmd.ProcessState.ExitCode(); code != 130 || !json.Valid([]byte(stdout.String())) || !strings.Contains(stderr.String(), "Interrupted too late") {
				t.Errorf("exit = %d, want 130, a whole JSON document and the line that it finished\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestInterrupt_AfterARegistryPackageWasExtracted(t *testing.T) {
	t.Parallel()
	archive := buildRegistryFixture(t)
	for how, interrupt := range interruptions {
		for _, command := range []string{"install", "update"} {
			t.Run(command+"/"+how, func(t *testing.T) {
				t.Parallel()
				reached, release := make(chan struct{}, 4), make(chan struct{})
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case strings.Contains(r.URL.Path, "other"):
						reached <- struct{}{}
						select {
						case <-r.Context().Done():
						case <-release:
						}
					case strings.HasSuffix(r.URL.Path, "/versions"):
						fmt.Fprintf(w, `{"package":"acme/sample","versions":[{"version":"1.0.0","digest":"sha256:%x"}]}`, sha256.Sum256(archive))
					default:
						_, _ = w.Write(archive)
					}
				}))
				t.Cleanup(srv.Close)
				t.Cleanup(func() { close(release) })
				p := newDryRunProject(t, nil)
				p.inHome(".apm/config.json", `{"experimental":{"registries":true}}`)
				p.write(map[string]string{"apm.yml": interruptHead + "registries:\n  local:\n    url: " + srv.URL + "\n    insecure: true\n  default: local\ndependencies:\n  apm:\n    - id: acme/sample\n      version: 1.0.0\n    - id: acme/other\n      version: 1.0.0\n"})
				before := p.state()
				cmd, stopped, out := p.start(childAsShipped, command)
				select {
				case <-reached:
				case <-stopped:
					t.Fatalf("%s ended before it waited:\n%s", command, out.String())
				}
				p.waitForTemp("proj/apm_modules/acme/sample/apm.yml")
				if err := interrupt(cmd); err != nil {
					t.Fatal(err)
				}
				endsSoon(t, command, stopped)
				if code := cmd.ProcessState.ExitCode(); code != 130 {
					t.Errorf("exit = %d, want 130\n%s", code, out.String())
				}
				p.sameState(command, before)
				p.noTemporaryFiles(command)
			})
		}
	}
}

func (p *dryRunProject) recordRef(marketplace, plugin, ref string) {
	p.t.Helper()
	var registry struct {
		Marketplaces []struct {
			Name string
			Path *string
		}
	}
	if err := json.Unmarshal([]byte(readTestFile(p.t, filepath.Join(p.home, ".apm", "marketplaces.json"))), &registry); err != nil {
		p.t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(filepath.Join(p.dir, marketplace))
	if err != nil {
		p.t.Fatal(err)
	}
	for _, m := range registry.Marketplaces {
		if m.Name == marketplace {
			path := "marketplace.json"
			if m.Path != nil {
				path = *m.Path
			}
			pins, err := json.Marshal(map[string]string{"local:" + dir + ":" + path + "#" + plugin: ref})
			if err != nil {
				p.t.Fatal(err)
			}
			p.inHome(".apm/cache/marketplace/version-pins.json", string(pins))
			return
		}
	}
	p.t.Fatalf("%s is not registered", marketplace)
}

func TestInterrupt_BeforeTheFirstWriteKeepsTheMarketplacePins(t *testing.T) {
	t.Parallel()
	const dep = "dependencies:\n  apm:\n    - name: pk\n      marketplace: mk\n"
	for name, tc := range map[string]struct {
		manifest string
		args     []string
	}{
		"install of a plugin":   {interruptHead, []string{"install", "pk@mk"}},
		"install":               {interruptHead + dep, []string{"install"}},
		"update":                {interruptHead + dep, []string{"update"}},
		"uninstall of a plugin": {interruptHead + "dependencies:\n  apm:\n    - o/r#main\n", []string{"uninstall", "pk@mk"}},
	} {
		for how, interrupt := range interruptions {
			for _, recorded := range []string{"", "v0"} {
				t.Run(name+"/"+how+"/"+recorded, func(t *testing.T) {
					t.Parallel()
					srv := newSilentServer(t)
					p := newDryRunProject(t, map[string]string{
						"mk/.claude-plugin/marketplace.json": `{"name":"mk","owner":{"name":"o"},"plugins":[{"name":"pk","version":"1.0.0","source":{"source":"github","repo":"o/r","ref":"main"}}]}`,
						"apm.yml":                            tc.manifest,
					})
					p.must("marketplace", "add", "./mk", "--name", "mk")
					registry := filepath.Join(p.home, ".apm", "marketplaces.json")
					text := readTestFile(t, registry)
					end := strings.LastIndex(text, "]")
					writeTestFile(t, registry, text[:end]+`,{"name":"mk2","url":"https://`+srv.Addr().String()+`/o/mk2.git","ref":"main"}`+text[end:])
					if recorded != "" {
						p.recordRef("mk", "pk/1.0.0", recorded)
					}
					before := p.state()
					cmd, stopped, out := p.runUntilReached(srv, childAsShipped, tc.args...)
					if err := interrupt(cmd); err != nil {
						t.Fatal(err)
					}
					endsSoon(t, name, stopped)
					if code := cmd.ProcessState.ExitCode(); code != 130 {
						t.Errorf("exit = %d, want 130\n%s", code, out.String())
					}
					if warned := strings.Contains(out.String(), refChanged); warned != (recorded != "" && tc.args[0] != "uninstall") {
						t.Errorf("the interrupted command warned: %v\n%s", warned, out.String())
					}
					p.sameState(name, before)
					p.noTemporaryFiles(name)
				})
			}
		}
	}
}

func TestInterrupt_InAPrompt(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("no terminal runner")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	send := map[string]func(p *dryRunProject) termStep{
		"ctrl-c": func(*dryRunProject) termStep { return termStep{wait: "Author", send: keyCtrlC} },
	}
	for how := range interruptions {
		send[how] = func(p *dryRunProject) termStep {
			file := filepath.Join(p.home, "interrupt")
			p.env = append(p.env, childInterruptEnv+"=file", childInterruptEnv+"_HOW="+how+" in a console", childInterruptEnv+"_FILE="+file)
			return termStep{wait: "Author", send: makeFile + file}
		}
	}
	for how, step := range send {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			p := newDryRunProject(t, map[string]string{"apm.yml": interruptHead})
			s := step(p)
			env := append(isolatedEnv(p.home, p.env...), childProcessEnv+"="+childAsShipped)
			raw, code, err := runInTerminal(termCommand{exe: exe, dir: p.dir, args: []string{"init", "sub"}, env: env, script: []termStep{s}})
			if err != nil {
				t.Fatal(err)
			}
			screen := renderPlain(raw)
			if code != 130 || strings.Contains(screen, " x ") || strings.Contains(screen, "interrupted") {
				t.Errorf("exit = %d, want 130 and no error line\n%s", code, screen)
			}
			if left, _ := filepath.Glob(filepath.Join(p.dir, "sub", "*")); len(left) > 0 {
				t.Errorf("the aborted init left %q", left)
			}
			p.noTemporaryFiles("an aborted init")
		})
	}
}
