package main

import (
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestHelperProcess is not a test. The other tests start the test binary
// with it as a fake helper.
func TestHelperProcess(t *testing.T) {
	addr := os.Getenv("FP_HELPER_ADDR")
	if addr == "" {
		t.Skip("only runs as a helper")
	}
	if marker := os.Getenv("FP_HELPER_MARKER"); marker != "" {
		os.WriteFile(marker, nil, 0o600)
	}
	if os.Getenv("FP_HELPER_FAIL") != "" {
		os.Exit(3)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		os.Exit(2)
	}
	defer ln.Close()
	io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func TestStartHelperWaitsForTheHelperAndStopsItByClosingItsInput(t *testing.T) {
	addr := freeAddr(t)
	t.Setenv("FP_HELPER_ADDR", addr)
	stop, err := startHelper(os.Args[0], addr, 10*time.Second, "-test.run=^TestHelperProcess$")
	if err != nil {
		t.Fatal(err)
	}
	if !answers(addr) {
		t.Fatal("the helper does not listen")
	}
	start := time.Now()
	stop()
	if time.Since(start) > 2*time.Second {
		t.Errorf("stop took %s, so the helper was killed, not stopped", time.Since(start))
	}
	if answers(addr) {
		t.Error("the helper still listens")
	}
}

func TestStartHelperDoesNotStartASecondHelper(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	marker := filepath.Join(t.TempDir(), "started")
	t.Setenv("FP_HELPER_ADDR", ln.Addr().String())
	t.Setenv("FP_HELPER_MARKER", marker)
	stop, err := startHelper(os.Args[0], ln.Addr().String(), time.Second, "-test.run=^TestHelperProcess$")
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if _, err := os.Stat(marker); err == nil {
		t.Error("started a helper although one answers")
	}
}

func TestStartHelperReportsAHelperThatStopsOrIsMissing(t *testing.T) {
	addr := freeAddr(t)
	t.Setenv("FP_HELPER_ADDR", addr)
	t.Setenv("FP_HELPER_FAIL", "1")
	if _, err := startHelper(os.Args[0], addr, 10*time.Second, "-test.run=^TestHelperProcess$"); err == nil {
		t.Error("no error for a helper that stopped")
	}
	if _, err := startHelper(filepath.Join(t.TempDir(), "filepigeon-fm"), addr, time.Second); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing helper: %v", err)
	}
}
