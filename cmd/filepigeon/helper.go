package main

import (
	"bufio"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// The helper gets a pipe as standard input, and stop closes the pipe. A helper
// that stops at the end of its input thus also stops when this process dies.
func startHelper(path, addr string, ready time.Duration, args ...string) (stop func(), err error) {
	noop := func() {}
	if _, err := os.Stat(path); err != nil {
		return noop, err
	}
	if answers(addr) {
		return noop, nil
	}
	r, w, err := os.Pipe()
	if err != nil {
		return noop, err
	}
	cmd := exec.Command(path, args...)
	cmd.Stdin = r
	stderr, err := cmd.StderrPipe()
	if err != nil {
		r.Close()
		w.Close()
		return noop, err
	}
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		return noop, err
	}
	r.Close()

	name := filepath.Base(path)
	exited := make(chan error, 1)
	go func() {
		lines := bufio.NewScanner(stderr)
		for lines.Scan() {
			slog.Info("helper", "name", name, "out", lines.Text())
		}
		exited <- cmd.Wait()
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			w.Close()
			select {
			case <-exited:
			case <-time.After(3 * time.Second):
				cmd.Process.Kill()
				<-exited
			}
		})
	}

	deadline := time.After(ready)
	for !answers(addr) {
		select {
		case err := <-exited:
			w.Close()
			return noop, fmt.Errorf("%s stopped: %v", name, err)
		case <-deadline:
			stop()
			return noop, fmt.Errorf("%s did not listen on %s in %s", name, addr, ready)
		case <-time.After(50 * time.Millisecond):
		}
	}
	return stop, nil
}

func answers(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
