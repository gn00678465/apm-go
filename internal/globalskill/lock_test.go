package globalskill

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/gitops"
)

const lockHelperEnv = "APM_GO_GLOBALSKILL_LOCK_HELPER"

func TestLockHelperProcess(t *testing.T) {
	path := os.Getenv(lockHelperEnv)
	if path == "" {
		t.Skip("run only as the child of a lock test")
	}
	l, err := AcquireLock(path, 10*time.Second)
	if err != nil {
		fmt.Println("error", err)
		os.Exit(2)
	}
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
	if err := l.Release(); err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}

func lockHolder(t *testing.T, path string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), lockHelperEnv+"="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || line != "locked\n" {
		t.Fatalf("lock helper said %q, %v", line, err)
	}
	return cmd, stdin
}

func TestAcquireLock_RejectsNonPositiveTimeout(t *testing.T) {
	if _, err := AcquireLock(testPaths(t).LockFile(), 0); err == nil {
		t.Error("AcquireLock with timeout 0 succeeded")
	}
}

func TestAcquireLock_OtherProcessHoldsIt(t *testing.T) {
	path := testPaths(t).LockFile()
	cmd, stdin := lockHolder(t, path)
	start := time.Now()
	_, err := AcquireLock(path, 300*time.Millisecond)
	var timeout *LockTimeoutError
	if !errors.As(err, &timeout) {
		t.Fatalf("AcquireLock while another process holds it = %v, want a *LockTimeoutError", err)
	}
	if waited := time.Since(start); waited < 300*time.Millisecond || waited > 5*time.Second {
		t.Errorf("AcquireLock gave up after %s, want about 300ms", waited)
	}
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("lock helper: %v", err)
	}
	l, err := AcquireLock(path, 5*time.Second)
	if err != nil {
		t.Fatalf("AcquireLock after the other process released it = %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireLock_KilledHolderReleasesIt(t *testing.T) {
	path := testPaths(t).LockFile()
	cmd, _ := lockHolder(t, path)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	l, err := AcquireLock(path, 5*time.Second)
	if err != nil {
		t.Fatalf("AcquireLock after the holder was killed = %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireLock_WaitsForRelease(t *testing.T) {
	path := testPaths(t).LockFile()
	first, err := AcquireLock(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		time.Sleep(150 * time.Millisecond)
		close(released)
		_ = first.Release()
	}()
	second, err := AcquireLock(path, 5*time.Second)
	if err != nil {
		t.Fatalf("AcquireLock while the holder releases within the timeout = %v", err)
	}
	select {
	case <-released:
	default:
		t.Error("AcquireLock returned before the holder released")
	}
	if err := second.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireLock_MutualExclusion(t *testing.T) {
	p := testPaths(t)
	path := p.LockFile()
	counter := path + ".count"
	if err := os.MkdirAll(p.Root(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(counter, []byte("0"), 0o644); err != nil {
		t.Fatal(err)
	}
	const workers, rounds = 8, 15
	var inside, most atomic.Int32
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				l, err := AcquireLock(path, 30*time.Second)
				if err != nil {
					t.Error(err)
					return
				}
				n := inside.Add(1)
				for {
					m := most.Load()
					if n <= m || most.CompareAndSwap(m, n) {
						break
					}
				}
				data, err := os.ReadFile(counter)
				if err != nil {
					t.Error(err)
				}
				v, _ := strconv.Atoi(string(data))
				time.Sleep(time.Millisecond)
				if err := os.WriteFile(counter, []byte(strconv.Itoa(v+1)), 0o644); err != nil {
					t.Error(err)
				}
				inside.Add(-1)
				if err := l.Release(); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	data, err := os.ReadFile(counter)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != strconv.Itoa(workers*rounds) {
		t.Errorf("counter = %s, want %d: two holders overlapped", got, workers*rounds)
	}
	if most.Load() != 1 {
		t.Errorf("%d holders were inside at once, want 1", most.Load())
	}
}

func TestFileLock_ReleaseIsIdempotent(t *testing.T) {
	l, err := AcquireLock(testPaths(t).LockFile(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Errorf("second Release = %v, want nil", err)
	}
	var none *FileLock
	if err := none.Release(); err != nil {
		t.Errorf("Release of a nil lock = %v, want nil", err)
	}
}

func TestAcquireLock_StopsAtAnInterrupt(t *testing.T) {
	path := testPaths(t).LockFile()
	lockHolder(t, path)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(gitops.UseContext(ctx))
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	if _, err := AcquireLock(path, time.Minute); !errors.Is(err, gitops.ErrInterrupted) || time.Since(start) > 10*time.Second {
		t.Errorf("AcquireLock = %v after %s, want ErrInterrupted at once", err, time.Since(start))
	}
}
