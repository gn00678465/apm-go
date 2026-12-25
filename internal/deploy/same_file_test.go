package deploy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSameFile(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{".claude/agents/rev.md", ".claude/agents/other.md"} {
		abs := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte("same\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := os.Stat(filepath.Join(root, ".CLAUDE"))
	folds := err == nil
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{".claude/agents/rev.md", ".claude/agents/rev.md", true},
		{".claude/agents/gone.md", ".claude/agents/gone.md", true},
		{".claude/agents/rev.md", ".claude/agents/REV.md", folds},
		{".claude/agents/rev.md", ".claude/AGENTS/rev.md", folds},
		{".claude/agents/rev.md", ".claude/agents/other.md", false},
		{".claude/agents/gone.md", ".claude/agents/GONE.md", false},
	} {
		if got := SameFile(root, tt.a, tt.b); got != tt.want {
			t.Errorf("SameFile(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestSameFile_TwoFilesWhoseNamesDifferInCase(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.md", "A.md"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("same\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := SameFile(root, "a.md", "A.md"), len(entries) == 1; got != want {
		t.Errorf("SameFile = %v with %d files on disk", got, len(entries))
	}
}

func TestNamesMCPConfig(t *testing.T) {
	for _, f := range MCPConfigPaths() {
		for _, name := range []string{f, strings.ToUpper(f)} {
			if !NamesMCPConfig(name) {
				t.Errorf("%s is no MCP config", name)
			}
		}
	}
	for _, f := range []string{".codex/other.toml", "config.toml", ".codex/sub/config.toml"} {
		if NamesMCPConfig(f) {
			t.Errorf("%s is an MCP config", f)
		}
	}
}
