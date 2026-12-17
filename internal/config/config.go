package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	DefaultTunnel    = "tailscale"
	DefaultAuth      = "token"
	DefaultHubPort   = 4400
	DefaultListen    = "127.0.0.1:4401"
	DefaultServePort = 18441
)

// Config holds all runtime settings for agyhub.
// Precedence: CLI flags > AGYHUB_* environment variables > ~/.agyhub/config.json > defaults.
type Config struct {
	Tunnel    string `json:"tunnel"`     // tailscale | cloudflare | none
	Auth      string `json:"auth"`       // token | none
	Token     string `json:"-"`          // never written to config.json; stored separately in ~/.agyhub/token (0600)
	HubPort   int    `json:"hub_port"`   // upstream agy --hub port
	Listen    string `json:"listen"`     // local proxy listen address (host:port)
	ServePort int    `json:"serve_port"` // tailscale serve HTTPS port
	PublicURL string `json:"public_url"` // optional override when tunnel=none
	AgyBin    string `json:"agy_bin"`    // optional path to agy binary
	Prewarm   bool   `json:"prewarm"`    // enable 0-RTT localhost boot RPC prewarming
	Snapshot  bool   `json:"snapshot"`   // enable instant last-frame DOM snapshot
	StateDir  string `json:"-"`          // defaults to ~/.agyhub
}

// Overrides carries explicit CLI flag values (nil means flag not set).
type Overrides struct {
	Tunnel    *string
	Auth      *string
	Token     *string
	HubPort   *int
	Listen    *string
	ServePort *int
	PublicURL *string
	AgyBin    *string
	Prewarm   *bool
	Snapshot  *bool
	StateDir  *string
}

func DefaultStateDir() string {
	if v := strings.TrimSpace(os.Getenv("AGYHUB_STATE_DIR")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".agyhub"
	}
	return filepath.Join(home, ".agyhub")
}

func Default() Config {
	return Config{
		Tunnel:    DefaultTunnel,
		Auth:      DefaultAuth,
		HubPort:   DefaultHubPort,
		Listen:    DefaultListen,
		ServePort: DefaultServePort,
		Prewarm:   true,
		Snapshot:  true,
		StateDir:  DefaultStateDir(),
	}
}

func (c Config) ConfigPath() string  { return filepath.Join(c.StateDir, "config.json") }
func (c Config) StatePath() string   { return filepath.Join(c.StateDir, "state.json") }
func (c Config) TokenPath() string   { return filepath.Join(c.StateDir, "token") }
func (c Config) PrewarmPath() string { return filepath.Join(c.StateDir, "prewarm.json") }
func (c Config) ProxyLog() string    { return filepath.Join(c.StateDir, "proxy.log") }
func (c Config) HubLog() string      { return filepath.Join(c.StateDir, "hub.log") }
func (c Config) TunnelLog() string   { return filepath.Join(c.StateDir, "tunnel.log") }
func (c Config) IconsDir() string    { return filepath.Join(c.StateDir, "icons") }

// ListenPort parses the TCP port from Listen.
func (c Config) ListenPort() (int, error) {
	idx := strings.LastIndex(c.Listen, ":")
	if idx < 0 {
		return 0, fmt.Errorf("invalid listen address %q: missing port", c.Listen)
	}
	p, err := strconv.Atoi(c.Listen[idx+1:])
	if err != nil || p <= 0 || p > 65535 {
		return 0, fmt.Errorf("invalid listen port in %q", c.Listen)
	}
	return p, nil
}

// Load resolves configuration with precedence: overrides > env > file > defaults.
func Load(ov Overrides) (Config, error) {
	cfg := Default()
	if ov.StateDir != nil && strings.TrimSpace(*ov.StateDir) != "" {
		cfg.StateDir = strings.TrimSpace(*ov.StateDir)
	}

	// 1. Saved config file (~/.agyhub/config.json)
	if data, err := os.ReadFile(cfg.ConfigPath()); err == nil {
		var fileCfg Config
		if err := json.Unmarshal(data, &fileCfg); err == nil {
			mergeNonZero(&cfg, fileCfg)
			// Booleans need raw presence check so false in config.json overrides default true.
			var raw map[string]json.RawMessage
			if json.Unmarshal(data, &raw) == nil {
				if _, ok := raw["prewarm"]; ok {
					cfg.Prewarm = fileCfg.Prewarm
				}
				if _, ok := raw["snapshot"]; ok {
					cfg.Snapshot = fileCfg.Snapshot
				}
			}
		}
	}

	// 2. Environment variables (AGYHUB_*)
	applyEnv(&cfg)

	// 3. CLI flag overrides
	applyOverrides(&cfg, ov)

	// Normalize
	cfg.Tunnel = strings.ToLower(strings.TrimSpace(cfg.Tunnel))
	cfg.Auth = strings.ToLower(strings.TrimSpace(cfg.Auth))
	cfg.Listen = strings.TrimSpace(cfg.Listen)
	cfg.PublicURL = strings.TrimRight(strings.TrimSpace(cfg.PublicURL), "/")
	cfg.AgyBin = strings.TrimSpace(cfg.AgyBin)

	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func mergeNonZero(dst *Config, src Config) {
	if src.Tunnel != "" {
		dst.Tunnel = src.Tunnel
	}
	if src.Auth != "" {
		dst.Auth = src.Auth
	}
	if src.HubPort != 0 {
		dst.HubPort = src.HubPort
	}
	if src.Listen != "" {
		dst.Listen = src.Listen
	}
	if src.ServePort != 0 {
		dst.ServePort = src.ServePort
	}
	if src.PublicURL != "" {
		dst.PublicURL = src.PublicURL
	}
	if src.AgyBin != "" {
		dst.AgyBin = src.AgyBin
	}
}

func applyEnv(cfg *Config) {
	if v, ok := lookupEnvNonEmpty("AGYHUB_TUNNEL"); ok {
		cfg.Tunnel = v
	}
	if v, ok := lookupEnvNonEmpty("AGYHUB_AUTH"); ok {
		cfg.Auth = v
	}
	if v, ok := lookupEnvNonEmpty("AGYHUB_TOKEN"); ok {
		cfg.Token = v
	}
	if v, ok := lookupEnvNonEmpty("AGYHUB_HUB_PORT"); ok {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.HubPort = n
		}
	}
	if v, ok := lookupEnvNonEmpty("AGYHUB_LISTEN"); ok {
		cfg.Listen = v
	}
	if v, ok := lookupEnvNonEmpty("AGYHUB_SERVE_PORT"); ok {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.ServePort = n
		}
	}
	if v, ok := lookupEnvNonEmpty("AGYHUB_PUBLIC_URL"); ok {
		cfg.PublicURL = v
	}
	if v, ok := lookupEnvNonEmpty("AGYHUB_AGY_BIN"); ok {
		cfg.AgyBin = v
	}
	if v, ok := lookupEnvNonEmpty("AGYHUB_PREWARM"); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.Prewarm = b
		}
	}
	if v, ok := lookupEnvNonEmpty("AGYHUB_SNAPSHOT"); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.Snapshot = b
		}
	}
}

