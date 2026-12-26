package authoring

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/gitops"
)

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
