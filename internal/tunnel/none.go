package tunnel

import (
	"fmt"
	"net"
	"strings"

	"github.com/what1f/agyhub/internal/config"
)

type None struct{}

func (None) Kind() string { return "none" }

func (None) Start(cfg config.Config) (Result, error) {
	if cfg.PublicURL != "" {
		return Result{Kind: "none", PublicURL: cfg.PublicURL}, nil
	}
	port, err := cfg.ListenPort()
	if err != nil {
		return Result{}, err
	}
	host := cfg.Listen[:strings.LastIndex(cfg.Listen, ":")]
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		if lan := detectLANIP(); lan != "" {
			host = lan
		} else {
			host = "127.0.0.1"
		}
	}
	return Result{
		Kind:      "none",
		PublicURL: fmt.Sprintf("http://%s:%d", host, port),
	}, nil
}

func (None) Stop(_ config.Config, _ int) error { return nil }

func detectLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
				continue
			}
			return v4.String()
		}
	}
	return ""
}
