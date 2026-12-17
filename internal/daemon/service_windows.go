//go:build windows

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/what1f/agyhub/internal/config"
)

const windowsTaskName = "agyhub"

func ServiceLocation() string {
	return "Task Scheduler: \\" + windowsTaskName
}

// InstallService registers a per-user Windows logon scheduled task (no admin required).
func InstallService(cfg config.Config) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if err := cfg.Save(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return "", err
	}

	taskCmd := fmt.Sprintf(`"%s" up --no-qr`, exe)
	out, err := exec.Command(
		"schtasks.exe",
		"/Create",
		"/TN", windowsTaskName,
		"/SC", "ONLOGON",
		"/RL", "LIMITED",
		"/F",
		"/TR", taskCmd,
	).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("schtasks /Create failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return ServiceLocation(), nil
}

func UninstallService() error {
	out, err := exec.Command("schtasks.exe", "/Delete", "/TN", windowsTaskName, "/F").CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "cannot find") {
			return nil
		}
		return fmt.Errorf("schtasks /Delete failed: %w (%s)", err, msg)
	}
	return nil
}

func ServiceInstalled() bool {
	return exec.Command("schtasks.exe", "/Query", "/TN", windowsTaskName).Run() == nil
}
