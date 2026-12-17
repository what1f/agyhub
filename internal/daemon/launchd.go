package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/what1f/agyhub/internal/config"
)

const LaunchdLabel = "com.what1f.agyhub"

func LaunchdPlistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", LaunchdLabel+".plist")
}

// InstallLaunchd writes a macOS LaunchAgent that keeps agyhub up on login.
func InstallLaunchd(cfg config.Config) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", fmt.Errorf("launchd service installation is only supported on macOS")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	// Persist current non-secret config so launchd boots with the exact same tunnel/auth/ports.
	if err := cfg.Save(); err != nil {
		return "", err
	}

	plistPath := LaunchdPlistPath()
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return "", err
	}

	pathEnv := os.Getenv("PATH")
	if pathEnv == "" {
		pathEnv = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin"
	}
	home, _ := os.UserHomeDir()
	localBin := filepath.Join(home, ".local", "bin")
	if !strings.Contains(pathEnv, localBin) {
		pathEnv = localBin + ":" + pathEnv
	}

	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>up</string>
    <string>--foreground</string>
    <string>--no-qr</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>%s</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, LaunchdLabel, exe, pathEnv, cfg.ProxyLog(), cfg.ProxyLog())

	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		return "", err
	}
	_ = exec.Command("launchctl", "unload", plistPath).Run()
	if out, err := exec.Command("launchctl", "load", "-w", plistPath).CombinedOutput(); err != nil {
		return plistPath, fmt.Errorf("launchctl load failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return plistPath, nil
}

func UninstallLaunchd() error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("launchd service removal is only supported on macOS")
	}
	plistPath := LaunchdPlistPath()
	_ = exec.Command("launchctl", "unload", "-w", plistPath).Run()
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func LaunchdInstalled() bool {
	_, err := os.Stat(LaunchdPlistPath())
	return err == nil
}
