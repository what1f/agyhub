package tunnel

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"time"

	"github.com/what1f/agyhub/internal/config"
	"github.com/what1f/agyhub/internal/hub"
	"github.com/what1f/agyhub/internal/proc"
)

type Cloudflare struct{}

func (Cloudflare) Kind() string { return "cloudflare" }

var cfURLRe = regexp.MustCompile(`https://[a-zA-Z0-9-]+\.trycloudflare\.com`)

func findCloudflaredBin() (string, error) {
	if p, err := exec.LookPath("cloudflared"); err == nil {
		return p, nil
	}
	var candidates []string
	if runtime.GOOS == "windows" {
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			candidates = append(candidates, filepath.Join(pf, "cloudflared", "cloudflared.exe"))
		}
		if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
			candidates = append(candidates, filepath.Join(pf86, "cloudflared", "cloudflared.exe"))
		}
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			candidates = append(candidates, filepath.Join(la, "Microsoft", "WinGet", "Links", "cloudflared.exe"))
		}
	} else {
		candidates = []string{"/opt/homebrew/bin/cloudflared", "/usr/local/bin/cloudflared"}
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	if runtime.GOOS == "windows" {
		return "", fmt.Errorf("cloudflared not found (install with: winget install Cloudflare.cloudflared)")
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
	proc.Detach(cmd)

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
	proc.Stop(pid)
	return Result{}, fmt.Errorf("timed out waiting for cloudflared tunnel URL; see %s", logPath)
}

func (Cloudflare) Stop(_ config.Config, prevPID int) error {
	proc.Stop(prevPID)
	return nil
}
