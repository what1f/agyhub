package tunnel

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/what1f/agyhub/internal/config"
)

type Tailscale struct{}

func (Tailscale) Kind() string { return "tailscale" }

func findTailscaleBin() (string, error) {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p, nil
	}
	var candidates []string
	if runtime.GOOS == "windows" {
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			candidates = append(candidates, filepath.Join(pf, "Tailscale", "tailscale.exe"))
		}
		if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
			candidates = append(candidates, filepath.Join(pf86, "Tailscale", "tailscale.exe"))
		}
	} else {
		candidates = []string{
			"/Applications/Tailscale.app/Contents/MacOS/Tailscale",
			"/opt/homebrew/bin/tailscale",
			"/usr/local/bin/tailscale",
		}
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("tailscale CLI not found (install Tailscale or pass --tunnel cloudflare / --tunnel none)")
}

func tailscaleHost(bin string) (string, error) {
	out, err := exec.Command(bin, "status", "--json").Output()
	if err != nil {
		return "", fmt.Errorf("tailscale status failed: %w", err)
	}
	var st struct {
		BackendState string `json:"BackendState"`
		Self         struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if err := json.Unmarshal(out, &st); err != nil {
		return "", fmt.Errorf("failed to parse tailscale status: %w", err)
	}
	host := strings.TrimRight(strings.TrimSpace(st.Self.DNSName), ".")
	if host == "" {
		return "", fmt.Errorf("tailscale DNSName is empty (state=%s); ensure Tailscale & MagicDNS are enabled", st.BackendState)
	}
	return host, nil
}

func (Tailscale) Start(cfg config.Config) (Result, error) {
	bin, err := findTailscaleBin()
	if err != nil {
		return Result{}, err
	}
	host, err := tailscaleHost(bin)
	if err != nil {
		return Result{}, err
	}
	listenPort, err := cfg.ListenPort()
	if err != nil {
		return Result{}, err
	}
	cmd := exec.Command(
		bin, "serve", "--bg",
		fmt.Sprintf("--https=%d", cfg.ServePort),
		fmt.Sprintf("http://127.0.0.1:%d", listenPort),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return Result{}, fmt.Errorf("tailscale serve failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	u := cfg.PublicURL
	if u == "" {
		if cfg.ServePort == 443 {
			u = fmt.Sprintf("https://%s", host)
		} else {
			u = fmt.Sprintf("https://%s:%d", host, cfg.ServePort)
		}
	}
	return Result{Kind: "tailscale", PublicURL: u}, nil
}

func (Tailscale) Stop(cfg config.Config, _ int) error {
	bin, err := findTailscaleBin()
	if err != nil {
		return nil
	}
	_ = exec.Command(bin, "serve", fmt.Sprintf("--https=%d", cfg.ServePort), "off").Run()
	return nil
}
