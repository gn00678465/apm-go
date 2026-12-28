package compile

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func TestRun_KeepsAJunctionAtAgentsMD(t *testing.T) {
	dir := projectWithInstruction(t)
	target := t.TempDir()
	mkFile(t, target, "mine.md", "Mine.\n")
	link := filepath.Join(dir, "AGENTS.md")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, out)
	}

	result, err := Run(dir, &manifest.Manifest{}, lockOf(dir), writes)
	if err != nil {
		t.Fatal(err)
	}

	if result.Wrote || result.Kept == nil || result.Kept.Reason != KeptSymlink {
		t.Errorf("result = %+v, want kept as a symlink", result)
	}
	if data, err := os.ReadFile(filepath.Join(link, "mine.md")); err != nil || string(data) != "Mine.\n" {
		t.Errorf("mine.md through the junction = %q (%v)", data, err)
	}
}
