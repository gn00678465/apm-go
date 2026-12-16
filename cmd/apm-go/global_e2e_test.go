package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

type binaryHome struct {
	*globalEnv
	bin string
}

func (b binaryHome) exec(args ...string) (string, int) {
	b.t.Helper()
	cmd := exec.Command(b.bin, args...)
	cmd.Dir = b.t.TempDir()
	env := make([]string, 0, len(os.Environ())+3)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "HOME", "USERPROFILE", "NO_COLOR":
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, "HOME="+b.home, "USERPROFILE="+b.home, "NO_COLOR=1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out.String(), 0
	case errors.As(err, &exit):
		return out.String(), exit.ExitCode()
	}
	b.t.Fatalf("%v: %v", args, err)
	return "", -1
}

func (b binaryHome) want(code int, args ...string) string {
	b.t.Helper()
	out, got := b.exec(args...)
	if got != code {
		b.t.Fatalf("apm-go %s: exit %d, want %d\n%s", strings.Join(args, " "), got, code, out)
	}
	return out
}

func (b binaryHome) ledgerOnDisk() (string, string) {
	b.t.Helper()
	cfg, err := os.ReadFile(b.paths().ConfigFile())
	if err != nil {
		b.t.Fatal(err)
	}
	st, err := os.ReadFile(b.paths().StateFile())
	if err != nil {
		b.t.Fatal(err)
	}
	return string(cfg), string(st)
}

func buildApmGoForE2E(t *testing.T) string {
	t.Helper()
	name := "apm-go"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	out := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("go", "build", "-o", out, ".")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, output)
	}
	return out
}

