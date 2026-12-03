package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/daemon"
	"github.com/mariusc23/filepigeon/internal/server"
	"github.com/mariusc23/filepigeon/internal/state"
	"github.com/mariusc23/filepigeon/web"
)

type daemonOptions struct {
	debounce  time.Duration
	rescan    time.Duration
	settle    time.Duration
	setSettle bool
	forceAuto bool
	out       io.Writer
	files     *sync.Mutex
	onRun     func(folder string, applied, queued int, err error)
}

func (o *daemonOptions) register(cmd *cobra.Command) {
	cmd.Flags().DurationVar(&o.debounce, "debounce", 2*time.Second, "quiet time before a change triggers a run")
	cmd.Flags().DurationVar(&o.rescan, "rescan", 5*time.Minute, "interval of the full reconcile scan")
	cmd.Flags().DurationVar(&o.settle, "settle", 3*time.Second, "skip files modified more recently than this, unless the folder sets settle")
}

func (a *app) newDaemon(targets []target, store *state.Store, o daemonOptions) (*daemon.Daemon, error) {
	var folders []daemon.Folder
	for _, t := range targets {
		sched, err := t.folder.ParseSchedule()
		if err != nil {
			return nil, fmt.Errorf("%s: schedule: %w", t.folder.Path, err)
		}
		opts := t.folder.ScanOptions(o.settle)
		if o.setSettle {
			opts.Settle = o.settle
		}
		auto := o.forceAuto || t.folder.Mode == config.ModeAuto
		folders = append(folders, daemon.Folder{
			Path:     t.folder.Path,
			Schedule: sched,
			Run: func(ctx context.Context) (time.Duration, error) {
				return runFolder(ctx, t, opts, auto, store, o)
			},
		})
		how := "watch"
		if sched != nil {
			how = "schedule " + t.folder.Schedule
		}
		slog.Info("folder", "path", t.folder.Path, "mode", map[bool]string{true: "auto", false: "review"}[auto], "run", how)
	}
	return &daemon.Daemon{
		Folders:    folders,
		Debounce:   o.debounce,
		Rescan:     o.rescan,
		PausePoll:  5 * time.Second,
		RetryWatch: time.Minute,
		Paused: func(path string) bool {
			paused, err := store.Paused(path)
			if err != nil {
				slog.Error("read pause state", "folder", path, "err", err)
			}
			return paused
		},
		Log: slog.Default(),
	}, nil
}

func runFolder(ctx context.Context, t target, opts core.ScanOptions, auto bool, store *state.Store, o daemonOptions) (time.Duration, error) {
	path, out := t.folder.Path, o.out
	files, retry, err := core.Scan(path, opts)
	if err != nil {
		return 0, errors.Join(err, store.RecordRun(path, 0, err))
	}
	plan, err := t.planner.Build(ctx, files)
	if err != nil {
		return retry, errors.Join(err, store.RecordRun(path, 0, err))
	}

	now := core.Plan{ID: plan.ID, Created: plan.Created}
	var queue [][]core.Action
	for _, g := range plan.Groups() {
		hold := len(g)
		if auto {
			hold = slices.IndexFunc(g, func(a core.Action) bool { return a.Review })
			if hold < 0 {
				hold = len(g)
			}
			now.Actions = append(now.Actions, g[:hold]...)
			g = g[hold:]
		}
		if len(g) > 0 {
			queue = append(queue, g)
		}
	}

	if o.files != nil {
		o.files.Lock()
		defer o.files.Unlock()
	}
	applied := 0
	var applyErr error
	if len(now.Actions) > 0 {
		applied, applyErr = core.Apply(now, store, newTrash())
		if out != nil {
			printPlan(out, t.folder, now)
			fmt.Fprintf(out, "Applied %d of %d action(s) from plan %s.\n", applied, len(now.Actions), now.ID)
		}
	}
	scanned := make([]string, len(files))
	for i, f := range files {
		scanned[i] = f.Path
	}
	queued, syncErr := store.SyncQueue(path, scanned, queue)
	runErr := errors.Join(applyErr, syncErr)
	if applied > 0 || queued > 0 {
		slog.Info("run", "folder", path, "applied", applied, "queued", queued)
		if out != nil && queued > 0 {
			fmt.Fprintf(out, "%s: %d item(s) wait for `filepigeon review`.\n", tildePath(path), queued)
		}
	}
	runErr = errors.Join(runErr, store.RecordRun(path, applied, runErr))
	if o.onRun != nil {
		o.onRun(path, applied, queued, runErr)
	}
	return retry, runErr
}

