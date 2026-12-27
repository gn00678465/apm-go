package gitops

import (
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var ownJob struct {
	sync.Mutex
	handle windows.Handle
}

func ownChildren() error {
	ownJob.Lock()
	defer ownJob.Unlock()
	if ownJob.handle != 0 {
		return nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		_ = windows.CloseHandle(job)
		return err
	}
	ownJob.handle = job
	return nil
}

func terminate(p *os.Process) error {
	err := p.Kill()
	stopOwnChildren()
	return err
}

func stopOwnChildren() {
	ownJob.Lock()
	defer ownJob.Unlock()
	if ownJob.handle == 0 {
		return
	}
	for end := time.Now().Add(stoppedChildWait); time.Now().Before(end); time.Sleep(stoppedChildPoll) {
		children := jobProcesses(ownJob.handle)
		if len(children) == 0 {
			return
		}
		for _, pid := range children {
			if process, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid); err == nil {
				_ = windows.TerminateProcess(process, 1)
				_ = windows.CloseHandle(process)
			}
		}
	}
}

func jobProcesses(job windows.Handle) []uint32 {
	var list struct {
		Assigned, Listed uint32
		PIDs             [1024]uintptr
	}
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil)
	if err != nil && err != windows.ERROR_MORE_DATA {
		return nil
	}
	var pids []uint32
	for _, pid := range list.PIDs[:list.Listed] {
		if uint32(pid) != windows.GetCurrentProcessId() {
			pids = append(pids, uint32(pid))
		}
	}
	return pids
}
