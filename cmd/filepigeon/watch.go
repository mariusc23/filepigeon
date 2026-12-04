package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/daemon"
	"github.com/mariusc23/filepigeon/internal/server"
	"github.com/mariusc23/filepigeon/internal/state"
)

type daemonOptions struct {
	debounce  time.Duration
	rescan    time.Duration
	settle    time.Duration
	setSettle bool
	forceAuto bool
	uiDir     string
	webAccess string
	out       io.Writer
	files     *sync.Mutex
	onRun     func(r runResult)
	// anyPort lets the daemon listen on a free port when addr is in use.
	anyPort bool
}

type runResult struct {
	Folder  string
	PlanID  string
	Applied int
	Files   int
	// Queued counts the review items that this run added or changed.
	// Waiting counts the files that wait for review after it.
	Queued  int
	Waiting int
	// Split counts the files in Files that also wait for review, such as a
	// file that moved and waits for its rename.
	Split int
	// Failed counts the files that the run could not plan or apply.
	Failed int
	Err    error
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
	path := t.folder.Path
	files, retry, err := core.Scan(path, opts)
	if err != nil {
		return 0, errors.Join(err, store.RecordRun(path, 0, err))
	}
	r := settle(ctx, t, files, auto, store, o)
	r.Err = errors.Join(r.Err, store.RecordRun(path, r.Applied, r.Err))
	if o.onRun != nil {
		o.onRun(r)
	}
	return retry, r.Err
}

// settle plans files, applies the actions that may run now, and queues the
// rest for review.
func settle(ctx context.Context, t target, files []core.File, auto bool, store *state.Store, o daemonOptions) runResult {
	path, out := t.folder.Path, o.out
	plan, err := t.planner.Build(ctx, files)
	if err != nil {
		return runResult{Folder: path, Failed: len(files), Err: err}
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
	failed := map[string]bool{}
	for _, pr := range plan.Problems {
		failed[pr.Path] = true
	}
	var scanned []string
	for _, f := range files {
		if !failed[f.Path] {
			scanned = append(scanned, f.Path)
		}
	}
	queued, syncErr := store.SyncQueue(path, scanned, queue)
	if applied > 0 || queued > 0 {
		slog.Info("run", "folder", path, "applied", applied, "queued", queued)
		if out != nil && queued > 0 {
			fmt.Fprintf(out, "%s: %d item(s) wait for `filepigeon review`.\n", tildePath(path), queued)
		}
	}
	done := now
	done.Actions = now.Actions[:applied]
	waits := map[string]bool{}
	for _, g := range queue {
		waits[g[0].From] = true
	}
	split := 0
	for _, g := range done.Groups() {
		if waits[g[len(g)-1].To] {
			split++
		}
	}
	return runResult{
		Folder: path, PlanID: now.ID, Applied: applied, Files: len(done.Groups()), Split: split, Queued: queued, Waiting: len(queue),
		Failed: len(failed) + len(now.Groups()) - len(done.Groups()),
		Err:    errors.Join(plan.Err(), applyErr, syncErr),
	}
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
Without arguments, run every folder in the config. Use serve to also run the web UI on a
fixed address; watch serves the API on a random local port, so the CLI can reach it.`,
		ValidArgsFunction: completeDirs,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.setSettle = cmd.Flags().Changed("settle")
			o.out = cmd.OutOrStdout()
			return a.runDaemon(cmd.Context(), "127.0.0.1:0", args, &ff, o)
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
When serve or watch runs, it runs the folders and this command returns at once.`,
		ValidArgsFunction: completeDirs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.daemon(cmd.Context())
			if err != nil {
				return err
			}
			if c != nil {
				return runRemote(cmd, c, args)
			}
			unlock, err := a.lockDaemon()
			if err != nil {
				return err
			}
			defer unlock()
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
			abs, err := filepath.Abs(config.ExpandPath(dir))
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
			fmt.Fprintf(cmd.OutOrStdout(), "Queued %s in the running daemon.\n", tildePath(q))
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
			o.setSettle = cmd.Flags().Changed("settle")
			if o.webAccess != "" && !slices.Contains(config.AccessLevels, o.webAccess) {
				return fmt.Errorf("--web-access must be one of %s", strings.Join(config.AccessLevels, ", "))
			}
			return a.runDaemon(cmd.Context(), addr, nil, nil, o)
		},
	}
	o.register(cmd)
	cmd.Flags().StringVar(&addr, "addr", defaultAddr, "listen address")
	cmd.Flags().StringVar(&o.webAccess, "web-access", "",
		"what the web UI may change: full, review (no config edits) or read; replaces web.access from the config")
	completeFlag(cmd, "web-access", cobra.FixedCompletions(config.AccessLevels, cobra.ShellCompDirectiveNoFileComp))
	cmd.Flags().StringVar(&o.uiDir, "ui-dir", "", "serve the web UI from this folder instead of the binary, for UI development")
	completeFlag(cmd, "ui-dir", completeDirs)
	if err := cmd.Flags().MarkHidden("ui-dir"); err != nil {
		panic(err)
	}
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
