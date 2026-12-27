package gitops

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"time"
)

var ErrInterrupted = errors.New("interrupted")

const (
	stoppedGitWait   = time.Second
	stoppedChildWait = 2 * time.Second
	stoppedChildPoll = 20 * time.Millisecond
	removeRetries    = 40
	removeRetryWait  = 50 * time.Millisecond
)

type commandRun struct {
	ctx     context.Context
	writing atomic.Bool
	atWrite []func()
}

var (
	currentRun      atomic.Pointer[commandRun]
	afterBeginWrite = func() {}
)

func UseContext(ctx context.Context) (restore func()) {
	prev := currentRun.Swap(&commandRun{ctx: ctx})
	return func() { currentRun.Store(prev) }
}

func CommandContext() context.Context {
	if run := currentRun.Load(); run != nil {
		return run.ctx
	}
	return context.Background()
}

func Interrupted() error {
	if CommandContext().Err() != nil {
		return ErrInterrupted
	}
	return nil
}

func BeginWrite() error {
	run := currentRun.Load()
	if run == nil || run.writing.Load() {
		return nil
	}
	if run.ctx.Err() != nil {
		return ErrInterrupted
	}
	run.writing.Store(true)
	for _, do := range run.atWrite {
		do()
	}
	afterBeginWrite()
	return nil
}

func AtFirstWrite(do func()) {
	if run := currentRun.Load(); run != nil && !run.writing.Load() {
		run.atWrite = append(run.atWrite, do)
		return
	}
	do()
}

func Writing() bool {
	run := currentRun.Load()
	return run != nil && run.writing.Load()
}

func OwnChildren() { _ = ownChildren() }

func StopChildren() {
	if !Writing() {
		stopOwnChildren()
	}
}

func RemoveTemp(dir string) error {
	for try := 1; ; try++ {
		err := os.RemoveAll(dir)
		if err == nil || try == removeRetries {
			return err
		}
		time.Sleep(removeRetryWait)
	}
}

func stopWithChildren(cmd *exec.Cmd) {
	if cmd.Cancel == nil {
		return
	}
	cmd.Cancel = func() error { return terminate(cmd.Process) }
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = stoppedGitWait
	}
}
