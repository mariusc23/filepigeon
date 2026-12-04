package config

import (
	"os/exec"
	"path/filepath"
	"strings"
)

func placeDir(name, home string) string {
	switch name {
	case "videos":
		return filepath.Join(home, "Movies")
	case "volumes":
		return "/Volumes"
	case "screenshots":
		out, err := exec.Command("/usr/bin/defaults", "read", "com.apple.screencapture", "location").Output()
		if dir := strings.TrimSpace(string(out)); err == nil && dir != "" {
			return ExpandPath(dir)
		}
		return filepath.Join(home, "Desktop")
	}
	return homeDir(name, home)
}
