package main

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/daemon"
	"github.com/mariusc23/filepigeon/web"
)

func newWatchCmd(a *app) *cobra.Command {
	var (
		ff       folderFlags
		applyIt  bool
		debounce time.Duration
		rescan   time.Duration
		settle   time.Duration
	)
	cmd := &cobra.Command{
		Use:   "watch [folder...]",
		Short: "Plan each folder when it changes, and apply in auto mode",
		Long:  "Plan each folder when it changes. Folders in auto mode apply the actions that do not need review. Without arguments, watch every folder in the config.",
		RunE: func(cmd *cobra.Command, args []string) error {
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

			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			var (
				wg       sync.WaitGroup
				mu       sync.Mutex
				firstErr error
			)
			for _, t := range targets {
				auto := t.folder.Mode == config.ModeAuto || applyIt
				scanOpts := t.folder.ScanOptions(settle)
				if cmd.Flags().Changed("settle") {
					scanOpts.Settle = settle
				}
				w := &daemon.Watcher{
					Dir:      t.folder.Path,
					Debounce: debounce,
					Rescan:   rescan,
					OnChange: func(ctx context.Context) time.Duration {
						files, retry, err := core.Scan(t.folder.Path, scanOpts)
						if err != nil {
							slog.Error("scan", "folder", t.folder.Path, "err", err)
							return 0
						}
						plan, err := t.planner.Build(ctx, files)
						if err != nil {
							slog.Error("plan", "folder", t.folder.Path, "err", err)
							return retry
						}
						if len(plan.Actions) == 0 {
							return retry
						}
						mu.Lock()
						defer mu.Unlock()
						printPlan(cmd.OutOrStdout(), t.folder, plan)
						if auto {
							if err := applyPlan(cmd.OutOrStdout(), store, plan.Auto()); err != nil {
								slog.Error("apply", "plan", plan.ID, "err", err)
							}
						}
						return retry
					},
				}
				slog.Info("watching", "folder", t.folder.Path, "mode", map[bool]string{true: "auto", false: "review"}[auto])
				wg.Add(1)
				go func() {
					defer wg.Done()
					if err := w.Run(ctx); err != nil {
						mu.Lock()
						if firstErr == nil {
							firstErr = err
						}
						mu.Unlock()
						cancel()
					}
				}()
			}
			wg.Wait()
			return firstErr
		},
	}
	ff.register(cmd)
	cmd.Flags().BoolVar(&applyIt, "apply", false, "apply as if every folder were in auto mode")
	cmd.Flags().DurationVar(&debounce, "debounce", 2*time.Second, "quiet time before a change triggers a plan")
	cmd.Flags().DurationVar(&rescan, "rescan", 5*time.Minute, "interval of the full reconcile scan")
	cmd.Flags().DurationVar(&settle, "settle", 3*time.Second, "skip files modified more recently than this")
	return cmd
}

func newServeCmd() *cobra.Command {
	var addr string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the HTTP API and web UI",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			srv := &http.Server{
				Addr:              addr,
				Handler:           daemon.NewHandler(web.FS()),
				ReadHeaderTimeout: 10 * time.Second,
			}
			errc := make(chan error, 1)
			go func() { errc <- srv.ListenAndServe() }()
			slog.Info("serving", "addr", "http://"+addr)
			select {
			case err := <-errc:
				return err
			case <-cmd.Context().Done():
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				return srv.Shutdown(shutdownCtx)
			}
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:7777", "listen address; the API has no auth yet, so keep it on loopback")
	return cmd
}
