//go:build !windows

package compile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func TestRun_KeepsAnAgentsMDItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	dir := projectWithInstruction(t)
	mkFile(t, dir, "AGENTS.md", v044AgentsMD)
	path := filepath.Join(dir, "AGENTS.md")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}

	result, err := Run(dir, &manifest.Manifest{}, lockOf(dir), writes)
	if err != nil {
		t.Fatal(err)
	}

	if result.Wrote || result.Kept == nil || result.Kept.Reason != KeptUnreadable {
		t.Errorf("result = %+v, want kept as unreadable", result)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != v044AgentsMD {
		t.Errorf("AGENTS.md = %q", data)
	}
}
