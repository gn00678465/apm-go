package gitops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const stoppedHelperEnv = "APM_GO_TEST_STOPPED_HELPER"

func init() {
	switch os.Getenv(stoppedHelperEnv) {
	case "":
		return
	case "wait":
		ignoreStop()
		if err := os.WriteFile(os.Getenv(stoppedHelperEnv+"_FILE"), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
			panic(err)
		}
		time.Sleep(time.Minute)
	case "leave":
		startHelper("wait")
		waitForHelper()
	case "stop":
		OwnChildren()
		defer UseContext(context.Background())()
		if os.Getenv(stoppedHelperEnv+"_ORPHAN") != "" {
			_ = helperCommand(context.Background(), "leave").Run()
		} else {
			ctx, cancel := context.WithCancel(context.Background())
			cmd := helperCommand(ctx, "middle")
			stopWithChildren(cmd)
			go func() {
				waitForHelper()
				cancel()
			}()
			_ = cmd.Run()
		}
		StopChildren()
	case "middle":
		startHelper("wait")
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func helperCommand(ctx context.Context, mode string) *exec.Cmd {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = append(os.Environ(), stoppedHelperEnv+"="+mode)
	return cmd
}

func startHelper(mode string) {
	cmd := helperCommand(context.Background(), mode)
	inNewGroup(cmd)
	if err := cmd.Start(); err != nil {
		panic(err)
	}
}

func waitForHelper() {
	for {
		if text, _ := os.ReadFile(os.Getenv(stoppedHelperEnv + "_FILE")); len(text) > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStopChildren_NoneIsLeft(t *testing.T) {
	for name, env := range map[string]string{"below the stopped command": "", "whose parent is gone": "1"} {
		t.Run(name, func(t *testing.T) {
			if env != "" && !findsOrphans {
				t.Skip("no way to find a process whose parent is gone")
			}
			file := filepath.Join(t.TempDir(), "pid")
			cmd := helperCommand(context.Background(), "stop")
			cmd.Env = append(cmd.Env, stoppedHelperEnv+"_FILE="+file, stoppedHelperEnv+"_ORPHAN="+env)
			start := time.Now()
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(text)))
			if err != nil {
				t.Fatal(err)
			}
			if isRunning(pid) {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
				t.Errorf("%d is still running %s after the start", pid, time.Since(start))
			}
		})
	}
}
