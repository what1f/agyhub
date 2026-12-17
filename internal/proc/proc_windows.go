//go:build windows

package proc

import (
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

const (
	createNewProcessGroup         = 0x00000200
	detachedProcess               = 0x00000008
	createNoWindow                = 0x08000000
	processQueryLimitedInfo       = 0x1000
	stillActive             uint32 = 259
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess        = kernel32.NewProc("OpenProcess")
	procGetExitCodeProcess = kernel32.NewProc("GetExitCodeProcess")
)

// Detach configures cmd to run detached without opening a console window on Windows.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroup | detachedProcess | createNoWindow,
	}
}

// Alive reports whether a process with the given PID is still running.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, _, _ := procOpenProcess.Call(uintptr(processQueryLimitedInfo), 0, uintptr(uint32(pid)))
	if h == 0 {
		return false
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	var code uint32
	r, _, _ := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	return r != 0 && code == stillActive
}

// Stop terminates pid and waits up to 3 seconds for it to exit.
func Stop(pid int) {
	if !Alive(pid) {
		return
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	_ = p.Kill()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && Alive(pid) {
		time.Sleep(100 * time.Millisecond)
	}
}
