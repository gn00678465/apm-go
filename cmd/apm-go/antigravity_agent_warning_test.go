package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var agyAgentSources = map[string]string{
	"full":   "---\nname: %s\ndescription: both fields\n---\nbody\n",
	"noname": "---\ndescription: no name\n---\nbody\n",
	"nodesc": "---\nname: %s\n---\nbody\n",
	"nofm":   "no frontmatter\n",
}

func writeAgyAgents(t *testing.T, dir, agentsDir, prefix string) {
	t.Helper()
	for kind, content := range agyAgentSources {
		name := prefix + kind
		writeCompileFile(t, dir, agentsDir+"/"+name+".agent.md", strings.ReplaceAll(content, "%s", name))
	}
}

func TestInstall_AntigravityAgentFrontmatterWarnings(t *testing.T) {
	t.Setenv("APM_CONFIG_DIR", t.TempDir())
	setTestHome(t, t.TempDir())
	dir := chdirTemp(t)
	writeCompileFile(t, dir, "dep/apm.yml", "name: depname\nversion: 1.0.0\n")
	writeAgyAgents(t, dir, "dep/.apm/agents", "d-")
	writeAgyAgents(t, dir, ".apm/agents", "p-")
	writeCompileFile(t, dir, "apm.yml", "name: proj\nversion: 1.0.0\ntargets: [antigravity]\ndependencies:\n  apm:\n    - ./dep\n")

	want := " > Installing dependencies from apm.yml...\n" +
		" > Resolving ./dep...\n" +
		" i Targets: antigravity  (source: apm.yml)\n" +
		"   + ./dep (local)\n" +
		"  |-- 5 file(s) integrated -> .agents/plugins/dep/agents/d-full/\n" +
		"   + <project root> (local)\n" +
		"  |-- 4 file(s) integrated -> .agents/agents/p-full/\n" +
		" i Added apm_modules/ to .gitignore\n" +
		"   ! [depname] Antigravity agent 'depname/d-nodesc.agent.md' has no description in its frontmatter; Antigravity CLI will not load this agent. Fix: add 'description' to the frontmatter.\n" +
		"   ! [depname] Antigravity agent 'depname/d-nofm.agent.md' has no frontmatter; Antigravity CLI will not load this agent. Fix: start the file with frontmatter that sets 'name' and 'description'.\n" +
		"   ! [depname] Antigravity agent 'depname/d-noname.agent.md' has no name in its frontmatter; Antigravity CLI will not load this agent. Fix: add 'name' to the frontmatter.\n" +
		"   ! [_local] Antigravity agent '_local/p-nodesc.agent.md' has no description in its frontmatter; Antigravity CLI will not load this agent. Fix: add 'description' to the frontmatter.\n" +
		"   ! [_local] Antigravity agent '_local/p-nofm.agent.md' has no frontmatter; Antigravity CLI will not load this agent. Fix: start the file with frontmatter that sets 'name' and 'description'.\n" +
		"   ! [_local] Antigravity agent '_local/p-noname.agent.md' has no name in its frontmatter; Antigravity CLI will not load this agent. Fix: add 'name' to the frontmatter.\n" +
		" + Installed 2 APM dependencies in <DUR>.\n"
	if got := mustRunCLI(t, "install"); got != want {
		t.Errorf("install:\n%s\nwant:\n%s", got, want)
	}

	for kind, content := range agyAgentSources {
		for _, c := range []struct{ prefix, deployed string }{
			{"p-", ".agents/agents/p-" + kind + "/agent.md"},
			{"d-", ".agents/plugins/dep/agents/d-" + kind + "/agent.md"},
		} {
			got, err := os.ReadFile(filepath.Join(dir, c.deployed))
			if err != nil {
				t.Fatal(err)
			}
			if src := strings.ReplaceAll(content, "%s", c.prefix+kind); string(got) != src {
				t.Errorf("%s = %q, want the source's bytes %q", c.deployed, got, src)
			}
		}
	}

	if got := mustRunCLI(t, "install"); strings.Contains(got, "Antigravity agent") {
		t.Errorf("repeat install warns about adopted agents:\n%s", got)
	}
}

