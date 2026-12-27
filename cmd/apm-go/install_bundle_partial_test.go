package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func refuseWrites(t *testing.T, file string) (allow func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		return func() { f.Close() }
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	dir := filepath.Dir(file)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	return func() { os.Chmod(dir, 0o755) }
}

func TestBundleInstall_FailureInTheMiddleIsRecorded(t *testing.T) {
	t.Parallel()
	const skill = ".claude/skills/sk/SKILL.md"
	version := func(n string) map[string]string {
		return map[string]string{
			"agents/rev.agent.md": "---\nname: rev\ndescription: d\n---\nAGENT " + n + "\n",
			"skills/sk/SKILL.md":  "---\nname: sk\ndescription: d\n---\nSK " + n + "\n",
		}
	}
	b := newOwnerBox(t, nil)
	two, three := b.repack(t, "two", version("TWO")), b.repack(t, "three", version("THREE"))
	b.run(t, "install")
	b.run(t, "install", bundleArg)

	allow := refuseWrites(t, b.path(skill))
	res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, "install", two)
	allow()
	warning := " ! the bundle is installed in part: 1 file recorded in apm.lock.yaml; fix the error below and run the same command again\n x deploy local bundle: write bundle file skills/sk/SKILL.md: "
	if res.code != 1 || !strings.Contains(res.stdout, warning) {
		t.Fatalf("exit %d\n%s%s", res.code, res.stdout, res.stderr)
	}
	want := map[string]string{
		".claude/agents/rev.md": "---\nname: rev\ndescription: d\n---\nAGENT TWO\n", ".claude/commands/do.md": ownerBundleFiles[".claude/commands/do.md"],
		".claude/rules/ts.md": bundleClaudeRule, skill: ownerBundleFiles[skill], ".claude/skills/sk/ref/a.md": "REF\n",
	}
	b.checkBundle(t, "after the failure", want)
	b.run(t, "install", "--frozen")
	b.run(t, "audit")

	if out := b.run(t, "install", three); strings.Contains(out, "keeping") {
		t.Errorf("the next version takes the files for the user's:\n%s", out)
	}
	want[".claude/agents/rev.md"] = "---\nname: rev\ndescription: d\n---\nAGENT THREE\n"
	want[skill] = "---\nname: sk\ndescription: d\n---\nSK THREE\n"
	b.checkBundle(t, "the next version", want)
	b.run(t, "install", "--frozen")
}
