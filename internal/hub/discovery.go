package hub

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Discovery matches ~/.gemini/antigravity-cli/daemon/hub_<port>.json.
type Discovery struct {
	PID           int    `json:"pid"`
	HTTPSPort     int    `json:"httpsPort"`
	HTTPPort      int    `json:"httpPort"`
	LSVersion     string `json:"lsVersion"`
	CSRFToken     string `json:"csrfToken"`
	SubclientType string `json:"subclientType"`
}

// TokenProvider caches hub discovery info and transparently reloads when the file changes.
type TokenProvider struct {
	path    string
	mu      sync.RWMutex
	modTime time.Time
	token   string
	disc    *Discovery
}

func DiscoveryPath(hubPort int) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity-cli", "daemon", fmt.Sprintf("hub_%d.json", hubPort))
}

func NewTokenProvider(hubPort int) *TokenProvider {
	return &TokenProvider{path: DiscoveryPath(hubPort)}
}

func NewTokenProviderFromPath(path string) *TokenProvider {
	return &TokenProvider{path: path}
}

func (p *TokenProvider) Token() string {
	d := p.Discovery()
	if d == nil {
		return ""
	}
	return d.CSRFToken
}

func (p *TokenProvider) Discovery() *Discovery {
	st, err := os.Stat(p.path)
	if err != nil {
		p.mu.RLock()
		defer p.mu.RUnlock()
		return p.disc
	}

	p.mu.RLock()
	if p.disc != nil && st.ModTime().Equal(p.modTime) {
		d := *p.disc
		p.mu.RUnlock()
		return &d
	}
	p.mu.RUnlock()

	raw, err := os.ReadFile(p.path)
	if err != nil {
		return nil
	}
	var d Discovery
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil
	}

	p.mu.Lock()
	p.modTime = st.ModTime()
	p.token = d.CSRFToken
	p.disc = &d
	p.mu.Unlock()

	cp := d
	return &cp
}

// ForceReload bypasses the mtime check (e.g. after an upstream 401/403).
func (p *TokenProvider) ForceReload() string {
	p.mu.Lock()
	p.modTime = time.Time{}
	p.mu.Unlock()
	return p.Token()
}
