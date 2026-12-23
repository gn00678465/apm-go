package gitops

import (
	"context"
	"errors"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func TestUseContext_CancelledRunsNoGit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	restore := UseContext(ctx)
	t.Cleanup(restore)
	if err := gitCommand("--version").Run(); err != nil {
		t.Fatalf("git --version before the cancel: %v", err)
	}
	cancel()
	if err := gitCommand("--version").Run(); !errors.Is(err, context.Canceled) {
		t.Errorf("git --version after the cancel: %v, want %v", err, context.Canceled)
	}
	if err := cloneCommandFor("https://example.com/r.git", false, "--version").Run(); !errors.Is(err, context.Canceled) {
		t.Errorf("a remote command after the cancel: %v, want %v", err, context.Canceled)
	}
	restore()
	if err := gitCommand("--version").Run(); err != nil {
		t.Errorf("git --version after the restore: %v", err)
	}
}

func TestReusable_KeepNeedsNoCheckout(t *testing.T) {
	ref := &manifest.DependencyReference{RepoURL: "o/r"}
	if !Reusable(t.TempDir(), ref, "main", Pin{Keep: true}) {
		t.Error("a pin with Keep should take the directory as it is")
	}
	if Reusable(t.TempDir(), ref, "main", Pin{}) {
		t.Error("a directory that is no checkout should not be reusable without Keep")
	}
}
