//go:build !windows

package gitops

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

var ownsChildren atomic.Bool

func ownChildren() error {
	ownsChildren.Store(true)
	return adoptOrphans()
}

func terminate(p *os.Process) error {
	return stopTree(p.Pid, true)
}

func stopOwnChildren() {
	if ownsChildren.Load() {
		_ = stopTree(os.Getpid(), false)
	}
}

type process struct {
	pid, parent int
	started     string
}

func stopTree(root int, withRoot bool) error {
	known := map[process]bool{}
	var errs []error
	signal := syscall.SIGTERM
	start := time.Now()
	for time.Since(start) < stoppedGitWait+stoppedChildWait {
		running := treeOf(root, withRoot, known)
		if len(running) == 0 {
			break
		}
		if time.Since(start) >= stoppedGitWait {
			signal = syscall.SIGKILL
		}
		for _, p := range running {
			if known[p] && signal == syscall.SIGTERM {
				continue
			}
			known[p] = true
			if err := syscall.Kill(p.pid, signal); err != nil && !errors.Is(err, syscall.ESRCH) {
				errs = append(errs, err)
			}
		}
		time.Sleep(stoppedChildPoll)
	}
	return errors.Join(errs...)
}

func treeOf(root int, withRoot bool, known map[process]bool) []process {
	all := runningProcesses()
	children := map[int][]process{}
	var tree []process
	for _, p := range all {
		children[p.parent] = append(children[p.parent], p)
		if withRoot && p.pid == root || knownProcess(known, p) {
			tree = append(tree, p)
		}
	}
	if !withRoot {
		tree = append(tree, children[root]...)
	}
	seen := map[int]bool{os.Getpid(): true}
	var running []process
	for i := 0; i < len(tree); i++ {
		if p := tree[i]; !seen[p.pid] {
			seen[p.pid] = true
			running = append(running, p)
			tree = append(tree, children[p.pid]...)
		}
	}
	return running
}

func knownProcess(known map[process]bool, p process) bool {
	for k := range known {
		if k.pid == p.pid && k.started == p.started {
			return true
		}
	}
	return false
}

func runningProcesses() []process {
	var running []process
	if stats, _ := filepath.Glob("/proc/[0-9]*/stat"); len(stats) > 0 {
		for _, path := range stats {
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(path)))
			fields := strings.Fields(string(data[bytes.LastIndexByte(data, ')')+1:]))
			if len(fields) < 20 || fields[0] == "Z" || fields[0] == "X" {
				continue
			}
			parent, _ := strconv.Atoi(fields[1])
			running = append(running, process{pid, parent, fields[19]})
		}
		return running
	}
	ps := exec.Command("ps", "-A", "-o", "ppid=,pid=,stat=,lstart=")
	out, err := ps.Output()
	if err != nil {
		return nil
	}
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) < 4 || strings.HasPrefix(fields[2], "Z") {
			continue
		}
		parent, _ := strconv.Atoi(fields[0])
		pid, _ := strconv.Atoi(fields[1])
		if ps.Process != nil && pid == ps.Process.Pid {
			continue
		}
		running = append(running, process{pid, parent, strings.Join(fields[3:], " ")})
	}
	return running
}
