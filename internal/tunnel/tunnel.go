package tunnel

import (
	"fmt"

	"github.com/what1f/agyhub/internal/config"
)

// Result describes an active tunnel endpoint.
type Result struct {
	Kind      string `json:"kind"`
	PublicURL string `json:"public_url"`
	PID       int    `json:"pid,omitempty"`
}

// Provider manages exposing the local proxy port.
type Provider interface {
	Kind() string
	Start(cfg config.Config) (Result, error)
	Stop(cfg config.Config, prevPID int) error
}

func New(kind string) (Provider, error) {
	switch kind {
	case "tailscale":
		return Tailscale{}, nil
	case "cloudflare":
		return Cloudflare{}, nil
	case "none":
		return None{}, nil
	default:
		return nil, fmt.Errorf("unknown tunnel kind %q", kind)
	}
}
