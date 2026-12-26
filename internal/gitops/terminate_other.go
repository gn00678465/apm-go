//go:build !windows

package gitops

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func terminate(p *os.Process) error {
	children := childProcesses()
	pids := []int{p.Pid}
	for i := 0; i < len(pids); i++ {
		pids = append(pids, children[pids[i]]...)
	}
	var errs []error
	for _, pid := range pids {
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func childProcesses() map[int][]int {
	children := map[int][]int{}
	if stats, _ := filepath.Glob("/proc/[0-9]*/stat"); len(stats) > 0 {
		for _, path := range stats {
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			var pid, parent int
			var state string
			_, _ = fmt.Sscan(filepath.Base(filepath.Dir(path)), &pid)
			_, _ = fmt.Sscan(string(data[bytes.LastIndexByte(data, ')')+1:]), &state, &parent)
			children[parent] = append(children[parent], pid)
		}
		return children
	}
	out, _ := exec.Command("ps", "-A", "-o", "ppid=,pid=").Output()
	for r := bytes.NewReader(out); ; {
		var parent, pid int
		if _, err := fmt.Fscan(r, &parent, &pid); err != nil {
			return children
		}
		children[parent] = append(children[parent], pid)
	}
}
