package authoring

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/gitops"
)

func TestApplyPackageUpdates_Interrupted(t *testing.T) {
	const content = "name: demo\nversion: 1.0.0\nmarketplace:\n  owner:\n    name: o\n  packages:\n    - name: a\n      source: o/a\n      ref: old\n"
	for name, dryRun := range map[string]bool{"dry run": true, "write": false} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "apm.yml")
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, _, err := LoadAuthoringConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			updates := []PackageUpdate{{Package: cfg.Packages[0], Action: UpdateApply, NewRef: "new"}}
			if err := ApplyPackageUpdates(dir, updates, true); err != nil {
				t.Fatalf("without an interrupt: %v", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(gitops.UseContext(ctx))
			cancel()
			if err := ApplyPackageUpdates(dir, updates, dryRun); !errors.Is(err, gitops.ErrInterrupted) {
				t.Errorf("an interrupted update = %v, want ErrInterrupted", err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != content {
				t.Errorf("an interrupted update left %q (%v)", got, err)
			}
		})
	}
}

func TestFetchRefIntoScratch_InterruptedLeavesNoScratch(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	orig := scratchTempRoot
	scratchTempRoot = t.TempDir()
	t.Cleanup(func() { scratchTempRoot = orig })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(gitops.UseContext(ctx))
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		cancel()
	}()

	start := time.Now()
	_, cleanup, err := fetchRefIntoScratch("https://"+ln.Addr().String()+"/owner/repo.git", strings.Repeat("a", 40))
	if err == nil || ctx.Err() == nil || time.Since(start) > 20*time.Second {
		t.Fatalf("err = %v after %s, interrupted: %v", err, time.Since(start), ctx.Err())
	}
	cleanup()
	left, err := os.ReadDir(scratchTempRoot)
	if err != nil || len(left) > 0 {
		t.Errorf("the scratch directory holds %v, %v", left, err)
	}
}
