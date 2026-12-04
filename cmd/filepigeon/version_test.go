package main

import (
	"bytes"
	"context"
	"testing"
)

func runVersionFlag(t *testing.T) string {
	t.Helper()
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--version"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestVersionFlagPrintsReleaseVersion(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	version = "1.2.3"

	if got, want := runVersionFlag(t), "filepigeon version 1.2.3\n"; got != want {
		t.Errorf("--version = %q, want %q", got, want)
	}
}

func TestVersionFlagFallsBackToBuildInfo(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	version = ""

	if got := runVersionFlag(t); got == "filepigeon version \n" {
		t.Errorf("--version = %q, want a version from the build info", got)
	}
}