func applyOverrides(cfg *Config, ov Overrides) {
	if ov.Tunnel != nil {
		cfg.Tunnel = *ov.Tunnel
	}
	if ov.Auth != nil {
		cfg.Auth = *ov.Auth
	}
	if ov.Token != nil {
		cfg.Token = *ov.Token
	}
	if ov.HubPort != nil {
		cfg.HubPort = *ov.HubPort
	}
	if ov.Listen != nil {
		cfg.Listen = *ov.Listen
	}
	if ov.ServePort != nil {
		cfg.ServePort = *ov.ServePort
	}
	if ov.PublicURL != nil {
		cfg.PublicURL = *ov.PublicURL
	}
	if ov.AgyBin != nil {
		cfg.AgyBin = *ov.AgyBin
	}
	if ov.Prewarm != nil {
		cfg.Prewarm = *ov.Prewarm
	}
	if ov.Snapshot != nil {
		cfg.Snapshot = *ov.Snapshot
	}
}

func lookupEnvNonEmpty(key string) (string, bool) {
	v, ok := os.LookupEnv(key)
	if !ok {
		return "", false
	}
	v = strings.TrimSpace(v)
	if v == "" {
		return "", false
	}
	return v, true
}

func (c Config) Validate() error {
	switch c.Tunnel {
	case "tailscale", "cloudflare", "none":
	default:
		return fmt.Errorf("invalid tunnel %q (expected: tailscale, cloudflare, none)", c.Tunnel)
	}
	switch c.Auth {
	case "token", "none":
	default:
		return fmt.Errorf("invalid auth %q (expected: token, none)", c.Auth)
	}
	if c.HubPort <= 0 || c.HubPort > 65535 {
		return fmt.Errorf("invalid hub-port %d", c.HubPort)
	}
	if _, err := c.ListenPort(); err != nil {
		return err
	}
	if c.ServePort <= 0 || c.ServePort > 65535 {
		return fmt.Errorf("invalid serve-port %d", c.ServePort)
	}
	return nil
}

// Save writes non-secret configuration to ~/.agyhub/config.json.
func (c Config) Save() error {
	if err := os.MkdirAll(c.StateDir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeAtomic(c.ConfigPath(), data, 0o600)
}

// EnsureToken returns the active auth token when Auth=="token":
// uses c.Token if explicitly provided (flag/env), otherwise reads ~/.agyhub/token,
// or generates and persists a new cryptographically random token.
func (c *Config) EnsureToken() (string, error) {
	if c.Auth != "token" {
		return "", nil
	}
	if strings.TrimSpace(c.Token) != "" {
		return strings.TrimSpace(c.Token), nil
	}
	if raw, err := os.ReadFile(c.TokenPath()); err == nil {
		if tok := strings.TrimSpace(string(raw)); len(tok) >= 8 {
			c.Token = tok
			return tok, nil
		}
	}
	return c.RotateToken()
}

// RotateToken generates and persists a brand-new 24-byte base64url token.
func (c *Config) RotateToken() (string, error) {
	if err := os.MkdirAll(c.StateDir, 0o700); err != nil {
		return "", err
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(buf)
	if err := writeAtomic(c.TokenPath(), []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	c.Token = tok
	return tok, nil
}

// SetToken writes a custom token to ~/.agyhub/token (0600).
func (c *Config) SetToken(tok string) error {
	tok = strings.TrimSpace(tok)
	if len(tok) < 8 {
		return errors.New("token must be at least 8 characters")
	}
	if err := os.MkdirAll(c.StateDir, 0o700); err != nil {
		return err
	}
	if err := writeAtomic(c.TokenPath(), []byte(tok+"\n"), 0o600); err != nil {
		return err
	}
	c.Token = tok
	return nil
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
