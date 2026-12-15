package projector

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTargetRegistry_MatchesTheArchitectureTable(t *testing.T) {
	r := mustRegistry(t, testHome(t))
	want := []TargetProfile{
		{Key: "claude", DisplayName: "Claude Code", SkillsDir: ".claude/skills", DetectDirs: []string{".claude"}, AllowedModes: []Mode{"symlink", "junction", "copy"}},
		{Key: "codex", DisplayName: "Codex CLI", SkillsDir: ".codex/skills", DetectDirs: []string{".codex"}, AdditionalScanDirs: []string{".agents/skills"}, AllowedModes: []Mode{"symlink", "junction", "copy"}},
		{Key: "antigravity", DisplayName: "Antigravity CLI", SkillsDir: ".gemini/config/skills", DetectDirs: []string{".gemini/antigravity", ".gemini/antigravity-cli"}, AdditionalScanDirs: []string{".agents/skills"}, AllowedModes: []Mode{"symlink", "copy"}},
	}
	if got := r.Profiles(); !reflect.DeepEqual(got, want) {
		t.Errorf("Profiles() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestTargetRegistry_PathsComeFromTheInjectedHome(t *testing.T) {
	home := testHome(t)
	t.Setenv("HOME", filepath.Join(home, "not-this"))
	t.Setenv("USERPROFILE", filepath.Join(home, "not-this"))
	r := mustRegistry(t, home)
	cases := []struct {
		key          TargetKey
		skills       string
		detect, scan []string
	}{
		{"claude", ".claude/skills", []string{".claude"}, []string{}},
		{"codex", ".codex/skills", []string{".codex"}, []string{".agents/skills"}},
		{"antigravity", ".gemini/config/skills", []string{".gemini/antigravity", ".gemini/antigravity-cli"}, []string{".agents/skills"}},
	}
	abs := func(rels []string) []string {
		out := []string{}
		for _, r := range rels {
			out = append(out, filepath.Join(home, filepath.FromSlash(r)))
		}
		return out
	}
	for _, c := range cases {
		if got, err := r.SkillsDir(c.key); err != nil || got != filepath.Join(home, filepath.FromSlash(c.skills)) {
			t.Errorf("SkillsDir(%s) = %s, %v", c.key, got, err)
		}
		if got, _ := r.DetectDirs(c.key); !reflect.DeepEqual(got, abs(c.detect)) {
			t.Errorf("DetectDirs(%s) = %v, want %v", c.key, got, abs(c.detect))
		}
		if got, _ := r.ScanDirs(c.key); !reflect.DeepEqual(got, abs(c.scan)) {
			t.Errorf("ScanDirs(%s) = %v, want %v", c.key, got, abs(c.scan))
		}
	}
	if _, err := r.SkillsDir("cursor"); err == nil {
		t.Error("SkillsDir of an unknown target = nil error")
	}
	if _, err := NewTargetRegistry("relative/home", nil); err == nil {
		t.Error("NewTargetRegistry with a relative home = nil error")
	}
}

func TestTargetRegistry_NoTargetDeploysToTheSharedAgentsSkills(t *testing.T) {
	home := testHome(t)
	shared := filepath.Join(home, ".agents", "skills") + string(filepath.Separator)
	r := mustRegistry(t, home)
	for _, p := range r.Profiles() {
		dir, _ := r.SkillsDir(p.Key)
		if d := dir + string(filepath.Separator); strings.HasPrefix(d, shared) || strings.HasPrefix(shared, d) {
			t.Errorf("target %s deploys to %s, which overlaps %s", p.Key, dir, shared)
		}
	}
}

func TestTargetRegistry_OverrideSkillsDir(t *testing.T) {
	home := testHome(t)
	alt := filepath.Join(home, "elsewhere", "skills")
	cases := []struct {
		name     string
		override map[TargetKey]string
		target   TargetKey
		want     string
	}{
		{"absolute", map[TargetKey]string{"claude": alt}, "claude", alt},
		{"below home", map[TargetKey]string{"codex": "~/alt/skills"}, "codex", filepath.Join(home, "alt", "skills")},
		{"cleaned", map[TargetKey]string{"antigravity": alt + string(filepath.Separator) + "x" + string(filepath.Separator) + ".."}, "antigravity", alt},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := NewTargetRegistry(home, c.override)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := r.SkillsDir(c.target); err != nil || got != c.want {
				t.Errorf("SkillsDir(%s) = %s, %v; want %s", c.target, got, err, c.want)
			}
			p, _ := r.Profile(c.target)
			if p.OverrideSkillsDir != c.override[c.target] {
				t.Errorf("Profile(%s).OverrideSkillsDir = %q", c.target, p.OverrideSkillsDir)
			}
		})
	}
}