func TestGlobalE2E_Binary(t *testing.T) {
	bin := buildApmGoForE2E(t)
	home := func(t *testing.T) binaryHome { return binaryHome{globalEnv: newGlobalEnv(t), bin: bin} }

	t.Run("local-copy lifecycle", func(t *testing.T) {
		b := home(t)
		src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1"), "notes/a.md": "a\n"})

		b.want(0, "global", "install", src, "--tag", "e2e")
		for _, target := range allGlobalTargets {
			b.assertSkill(target, "demo", skillDoc("demo", "v1"))
		}
		cfg, st := b.ledgerOnDisk()
		if !strings.Contains(cfg, "type: local-copy") || !strings.Contains(cfg, "tags: [e2e]") || !strings.Contains(st, `"active_rev": "sha256-`) {
			t.Errorf("ledger after install:\n%s\n%s", cfg, st)
		}
		first := b.state().Skills["demo"].ActiveRev
		b.assertNoJunctionOnAntigravity()

		var listed globalListOutput
		if err := json.Unmarshal([]byte(b.want(0, "global", "list", "--json")), &listed); err != nil {
			t.Fatal(err)
		}
		if len(listed.Skills) != 1 || len(listed.Skills[0].Targets) != 3 || listed.Skills[0].ActiveRev != first {
			t.Errorf("list --json = %+v", listed)
		}

		writeTestFile(t, filepath.Join(src, "SKILL.md"), skillDoc("demo", "v2"))
		if out := b.want(0, "global", "upgrade", "--check", "--all"); !strings.Contains(out, "update available") {
			t.Errorf("upgrade --check = %q", out)
		}
		if b.state().Skills["demo"].ActiveRev != first {
			t.Error("--check changed the active revision")
		}
		b.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))

		b.want(0, "global", "upgrade", "demo")
		second := b.state().Skills["demo"].ActiveRev
		for _, target := range allGlobalTargets {
			b.assertSkill(target, "demo", skillDoc("demo", "v2"))
		}
		if _, err := os.Stat(b.paths().ObjectDir("demo", first)); err != nil {
			t.Errorf("upgrade touched the old object: %v", err)
		}

		b.want(0, "global", "rollback", "demo")
		b.assertSkill(projector.TargetAntigravity, "demo", skillDoc("demo", "v1"))
		b.want(0, "global", "rollback", "demo", "--rev", string(second))
		b.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v2"))

		b.want(0, "global", "disable", "demo", "--target", "codex")
		b.assertNoSkill(projector.TargetCodex, "demo")
		if cfg := b.config(); slices.Contains(cfg.Targets[projector.TargetCodex].Skills, "demo") || !slices.Contains(cfg.Targets[projector.TargetClaude].Skills, "demo") {
			t.Errorf("config after disable: %+v", cfg.Targets)
		}
		b.want(0, "global", "enable", "demo", "--target", "codex")
		b.assertSkill(projector.TargetCodex, "demo", skillDoc("demo", "v2"))

		if err := os.RemoveAll(b.skillPath(projector.TargetClaude, "demo")); err != nil {
			t.Fatal(err)
		}
		if out := b.want(1, "global", "doctor"); !strings.Contains(out, "missing-projection") {
			t.Errorf("doctor = %q", out)
		}
		b.want(0, "global", "doctor", "--fix")
		b.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v2"))
		b.want(0, "global", "doctor")

		if out := b.want(0, "global", "gc", "--keep", "0", "--dry-run"); !strings.Contains(out, "Would remove demo revision") {
			t.Errorf("gc --dry-run = %q", out)
		}
		b.want(0, "global", "gc", "--keep", "0")
		if _, err := os.Stat(b.paths().ObjectDir("demo", first)); !os.IsNotExist(err) {
			t.Errorf("gc kept the old object (err %v)", err)
		}

		b.want(0, "global", "uninstall", "demo")
		for _, target := range allGlobalTargets {
			b.assertNoSkill(target, "demo")
		}
		cfg, st = b.ledgerOnDisk()
		if strings.Contains(cfg, "demo") || strings.Contains(st, `"demo"`) {
			t.Errorf("ledger after uninstall:\n%s\n%s", cfg, st)
		}
		if out := b.want(0, "global", "list"); !strings.Contains(out, "No global skills installed") {
			t.Errorf("list = %q", out)
		}
	})

	t.Run("local-link lifecycle", func(t *testing.T) {
		b := home(t)
		src := writeSkillPackage(t, filepath.Join(t.TempDir(), "linked"), map[string]string{"SKILL.md": skillDoc("linked", "v1")})

		b.want(0, "global", "install", src, "--link", "--target", "claude,antigravity")
		b.assertSkill(projector.TargetClaude, "linked", skillDoc("linked", "v1"))
		b.assertSkill(projector.TargetAntigravity, "linked", skillDoc("linked", "v1"))
		b.assertNoSkill(projector.TargetCodex, "linked")
		b.assertNoJunctionOnAntigravity()
		if got := b.config().Skills["linked"].Source.Type; got != globalskill.SourceLocalLink {
			t.Errorf("source type = %s", got)
		}
		linked := true
		for k, p := range b.state().Projections {
			if k.Skill == "linked" && p.Mode == projector.ModeCopy {
				linked = false
			}
		}
		writeTestFile(t, filepath.Join(src, "SKILL.md"), skillDoc("linked", "v2"))
		if linked {
			b.assertSkill(projector.TargetClaude, "linked", skillDoc("linked", "v2"))
		}

		if out := b.want(0, "global", "upgrade", "linked"); !strings.Contains(out, "skipped") {
			t.Errorf("upgrade of a local-link = %q", out)
		}
		b.want(1, "global", "rollback", "linked")
		b.want(0, "global", "uninstall", "linked")
		b.assertNoSkill(projector.TargetClaude, "linked")
		if got := readTestFile(t, filepath.Join(src, "SKILL.md")); got != skillDoc("linked", "v2") {
			t.Errorf("uninstall touched the linked source: %q", got)
		}
	})

	t.Run("bridges", func(t *testing.T) {
		b := home(t)
		legacy := writeLegacyGlobal(t, b.home)
		src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})

		b.want(0, "install", "-g", src, "--target", "claude")
		b.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))
		writeTestFile(t, filepath.Join(src, "SKILL.md"), skillDoc("demo", "v2"))
		b.want(0, "update", "-g")
		b.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v2"))
		writeTestFile(t, filepath.Join(src, "SKILL.md"), skillDoc("demo", "v3"))
		b.want(0, "update", "--global", "demo")
		b.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v3"))
		if out := b.want(2, "update", "-g", "--dry-run"); !strings.Contains(out, "apm-go global upgrade --check") {
			t.Errorf("update -g --dry-run = %q", out)
		}
		b.want(0, "uninstall", "-g", src)
		b.assertNoSkill(projector.TargetClaude, "demo")
		assertLegacyGlobalIntact(t, b.home, legacy)
	})

	t.Run("errors change nothing", func(t *testing.T) {
		pkgs := map[string]string{
			"none":    writeSkillPackage(t, filepath.Join(t.TempDir(), "none"), map[string]string{"apm.yml": "name: p\nversion: 1.0.0\n", ".apm/agents/a.agent.md": "a\n"}),
			"several": writeSkillPackage(t, filepath.Join(t.TempDir(), "several"), map[string]string{"skills/a/SKILL.md": skillDoc("a", "a"), "skills/b/SKILL.md": skillDoc("b", "b")}),
			"one":     writeSkillPackage(t, filepath.Join(t.TempDir(), "one"), map[string]string{"SKILL.md": skillDoc("one", "x")}),
		}
		for _, tc := range []struct {
			args []string
			code int
			want string
		}{
			{[]string{"global", "install", pkgs["none"]}, 1, "has no skill"},
			{[]string{"install", "-g", pkgs["none"]}, 1, phase2Hint},
			{[]string{"global", "install", pkgs["several"]}, 1, "skills/a, skills/b"},
			{[]string{"global", "install", "plugin@market"}, 1, "marketplace reference"},
			{[]string{"install", "-g", "--mcp", "srv", "--", "npx", "srv"}, 2, phase2Hint},
			{[]string{"global", "install", pkgs["one"], "--version", "1.0.0"}, 2, "--version needs --registry"},
			{[]string{"install", "-g", pkgs["one"], pkgs["one"]}, 2, "exactly one package"},
			{[]string{"global", "enable", "one"}, 2, "--target is required"},
			{[]string{"global", "upgrade"}, 2, "name a skill or use --all"},
			{[]string{"global", "rollback", "one"}, 1, ""},
			{[]string{"uninstall", "-g", "one"}, 1, "not an installed global skill"},
		} {
			b := home(t)
			out := b.want(tc.code, tc.args...)
			if !strings.Contains(out, tc.want) {
				t.Errorf("%v = %q, want %q", tc.args, out, tc.want)
			}
			b.assertNoGlobalStore()
		}
	})

	t.Run("legacy global coexists", func(t *testing.T) {
		b := home(t)
		legacy := writeLegacyGlobal(t, b.home)
		legacySkill := filepath.Join(b.home, ".apm", "apm_modules", "acme", "old", "skills", "old")
		writeTestFile(t, filepath.Join(legacySkill, "SKILL.md"), skillDoc("old", "legacy"))
		legacy[".apm/apm_modules/acme/old/skills/old/SKILL.md"] = skillDoc("old", "legacy")
		link := b.skillPath(projector.TargetClaude, "old")
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(legacySkill, link); err != nil {
			t.Skipf("cannot make a symlink here: %v", err)
		}
		src := writeSkillPackage(t, filepath.Join(t.TempDir(), "new"), map[string]string{"SKILL.md": skillDoc("new", "v1")})

		b.want(0, "install", "-g", src)
		b.assertSkill(projector.TargetClaude, "new", skillDoc("new", "v1"))
		out := b.want(0, "global", "doctor")
		if !strings.Contains(out, legacyGlobalNote) {
			t.Errorf("doctor = %q, want the legacy note", out)
		}
		b.want(0, "global", "doctor", "--fix")
		b.want(0, "global", "uninstall", "new")
		assertLinkTarget(t, link, legacySkill)
		for rel, want := range legacy {
			if got := readTestFile(t, filepath.Join(b.home, filepath.FromSlash(rel))); got != want {
				t.Errorf("%s = %q, want it unchanged", rel, got)
			}
		}
	})
}
