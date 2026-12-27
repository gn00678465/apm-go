package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func newInterruptedInstall(t *testing.T) (p *restoreProject, old, next string) {
	t.Helper()
	p = newRestoreProject(t)
	for repo, change := range map[string][2]string{
		"acme/remote": {".apm/agents/r.agent.md", testAgentFile("r", "next")},
		"acme/mono":   {"skills/x/SKILL.md", testSkillFile("x", "next")},
	} {
		dir := filepath.Join(p.dir, filepath.FromSlash(repo))
		gitCmd(t, dir, "checkout", "-q", "-b", "next")
		commitChange(t, dir, change[0], change[1])
		if repo == "acme/mono" {
			commitChange(t, dir, "prompts/p.prompt.md", "next\n")
		}
		gitCmd(t, dir, "checkout", "-q", "main")
	}
	old = p.file("apm.yml")
	next = strings.NewReplacer("#main", "#next", "version: 1.0.0\n      ", "version: 2.0.0\n      ").Replace(old)
	next = strings.TrimSuffix(next, "version: 1.0.0\n") + "version: 2.0.0\n"
	p.write(map[string]string{"apm.yml": next, "dep/.apm/agents/l.agent.md": testAgentFile("l", "next")})
	return p, old, next
}

func (p *restoreProject) interruptInstall(next string) {
	p.t.Helper()
	srv := newSilentServer(p.t)
	p.write(map[string]string{"apm.yml": next + "  mcp:\n    - io.example/demo\n"})
	lock, deployed := p.file("apm.lock.yaml"), treeSnapshot(p.t, filepath.Join(p.dir, ".claude"))
	cmd, stopped, out := p.runUntilReached(srv, childLocalRemotes, "install")
	for _, interrupt := range interruptions {
		if err := interrupt(cmd); err != nil {
			p.t.Fatal(err)
		}
		break
	}
	endsSoon(p.t, "install", stopped)
	if code := cmd.ProcessState.ExitCode(); code != 130 {
		p.t.Fatalf("install: exit %d, want 130\n%s", code, out.String())
	}
	if p.file("apm.lock.yaml") != lock {
		p.t.Error("the interrupted install changed the lock")
	}
	sameTree(p.t, "the interrupted install", treeSnapshot(p.t, filepath.Join(p.dir, ".claude")), deployed)
	for dir, text := range map[string]string{"acme/remote/.apm/agents/r.agent.md": "next", "acme/mono/skills/x/SKILL.md": "next", "acme/demo/apm.yml": "2.0.0", "_local/dep/.apm/agents/l.agent.md": "next"} {
		if !strings.Contains(p.file("apm_modules/"+dir), text) {
			p.t.Errorf("the interrupted install put %s back", dir)
		}
	}
}

func TestInterrupt_InstallAgainEndsAsOneThatWasNotInterrupted(t *testing.T) {
	t.Parallel()
	p, _, next := newInterruptedInstall(t)
	p.interruptInstall(next)
	p.write(map[string]string{"apm.yml": next})
	p.succeeds("install")
	lock, deployed, modules := p.file("apm.lock.yaml"), treeSnapshot(t, filepath.Join(p.dir, ".claude")), p.contents()

	p.remove(filepath.Join(p.dir, "apm_modules"))
	p.remove(filepath.Join(p.dir, ".claude"))
	p.remove(filepath.Join(p.dir, "apm.lock.yaml"))
	p.succeeds("install")
	if got := p.file("apm.lock.yaml"); got != lock {
		t.Errorf("the lock after an interrupted install is\n%s\nwant\n%s", lock, got)
	}
	sameTree(t, "install after an interrupted one", deployed, treeSnapshot(t, filepath.Join(p.dir, ".claude")))
	sameTree(t, "install after an interrupted one", modules, p.contents())
}

func (p *restoreProject) contents() map[string]string {
	p.t.Helper()
	files := treeSnapshot(p.t, filepath.Join(p.dir, "apm_modules"))
	for path := range files {
		if strings.Contains(path, "/.git/") {
			delete(files, path)
		}
	}
	return files
}

func TestInterrupt_FrozenInstallAfterAnInstallDeploysWhatTheLockRecords(t *testing.T) {
	t.Parallel()
	p, old, next := newInterruptedInstall(t)
	claude := filepath.Join(p.dir, ".claude")
	deployed := treeSnapshot(t, claude)
	p.interruptInstall(next)
	p.write(map[string]string{"apm.yml": old, "dep/.apm/agents/l.agent.md": testAgentFile("l", "local")})
	p.remove(claude)
	if res := p.run("install", "--frozen"); res.code != 1 || !strings.Contains(res.text(), "content-integrity violation: .claude/agents/l.md") || pathExists(claude) {
		t.Errorf("install --frozen with the changed copy of a local package: exit %d, want 1 and nothing deployed\n%s", res.code, res.text())
	}

	p.remove(filepath.Join(p.dir, "apm_modules", "_local", "dep"))
	p.succeeds("install", "--frozen")
	sameTree(t, "install --frozen", treeSnapshot(t, claude), deployed)
}
