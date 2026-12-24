package gitops

import (
	"context"
	"errors"
	"strings"
	"testing"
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

func TestUseContext_CancelledAsksNoRemote(t *testing.T) {
	_, ref, _, _ := latestProject(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(UseContext(ctx))
	if _, err := latestCommit(ref.RepoURL, "main", false); err != nil {
		t.Fatalf("before the cancel: %v", err)
	}
	cancel()
	if _, err := latestCommit(ref.RepoURL, "main", false); err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Errorf("after the cancel: %v, want %v", err, context.Canceled)
	}
}
