//go:build !darwin && !linux && !windows

package config

func placeDir(name, home string) string { return homeDir(name, home) }
