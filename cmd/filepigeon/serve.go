package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/daemon"
	"github.com/mariusc23/filepigeon/internal/server"
	"github.com/mariusc23/filepigeon/internal/state"
	"github.com/mariusc23/filepigeon/web"
)

type serveRuntime struct {
	app   *app
	store *state.Store
	dirs  []string
	ff    *folderFlags
	opts  daemonOptions
	hub   *server.Hub
	fatal chan error
	// life is the context of serve itself. Each daemon runs under it, never
	// under the context of the request that caused a reload, because that
	// context ends when the request ends.
	life context.Context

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
func (r *serveRuntime) Reload() error {
	err := r.load()
	if err == nil || errors.Is(err, errUnchanged) {
		return nil
	}
	err = fmt.Errorf("config not loaded; the previous config stays active: %w", err)
	slog.Error("reload", "err", err)
	r.hub.Publish(server.Event{Type: "config", Data: map[string]any{"error": err.Error()}})
	return err
}

var errUnchanged = errors.New("config did not change")

func (r *serveRuntime) load() error {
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
	if len(cfg.Folders) > 0 || len(r.dirs) > 0 {
		if targets, err = r.app.targets(cfg, r.dirs, r.ff, r.store); err != nil {
			return err
		}
	}
	d, err := r.app.newDaemon(targets, r.store, r.opts)
	if err != nil {
		return err
	}
	r.start(cfg, version, d)
	r.hub.Publish(server.Event{Type: "config", Data: map[string]any{"version": version}})
	return nil
}

func (r *serveRuntime) start(cfg *config.Config, version string, d *daemon.Daemon) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stop != nil {
		r.stop()
	}
	runCtx, cancel := context.WithCancel(r.life)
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

// Preview plans one folder with a config that is not saved, such as a draft
// in the editor. Without the model, rules that need a category never match.
func (r *serveRuntime) Preview(ctx context.Context, data []byte, folder string, useModel bool) (core.Plan, error) {
	cfg, err := config.Parse(r.app.configFile(), data)
	if err != nil {
		return core.Plan{}, err
	}
	if err := cfg.Validate(); err != nil {
		return core.Plan{}, err
	}
	return r.app.previewFolder(ctx, cfg, folder, useModel, r.store)
}

// Suggest asks the model outside the daemon's worker: it changes no file,
// and a slow model must not hold up the folder runs.
func (r *serveRuntime) Suggest(ctx context.Context, req server.SuggestRequest) (server.SuggestResult, error) {
	in := suggestInput{folder: req.Folder, prompt: req.Prompt, provider: req.Provider, metadataOnly: req.MetadataOnly}
	if req.YAML != nil {
		in.yaml = []byte(*req.YAML)
	} else {
		data, err := os.ReadFile(r.app.configFile())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return server.SuggestResult{}, err
		}
		in.yaml = data
	}
	return r.app.suggest(ctx, in, r.store)
}

// Organize runs on the daemon's worker, so that it never plans or changes
// files at the same time as a folder run.
// A config reload replaces the daemon, and the new one takes a moment to start
// its worker, so Organize waits for it.
func (r *serveRuntime) Organize(ctx context.Context, paths []string) (server.OrganizeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		r.mu.Lock()
		cfg, d := r.cfg, r.d
		r.mu.Unlock()
		var (
			res server.OrganizeResult
			err error
		)
		derr := d.Do(ctx, func(jobCtx context.Context) {
			res, err = r.app.organize(jobCtx, cfg, paths, r.ff, r.store, r.opts)
		})
		if !errors.Is(derr, daemon.ErrNotRunning) {
			return res, cmp.Or(derr, err)
		}
		select {
		case <-ctx.Done():
			return res, derr
		case <-time.After(100 * time.Millisecond):
		}
	}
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
			r.Reload()
		}
	}
}

func (a *app) runDaemon(ctx context.Context, addr string, dirs []string, ff *folderFlags, o daemonOptions) error {
	unlock, err := a.lockDaemon()
	if err != nil {
		return err
	}
	defer unlock()
	store, err := a.openStore()
	if err != nil {
		return err
	}
	defer store.Close()
	token, err := server.LoadToken(a.tokenPath())
	if err != nil {
		return err
	}
	hub := &server.Hub{}
	o.files = &sync.Mutex{}
	o.onRun = func(r runResult) {
		data := map[string]any{"folder": r.Folder, "applied": r.Applied, "queued": r.Queued}
		if r.Applied > 0 {
			data["plan_id"] = r.PlanID
			data["files"] = r.Files
		}
		if r.Err != nil {
			data["error"] = r.Err.Error()
		}
		hub.Publish(server.Event{Type: "run", Data: data})
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rt := &serveRuntime{app: a, store: store, dirs: dirs, ff: ff, opts: o, hub: hub, fatal: make(chan error, 1), life: ctx}
	if err := rt.load(); err != nil {
		return err
	}
	defer rt.Stop()

	ui := web.FS()
	if o.uiDir != "" {
		ui = os.DirFS(o.uiDir)
	}
	api := &server.Server{
		Store:    store,
		Config:   rt.Config,
		Reload:   rt.Reload,
		Files:    o.files,
		Trash:    newTrash(),
		Token:    token,
		UI:       ui,
		Hub:      hub,
		Trigger:  rt.Trigger,
		Preview:  rt.Preview,
		Organize: rt.Organize,
		Suggest:  rt.Suggest,

		WebAccessOverride: o.webAccess,
		Detect: func(ctx context.Context) []config.Server {
			return config.Detect(ctx, config.LocalServers)
		},
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil && o.anyPort {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	api.Addr = ln.Addr().String()
	srv := &http.Server{
		Handler:           api.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// Event streams stay open, so Shutdown can only finish when
		// their requests end with the daemon.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	if err := a.writeDaemonInfo(api.Addr); err != nil {
		ln.Close()
		return err
	}
	defer a.removeDaemonInfo()

	httpErr := make(chan error, 1)
	go func() { httpErr <- srv.Serve(ln) }()
	go func() {
		if err := rt.watchConfig(ctx); err != nil {
			slog.Warn("config changes need a restart", "err", err)
		}
	}()
	slog.Info("serving", "addr", "http://"+api.Addr, "open", "filepigeon open")

	var errs []error
	select {
	case err := <-httpErr:
		errs = append(errs, err)
	case err := <-rt.fatal:
		errs = append(errs, err)
	case <-ctx.Done():
	}
	cancel()
	rt.Stop()
	shutdownCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	return errors.Join(append(errs, srv.Shutdown(shutdownCtx))...)
}
