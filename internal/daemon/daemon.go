package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/what1f/agyhub/internal/config"
	"github.com/what1f/agyhub/internal/hub"
)

// State is persisted in ~/.agyhub/state.json (never stores secrets).
type State struct {
	HubPID      int    `json:"hub_pid,omitempty"`
	HubOwned    bool   `json:"hub_owned,omitempty"`
	HubPort     int    `json:"hub_port"`
	ProxyPID    int    `json:"proxy_pid,omitempty"`
	Listen      string `json:"listen"`
	Tunnel      string `json:"tunnel"`
	TunnelPID   int    `json:"tunnel_pid,omitempty"`
	ServePort   int    `json:"serve_port,omitempty"`
	Auth        string `json:"auth"`
	PublicURL   string `json:"public_url"`
	ConfigHash  string `json:"config_hash"`
	StartedAt   int64  `json:"started_at"`
}

func ReadState(path string) (*State, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func WriteState(path string, st State) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func RemoveState(path string) {
	_ = os.Remove(path)
}

// ConfigHash fingerprints runtime settings that require a proxy restart when changed.
func ConfigHash(cfg config.Config, token string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%s|%d|%s|%t|%t|%s",
		cfg.Auth, cfg.Tunnel, cfg.HubPort, cfg.Listen, cfg.Prewarm, cfg.Snapshot, token)
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func ProxyHealthy(listen string) bool {
	port := listen
	if idx := len(listen) - 1; idx >= 0 {
		for i := idx; i >= 0; i-- {
			if listen[i] == ':' {
				port = listen[i+1:]
				break
			}
		}
	}
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get("http://127.0.0.1:" + port + "/agyhub/health")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// HealthInfo represents the JSON payload returned by /agyhub/health.
type HealthInfo struct {
	OK           bool `json:"ok"`
	HubPort      int  `json:"hub_port"`
	Auth         bool `json:"auth"`
	PrewarmCount int  `json:"prewarm_count"`
}

func FetchHealth(listen string) (*HealthInfo, error) {
	port := listen
	for i := len(listen) - 1; i >= 0; i-- {
		if listen[i] == ':' {
			port = listen[i+1:]
			break
		}
	}
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get("http://127.0.0.1:" + port + "/agyhub/health")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var info HealthInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, err
	}
	return &info, nil
}

// KillProcess cleanly stops a PID (SIGTERM then SIGKILL after timeout).
func KillProcess(pid int) {
	if pid <= 0 || !hub.PIDAlive(pid) {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && hub.PIDAlive(pid) {
		time.Sleep(100 * time.Millisecond)
	}
	if hub.PIDAlive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// StartProxyDetached launches `agyhub _serve` in the background.
// Token is passed via environment variable rather than CLI args so ps aux never exposes it.
func StartProxyDetached(cfg config.Config, token string) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return 0, err
	}
	logFile, err := os.OpenFile(cfg.ProxyLog(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer logFile.Close()

	args := []string{
		"_serve",
		"--hub-port", fmt.Sprintf("%d", cfg.HubPort),
		"--listen", cfg.Listen,
		"--auth", cfg.Auth,
		"--prewarm=" + fmt.Sprintf("%t", cfg.Prewarm),
		"--snapshot=" + fmt.Sprintf("%t", cfg.Snapshot),
		"--state-dir", cfg.StateDir,
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), "AGYHUB_TOKEN="+token)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("failed to spawn proxy daemon: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !hub.PIDAlive(pid) {
			return 0, fmt.Errorf("proxy daemon exited prematurely; see %s", cfg.ProxyLog())
		}
		if ProxyHealthy(cfg.Listen) {
			return pid, nil
		}
		time.Sleep(120 * time.Millisecond)
	}
	KillProcess(pid)
	return 0, fmt.Errorf("timed out waiting for proxy on %s; see %s", cfg.Listen, cfg.ProxyLog())
}