func TestTargetRegistry_OverrideRefusals(t *testing.T) {
	home := testHome(t)
	j := func(parts ...string) string { return filepath.Join(append([]string{home}, parts...)...) }
	cases := []struct {
		name     string
		override map[TargetKey]string
	}{
		{"the shared directory", map[TargetKey]string{"codex": j(".agents", "skills")}},
		{"the shared directory below ~", map[TargetKey]string{"antigravity": "~/.agents/skills"}},
		{"inside the shared directory", map[TargetKey]string{"claude": j(".agents", "skills", "mine")}},
		{"above the shared directory", map[TargetKey]string{"claude": j(".agents")}},
		{"home itself", map[TargetKey]string{"claude": "~"}},
		{"another target's default", map[TargetKey]string{"codex": j(".claude", "skills")}},
		{"inside another target's default", map[TargetKey]string{"antigravity": j(".codex", "skills", "nested")}},
		{"two overrides on one directory", map[TargetKey]string{"claude": j("one"), "codex": j("one")}},
		{"relative", map[TargetKey]string{"claude": "skills"}},
		{"unknown target", map[TargetKey]string{"cursor": j("cursor")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := NewTargetRegistry(home, c.override); err == nil {
				t.Errorf("NewTargetRegistry(%v) = nil error", c.override)
			}
		})
	}
}

func TestTargetRegistry_SkillsDirLinkedIntoTheSharedDirectoryIsRefused(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(string(kind), func(t *testing.T) {
			home := testHome(t)
			shared := filepath.Join(home, ".agents", "skills")
			if err := os.MkdirAll(shared, 0o755); err != nil {
				t.Fatal(err)
			}
			link(t, shared, filepath.Join(home, ".codex", "skills"))
			_, err := NewTargetRegistry(home, nil)
			var de *SkillsDirError
			if !errors.As(err, &de) || de.Target != TargetCodex {
				t.Errorf("NewTargetRegistry with ~/.codex/skills linked to %s = %v, want a *SkillsDirError for codex", shared, err)
			}
			viaOverride := filepath.Join(home, "linked")
			link(t, shared, viaOverride)
			if err := os.Remove(filepath.Join(home, ".codex", "skills")); err != nil {
				t.Fatal(err)
			}
			if _, err := NewTargetRegistry(home, map[TargetKey]string{"antigravity": filepath.Join(viaOverride, "x")}); err == nil {
				t.Error("an override below a link into the shared directory = nil error")
			}
		})
	}
}

func TestTargetRegistry_ProfilesAreCopies(t *testing.T) {
	r := mustRegistry(t, testHome(t))
	p := r.Profiles()
	p[2].AllowedModes[1] = ModeJunction
	q, _ := r.Profile(TargetAntigravity)
	q.AllowedModes = append(q.AllowedModes, ModeJunction)
	if got, _ := r.Profile(TargetAntigravity); !reflect.DeepEqual(got.AllowedModes, []Mode{ModeSymlink, ModeCopy}) {
		t.Errorf("antigravity AllowedModes after a caller changed its copy = %v", got.AllowedModes)
	}
}

func TestTargetRegistry_ALinkLoopOnASkillsDirFailsClosedForThatTargetAlone(t *testing.T) {
	home := testHome(t)
	makeSymlink(t, filepath.Join(home, ".claude-b"), filepath.Join(home, ".claude"))
	makeSymlink(t, filepath.Join(home, ".claude"), filepath.Join(home, ".claude-b"))
	r, err := NewTargetRegistry(home, nil)
	if err != nil {
		t.Fatalf("NewTargetRegistry with ~/.claude in a link loop: %v", err)
	}
	src := filepath.Join(home, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := NewDriver(r, func() bool { return false })
	var de *SkillsDirError
	if _, err := d.Project(Request{Target: TargetClaude, Name: "demo", Source: src, Policy: NoClobber{}}); !errors.As(err, &de) || de.Target != TargetClaude {
		t.Errorf("Project on claude through the loop = %v, want a *SkillsDirError for claude", err)
	}
	if _, err := d.Project(Request{Target: TargetCodex, Name: "demo", Source: src, Policy: NoClobber{}}); err != nil {
		t.Errorf("Project on codex next to claude's loop: %v", err)
	}
}
