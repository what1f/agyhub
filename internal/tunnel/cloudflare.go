package tunnel

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/what1f/agyhub/internal/config"
	"github.com/what1f/agyhub/internal/hub"
)

type Cloudflare struct{}

func (Cloudflare) Kind() string { return "cloudflare" }

var cfURLRe = regexp.MustCompile(`https://[a-zA-Z0-9-]+\.trycloudflare\.com`)

func findCloudflaredBin() (string, error) {
	if p, err := exec.LookPath("cloudflared"); err == nil {
		return p, nil
	}
	for _, c := range []string{"/opt/homebrew/bin/cloudflared", "/usr/local/bin/cloudflared"} {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("cloudflared not found (install with: brew install cloudflared)")
}

func (Cloudflare) Start(cfg config.Config) (Result, error) {
	bin, err := findCloudflaredBin()
	if err != nil {
		return Result{}, err
	}
	listenPort, err := cfg.ListenPort()
	if err != nil {
		return Result{}, err
	}
	logPath := cfg.TunnelLog()
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return Result{}, err
	}
	// Truncate previous quick tunnel log so we only read the fresh URL.
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return Result{}, err
	}

	target := fmt.Sprintf("http://127.0.0.1:%d", listenPort)
	cmd := exec.Command(bin, "tunnel", "--no-autoupdate", "--url", target)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return Result{}, fmt.Errorf("failed to start cloudflared: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	_ = logFile.Close()

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if !hub.PIDAlive(pid) {
			return Result{}, fmt.Errorf("cloudflared exited prematurely; see %s", logPath)
		}
		if raw, err := os.ReadFile(logPath); err == nil {
			if m := cfURLRe.Find(raw); len(m) > 0 {
				u := string(m)
				if cfg.PublicURL != "" {
					u = cfg.PublicURL
				}
				return Result{Kind: "cloudflare", PublicURL: u, PID: pid}, nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	return Result{}, fmt.Errorf("timed out waiting for cloudflared tunnel URL; see %s", logPath)
}

func (Cloudflare) Stop(_ config.Config, prevPID int) error {
	if prevPID <= 0 || !hub.PIDAlive(prevPID) {
		return nil
	}
	_ = syscall.Kill(prevPID, syscall.SIGTERM)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && hub.PIDAlive(prevPID) {
		time.Sleep(100 * time.Millisecond)
	}
	if hub.PIDAlive(prevPID) {
		_ = syscall.Kill(prevPID, syscall.SIGKILL)
	}
	return nil
}
