package hub

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/what1f/agyhub/internal/proc"
)

// FindAgyBin locates the agy CLI binary.
func FindAgyBin(override string) (string, error) {
	if override != "" {
		if _, err := os.Stat(override); err == nil {
			return override, nil
		}
		return "", fmt.Errorf("agy binary not found at %s", override)
	}
	if p, err := exec.LookPath("agy"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	var candidates []string
	if runtime.GOOS == "windows" {
		localAppData := os.Getenv("LOCALAPPDATA")
		candidates = []string{
			filepath.Join(home, ".local", "bin", "agy.exe"),
			filepath.Join(home, ".antigravity", "bin", "agy.exe"),
		}
		if localAppData != "" {
			candidates = append(candidates,
				filepath.Join(localAppData, "Programs", "Antigravity", "bin", "agy.exe"),
				filepath.Join(localAppData, "Antigravity", "agy.exe"),
			)
		}
	} else {
		candidates = []string{
			filepath.Join(home, ".local", "bin", "agy"),
			"/opt/homebrew/bin/agy",
			"/usr/local/bin/agy",
		}
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("agy binary not found in PATH (pass --agy-bin /path/to/agy)")
}

// HTTPAlive checks if the local hub HTTP server responds.
func HTTPAlive(hubPort int) bool {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", hubPort))
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode < 500
}

// PIDAlive checks whether a process with the given PID exists.
func PIDAlive(pid int) bool {
	return proc.Alive(pid)
}

// EnsureRunning reuses a live agy --hub on hubPort or starts a detached one.
// Returns (pid, startedNew, err).
func EnsureRunning(agyBin string, hubPort int, logPath string) (int, bool, error) {
	tp := NewTokenProvider(hubPort)
	if d := tp.Discovery(); d != nil && PIDAlive(d.PID) && HTTPAlive(hubPort) {
		return d.PID, false, nil
	}
	if HTTPAlive(hubPort) {
		if d := tp.Discovery(); d != nil {
			return d.PID, false, nil
		}
		return 0, false, nil
	}

	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return 0, false, err
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, false, err
	}
	defer logFile.Close()

	args := []string{"--hub"}
	if hubPort != 4400 {
		args = append(args, "--hub-port", fmt.Sprintf("%d", hubPort))
	}
	cmd := exec.Command(agyBin, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	proc.Detach(cmd)

	if err := cmd.Start(); err != nil {
		return 0, false, fmt.Errorf("failed to start %s --hub: %w", agyBin, err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if !PIDAlive(pid) {
			return 0, false, fmt.Errorf("agy --hub exited prematurely; see %s", logPath)
		}
		if HTTPAlive(hubPort) && tp.ForceReload() != "" {
			return pid, true, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return 0, false, fmt.Errorf("timed out waiting for agy --hub on 127.0.0.1:%d; see %s", hubPort, logPath)
}
