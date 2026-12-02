//go:build windows

package vm

import (
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"
)

// kernel32.dll's job object functions, which the syscall package does not
// name. kernel32.dll is one of Windows' known DLLs, which are loaded from
// the system directory whatever the name says.
var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	createJobObject          = kernel32.NewProc("CreateJobObjectW")
	setInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
)

// The constants of the calls below, from Windows' headers.
const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
)

// jobBasicLimits is JOBOBJECT_BASIC_LIMIT_INFORMATION.
type jobBasicLimits struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

// jobExtendedLimits is JOBOBJECT_EXTENDED_LIMIT_INFORMATION.
type jobExtendedLimits struct {
	Basic                 jobBasicLimits
	IoInfo                [6]uint64
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// startInOwnGroup starts command in a process group of its own and in a
// job object that ends it when the job's last handle closes, which is
// release, or frostroot's end however it ends. Spike 7 found both are
// needed: in frostroot's group QEMU died of the console's Ctrl-C at once,
// and outside a job it outlived a killed frostroot.
//
// The process is put in the job just after it starts; a frostroot killed
// in that moment leaves it running, which no flag of os/exec can close.
func startInOwnGroup(command *exec.Cmd) (release func() error, err error) {
	job, err := newKillOnCloseJob()
	if err != nil {
		return nil, err
	}
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	if err := command.Start(); err != nil {
		_ = syscall.CloseHandle(job) // empty; closing it ends nothing
		return nil, err
	}
	if err := assignToJob(job, command.Process.Pid); err != nil {
		_ = command.Process.Kill() // failing already; that error is the one returned
		_ = command.Wait()         // only reaps what was just killed
		_ = syscall.CloseHandle(job)
		return nil, err
	}
	return func() error { return syscall.CloseHandle(job) }, nil
}

// newKillOnCloseJob returns a new job object that ends every process in it
// when its last handle is closed.
func newKillOnCloseJob() (syscall.Handle, error) {
	handle, _, callErr := createJobObject.Call(0, 0)
	if handle == 0 {
		return 0, fmt.Errorf("CreateJobObjectW: %w", callErr)
	}
	job := syscall.Handle(handle)
	limits := jobExtendedLimits{Basic: jobBasicLimits{LimitFlags: jobObjectLimitKillOnJobClose}}
	succeeded, _, callErr := setInformationJobObject.Call(uintptr(job), jobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits))
	if succeeded == 0 {
		_ = syscall.CloseHandle(job) // empty; closing it ends nothing
		return 0, fmt.Errorf("SetInformationJobObject: %w", callErr)
	}
	return job, nil
}

// assignToJob puts the process pid in job.
func assignToJob(job syscall.Handle, pid int) error {
	process, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess: %w", err)
	}
	defer func() { _ = syscall.CloseHandle(process) }() // the job keeps the process, not this handle
	succeeded, _, callErr := assignProcessToJobObject.Call(uintptr(job), uintptr(process))
	if succeeded == 0 {
		return fmt.Errorf("AssignProcessToJobObject: %w", callErr)
	}
	return nil
}
