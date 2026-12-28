package gitops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestBeginWrite(t *testing.T) {
	if err := BeginWrite(); err != nil || Writing() || Interrupted() != nil {
		t.Errorf("without a run: BeginWrite = %v, Writing = %v, Interrupted = %v", err, Writing(), Interrupted())
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(UseContext(ctx))
	if err := BeginWrite(); err != nil || !Writing() {
		t.Fatalf("before the interrupt: BeginWrite = %v, Writing = %v", err, Writing())
	}
	cancel()
	if err := BeginWrite(); err != nil || !errors.Is(Interrupted(), ErrInterrupted) {
		t.Errorf("an interrupt after the first write: BeginWrite = %v, want nil; Interrupted = %v", err, Interrupted())
	}
	restore := UseContext(ctx)
	defer restore()
	if err := BeginWrite(); !errors.Is(err, ErrInterrupted) || Writing() {
		t.Errorf("an interrupt before the first write: BeginWrite = %v, Writing = %v", err, Writing())
	}
}

func TestRemoveTemp_WaitsForAnOpenFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scratch")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "open"))
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { f.Close() })
	if err := RemoveTemp(dir); err != nil {
		t.Errorf("RemoveTemp = %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the directory is still there: %v", err)
	}
}