func newWatchCmd(a *app) *cobra.Command {
	var (
		ff folderFlags
		o  daemonOptions
	)
	cmd := &cobra.Command{
		Use:   "watch [folder...]",
		Short: "Run folders in the foreground: apply in auto mode, queue the rest for review",
		Long: `Run each folder when it changes, or on its schedule. Auto folders apply the actions
that do not need review. Everything else goes to the review queue (` + "`filepigeon review`" + `).
Without arguments, run every folder in the config. Use serve to also run the web UI.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if c := a.daemon(cmd.Context()); c != nil {
				return fmt.Errorf("filepigeon serve runs at %s and already runs the folders in the config; stop it first", c.base)
			}
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			targets, err := a.targets(cfg, args, &ff, store)
			if err != nil {
				return err
			}
			o.setSettle = cmd.Flags().Changed("settle")
			o.out = cmd.OutOrStdout()
			d, err := a.newDaemon(targets, store, o)
			if err != nil {
				return err
			}
			return d.Run(cmd.Context())
		},
	}
	ff.register(cmd)
	o.register(cmd)
	cmd.Flags().BoolVar(&o.forceAuto, "apply", false, "apply as if every folder were in auto mode")
	return cmd
}

func newRunCmd(a *app) *cobra.Command {
	var o daemonOptions
	cmd := &cobra.Command{
		Use:   "run [folder...]",
		Short: "Run folders once, as serve does: apply in auto mode, queue the rest for review",
		Long: `Run folders once, as serve does. Without arguments, run every folder in the config.
When serve runs, it runs the folders and this command returns at once.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if c := a.daemon(cmd.Context()); c != nil {
				return runRemote(cmd, c, args)
			}
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			targets, err := a.targets(cfg, args, nil, store)
			if err != nil {
				return err
			}
			o.out = cmd.OutOrStdout()
			var errs []error
			for _, t := range targets {
				opts := t.folder.ScanOptions(o.settle)
				if cmd.Flags().Changed("settle") {
					opts.Settle = o.settle
				}
				if _, err := runFolder(cmd.Context(), t, opts, t.folder.Mode == config.ModeAuto, store, o); err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", tildePath(t.folder.Path), err))
				}
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().DurationVar(&o.settle, "settle", 3*time.Second, "skip files modified more recently than this, unless the folder sets settle")
	return cmd
}

func runRemote(cmd *cobra.Command, c *client, args []string) error {
	paths := []string{""}
	if len(args) > 0 {
		paths = nil
		for _, dir := range args {
			abs, err := filepath.Abs(config.ExpandHome(dir))
			if err != nil {
				return err
			}
			paths = append(paths, abs)
		}
	}
	for _, p := range paths {
		var res struct {
			Queued []string `json:"queued"`
		}
		if err := c.do(cmd.Context(), http.MethodPost, "/api/folders/run", map[string]string{"path": p}, &res); err != nil {
			return err
		}
		for _, q := range res.Queued {
			fmt.Fprintf(cmd.OutOrStdout(), "Queued %s in filepigeon serve.\n", tildePath(q))
		}
	}
	fmt.Fprintln(cmd.OutOrStdout(), "Follow the results with `filepigeon status` or `filepigeon open`.")
	return nil
}

func newServeCmd(a *app) *cobra.Command {
	var (
		addr string
		o    daemonOptions
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run every folder in the config, the API and the web UI",
		Long: `Run every folder in the config, the API and the web UI. Open the UI with ` + "`filepigeon open`" + `.
The config reloads when its file changes. CLI commands that change files or the queue
go through serve while it runs.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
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
			o.setSettle = cmd.Flags().Changed("settle")
			o.files = &sync.Mutex{}
			o.onRun = func(folder string, applied, queued int, err error) {
				data := map[string]any{"folder": folder, "applied": applied, "queued": queued}
				if err != nil {
					data["error"] = err.Error()
				}
				hub.Publish(server.Event{Type: "run", Data: data})
			}
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			rt := &serveRuntime{app: a, store: store, opts: o, hub: hub, fatal: make(chan error, 1)}
			if err := rt.load(ctx); err != nil {
				return err
			}
			defer rt.Stop()

			api := &server.Server{
				Store:   store,
				Config:  rt.Config,
				Reload:  rt.Reload,
				Files:   o.files,
				Trash:   newTrash(),
				Token:   token,
				UI:      web.FS(),
				Hub:     hub,
				Addr:    addr,
				Trigger: rt.Trigger,
				Detect: func(ctx context.Context) []config.Server {
					return config.Detect(ctx, config.LocalServers)
				},
			}
			srv := &http.Server{
				Addr:              addr,
				Handler:           api.Handler(),
				ReadHeaderTimeout: 10 * time.Second,
				// Event streams stay open, so Shutdown can only finish when
				// their requests end with the daemon.
				BaseContext: func(net.Listener) context.Context { return ctx },
			}
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				return fmt.Errorf("listen on %s: %w; is another filepigeon serve running?", addr, err)
			}
			if err := a.writeDaemonInfo(ln.Addr().String()); err != nil {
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
			slog.Info("serving", "addr", "http://"+ln.Addr().String(), "open", "filepigeon open")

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
		},
	}
	o.register(cmd)
	cmd.Flags().StringVar(&addr, "addr", defaultAddr, "listen address")
	return cmd
}

const defaultAddr = "127.0.0.1:7777"

func newOpenCmd(a *app) *cobra.Command {
	var addr string
	var printOnly bool
	cmd := &cobra.Command{
		Use:   "open",
		Short: "Open the web UI of a running `filepigeon serve` in the browser",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			token, err := server.LoadToken(a.tokenPath())
			if err != nil {
				return err
			}
			if info, err := a.readDaemonInfo(); err == nil && !cmd.Flags().Changed("addr") {
				addr = info.Addr
			}
			resp, err := http.Get("http://" + addr + "/api/health")
			if err != nil {
				return fmt.Errorf("no filepigeon serve at %s; start it with `filepigeon serve`", addr)
			}
			resp.Body.Close()
			url := "http://" + addr + "/#token=" + token
			if printOnly {
				fmt.Fprintln(cmd.OutOrStdout(), url)
				return nil
			}
			bin := "xdg-open"
			if runtime.GOOS == "darwin" {
				bin = "open"
			}
			return exec.Command(bin, url).Run()
		},
	}
	cmd.Flags().StringVar(&addr, "addr", defaultAddr, "address of the running serve")
	cmd.Flags().BoolVar(&printOnly, "print", false, "print the URL, which holds the token, instead of opening it")
	return cmd
}
