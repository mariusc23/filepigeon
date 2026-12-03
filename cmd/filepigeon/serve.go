package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/daemon"
	"github.com/mariusc23/filepigeon/internal/server"
	"github.com/mariusc23/filepigeon/internal/state"
)

type serveRuntime struct {
	app   *app
	store *state.Store
	opts  daemonOptions
	hub   *server.Hub
	fatal chan error

	mu      sync.Mutex
	cfg     *config.Config
	version string
	d       *daemon.Daemon
	stop    func()
}

func (r *serveRuntime) Config() *config.Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

func (r *serveRuntime) Trigger(path string) bool {
	r.mu.Lock()
	d := r.d
	r.mu.Unlock()
	return d != nil && d.Trigger(path)
}

// Reload reads the config file and restarts the daemon when the content
// changed. An invalid config leaves the running daemon as it is.
func (r *serveRuntime) Reload(ctx context.Context) error {
	err := r.load(ctx)
	if err == nil || errors.Is(err, errUnchanged) {
		return nil
	}
	err = fmt.Errorf("config not loaded; the previous config stays active: %w", err)
	slog.Error("reload", "err", err)
	r.hub.Publish(server.Event{Type: "config", Data: map[string]any{"error": err.Error()}})
	return err
}

var errUnchanged = errors.New("config did not change")

func (r *serveRuntime) load(ctx context.Context) error {
	path := r.app.configFile()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	version := config.Version(data)
	r.mu.Lock()
	same := r.cfg != nil && version == r.version
	r.mu.Unlock()
	if same {
		return errUnchanged
	}
	cfg, err := config.Parse(path, data)
	if err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	var targets []target
	if len(cfg.Folders) > 0 {
		if targets, err = r.app.targets(cfg, nil, nil, r.store); err != nil {
			return err
		}
	}
	d, err := r.app.newDaemon(targets, r.store, r.opts)
	if err != nil {
		return err
	}
	r.start(ctx, cfg, version, d)
	r.hub.Publish(server.Event{Type: "config", Data: map[string]any{"version": version}})
	return nil
}

func (r *serveRuntime) start(ctx context.Context, cfg *config.Config, version string, d *daemon.Daemon) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stop != nil {
		r.stop()
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := d.Run(runCtx); err != nil && runCtx.Err() == nil {
			select {
			case r.fatal <- err:
			default:
			}
		}
	}()
	r.cfg, r.version, r.d = cfg, version, d
	r.stop = func() {
		cancel()
		<-done
	}
	slog.Info("config loaded", "path", cfg.Path, "folders", len(cfg.Folders))
}

func (r *serveRuntime) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stop != nil {
		r.stop()
		r.stop = nil
	}
}

// watchConfig reloads the config when its file changes. It watches the
// folder, because editors often save by writing a new file and renaming it.
func (r *serveRuntime) watchConfig(ctx context.Context) error {
	path := r.app.configFile()
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()
	if err := w.Add(filepath.Dir(path)); err != nil {
		return err
	}
	var timer <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case e, ok := <-w.Events:
			if !ok {
				return nil
			}
			if filepath.Clean(e.Name) == filepath.Clean(path) {
				timer = time.After(300 * time.Millisecond)
			}
		case err, ok := <-w.Errors:
			if !ok {
				return nil
			}
			slog.Warn("config watch", "err", err)
		case <-timer:
			timer = nil
			r.Reload(ctx)
		}
	}
}
