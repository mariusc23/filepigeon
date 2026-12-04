package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/mariusc23/filepigeon/internal/server"
)

type daemonInfo struct {
	Addr string `json:"addr"`
	PID  int    `json:"pid"`
}

func (a *app) daemonInfoPath() string {
	return filepath.Join(filepath.Dir(a.statePath), "daemon.json")
}

var errLocked = errors.New("locked")

type lockedError struct{ msg string }

func (e lockedError) Error() string        { return e.msg }
func (e lockedError) Is(target error) bool { return target == errLocked }

// lockDaemon makes sure that one daemon at most runs on a state database. The
// kernel drops the lock when the process ends, so a crash leaves no stale lock.
func (a *app) lockDaemon() (func(), error) {
	dir := filepath.Dir(a.statePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	unlock, err := lockFile(filepath.Join(dir, "daemon.lock"))
	if errors.Is(err, errLocked) {
		where := "another filepigeon serve or watch"
		if info, err := a.readDaemonInfo(); err == nil {
			where += fmt.Sprintf(" (PID %d, %s)", info.PID, info.Addr)
		}
		return nil, lockedError{fmt.Sprintf("%s already runs on %s; stop it first", where, a.statePath)}
	}
	return unlock, err
}

func (a *app) daemonLocked() bool {
	unlock, err := lockFile(filepath.Join(filepath.Dir(a.statePath), "daemon.lock"))
	if err != nil {
		return errors.Is(err, errLocked)
	}
	unlock()
	return false
}

func (a *app) writeDaemonInfo(addr string) error {
	data, err := json.Marshal(daemonInfo{Addr: addr, PID: os.Getpid()})
	if err != nil {
		return err
	}
	return os.WriteFile(a.daemonInfoPath(), data, 0o600)
}

// removeDaemonInfo removes the file only when this process wrote it. A second
// serve that failed to start must not hide the first one.
func (a *app) removeDaemonInfo() {
	if info, err := a.readDaemonInfo(); err == nil && info.PID == os.Getpid() {
		os.Remove(a.daemonInfoPath())
	}
}

func (a *app) readDaemonInfo() (daemonInfo, error) {
	var info daemonInfo
	data, err := os.ReadFile(a.daemonInfoPath())
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(data, &info)
}

type client struct {
	base  string
	token string
	http  *http.Client
}

// daemon returns a client for the running daemon, or nil when no daemon runs
// or --no-daemon is set. A daemon that runs but does not answer is an error,
// because a change made here could then race with its runs.
func (a *app) daemon(ctx context.Context) (*client, error) {
	if a.noDaemon {
		return nil, nil
	}
	c := a.reachDaemon(ctx)
	if c == nil && a.daemonLocked() {
		return nil, errors.New("a filepigeon daemon runs but its API does not answer; wait, stop it, or use --no-daemon")
	}
	return c, nil
}

func (a *app) reachDaemon(ctx context.Context) *client {
	info, err := a.readDaemonInfo()
	if err != nil || info.Addr == "" {
		return nil
	}
	c := &client{base: "http://" + info.Addr, http: &http.Client{Timeout: 10 * time.Minute}}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/health", nil)
	if err != nil {
		return nil
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	if c.token, err = server.LoadToken(a.tokenPath()); err != nil {
		return nil
	}
	return c
}

type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

func isStatus(err error, code int) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.code == code
}

func (c *client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("filepigeon daemon at %s: %w", c.base, err)
	}
	// Read the body to the end, so that the transport can use the
	// connection again and does not open a new one for the next request.
	defer func() {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}()
	if resp.StatusCode >= 300 {
		var e struct{ Error string }
		json.NewDecoder(resp.Body).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return &apiError{code: resp.StatusCode, msg: e.Error}
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// result is the answer of the API calls that change files. Error holds the
// error of a change that was partly done.
type result struct {
	PlanID   string `json:"plan_id"`
	Applied  int    `json:"applied"`
	Done     int    `json:"done"`
	Reverted int    `json:"reverted"`
	Error    string `json:"error"`
}

func (r result) err() error {
	if r.Error == "" {
		return nil
	}
	return errors.New(r.Error)
}
