package main

import "runtime/debug"

// The release workflow sets version with -ldflags "-X main.version=...".
var version string

func appVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
