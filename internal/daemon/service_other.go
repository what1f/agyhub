//go:build !darwin && !windows

package daemon

import (
	"fmt"

	"github.com/what1f/agyhub/internal/config"
)

func ServiceLocation() string {
	return ""
}

func InstallService(_ config.Config) (string, error) {
	return "", fmt.Errorf("auto-start service is currently supported on macOS and Windows")
}

func UninstallService() error {
	return fmt.Errorf("auto-start service is currently supported on macOS and Windows")
}

func ServiceInstalled() bool {
	return false
}