func TestInstall_AntigravityAgentFrontmatterWarnings_NotGlobal(t *testing.T) {
	t.Setenv("APM_CONFIG_DIR", t.TempDir())
	home := t.TempDir()
	setTestHome(t, home)
	chdirTemp(t)
	writeCompileFile(t, home, ".apm/apm.yml", "name: g\nversion: 1.0.0\ntargets: [antigravity]\n")
	writeAgyAgents(t, home, ".apm/.apm/agents", "g-")
	got := mustRunCLI(t, "install", "-g")
	if strings.Contains(got, "Antigravity agent") || !strings.Contains(got, "4 file(s) integrated") {
		t.Errorf("install -g:\n%s\nwant the agents deployed and no frontmatter warning", got)
	}
}

func TestInstall_AntigravityAgentFrontmatterWarnings_CRLFSource(t *testing.T) {
	t.Setenv("APM_CONFIG_DIR", t.TempDir())
	setTestHome(t, t.TempDir())
	dir := chdirTemp(t)
	writeCompileFile(t, dir, "dep/apm.yml", "name: depname\nversion: 1.0.0\n")
	writeCompileFile(t, dir, "dep/.apm/agents/crlf.agent.md", "---\r\nname: crlf\r\ndescription: |+\r\n  \r\n---\r\nbody\r\n")
	writeCompileFile(t, dir, "dep/.apm/agents/cr.agent.md", "---\rname: cr\rdescription: |+\r  \r---\rbody\r")
	writeCompileFile(t, dir, "dep/.apm/agents/ok.agent.md", "---\r\nname: ok\r\ndescription: d\r\n---\r\nbody\r\n")
	writeCompileFile(t, dir, ".apm/agents/own.agent.md", "---\r\nname: own\r\ndescription: |+\r\n  \r\n---\r\nbody\r\n")
	writeCompileFile(t, dir, "apm.yml", "name: proj\nversion: 1.0.0\ntargets: [antigravity]\ndependencies:\n  apm:\n    - ./dep\n")

	want := " > Installing dependencies from apm.yml...\n" +
		" > Resolving ./dep...\n" +
		" i Targets: antigravity  (source: apm.yml)\n" +
		"   + ./dep (local)\n" +
		"  |-- 4 file(s) integrated -> .agents/plugins/dep/agents/cr/\n" +
		"   + <project root> (local)\n" +
		"  |-- 1 file(s) integrated -> .agents/agents/own/\n" +
		" i Added apm_modules/ to .gitignore\n" +
		"   ! [depname] Antigravity agent 'depname/cr.agent.md' has no description in its frontmatter; Antigravity CLI will not load this agent. Fix: add 'description' to the frontmatter.\n" +
		"   ! [depname] Antigravity agent 'depname/crlf.agent.md' has no description in its frontmatter; Antigravity CLI will not load this agent. Fix: add 'description' to the frontmatter.\n" +
		"   ! [_local] Antigravity agent '_local/own.agent.md' has no description in its frontmatter; Antigravity CLI will not load this agent. Fix: add 'description' to the frontmatter.\n" +
		" + Installed 2 APM dependencies in <DUR>.\n"
	if got := mustRunCLI(t, "install"); got != want {
		t.Errorf("install:\n%s\nwant:\n%s", got, want)
	}
	for deployed, content := range map[string]string{
		".agents/plugins/dep/agents/crlf/agent.md": "---\nname: crlf\ndescription: |+\n  \n---\nbody\n",
		".agents/plugins/dep/agents/cr/agent.md":   "---\nname: cr\ndescription: |+\n  \n---\nbody\n",
		".agents/agents/own/agent.md":              "---\nname: own\ndescription: |+\n  \n---\nbody\n",
	} {
		got, err := os.ReadFile(filepath.Join(dir, deployed))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != content {
			t.Errorf("%s = %q, want %q", deployed, got, content)
		}
	}
}
