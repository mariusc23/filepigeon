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

// daemon returns a client for the running serve, or nil when serve does not
// run or --no-daemon is set.
func (a *app) daemon(ctx context.Context) *client {
	if a.noDaemon {
		return nil
	}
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
		return fmt.Errorf("filepigeon serve at %s: %w", c.base, err)
	}
	defer resp.Body.Close()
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
