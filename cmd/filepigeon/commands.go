package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/daemon"
	"github.com/mariusc23/filepigeon/web"
)

func newPlanCmd(g *globalFlags) *cobra.Command {
	var (
		lf    llmFlags
		dest  string
		out   string
		apply bool
	)
	cmd := &cobra.Command{
		Use:   "plan <dir>",
		Short: "Show where each file in <dir> would move",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := args[0]
			if dest == "" {
				dest = dir
			}
			files, err := core.Scan(dir)
			if err != nil {
				return err
			}
			plan, err := lf.planner(dest).Build(cmd.Context(), files)
			if err != nil {
				return err
			}
			printPlan(cmd.OutOrStdout(), plan)
			if out != "" {
				data, err := json.MarshalIndent(plan, "", "  ")
				if err != nil {
					return err
				}
				if err := os.WriteFile(out, data, 0o644); err != nil {
					return err
				}
			}
			if apply {
				return applyPlan(cmd, g, plan)
			}
			return nil
		},
	}
	lf.register(cmd)
	cmd.Flags().StringVar(&dest, "dest", "", "folder that receives the category folders (default <dir>)")
	cmd.Flags().StringVarP(&out, "output", "o", "", "write the plan as JSON to this file")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply the plan immediately")
	return cmd
}

func newApplyCmd(g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "apply <plan.json>",
		Short: "Apply a plan written by `plan -o`",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			var plan core.Plan
			if err := json.Unmarshal(data, &plan); err != nil {
				return fmt.Errorf("read plan: %w", err)
			}
			return applyPlan(cmd, g, plan)
		},
	}
}

func applyPlan(cmd *cobra.Command, g *globalFlags, plan core.Plan) error {
	j, err := core.OpenJournal(g.journal)
	if err != nil {
		return err
	}
	n, err := core.Apply(plan, j)
	fmt.Fprintf(cmd.OutOrStdout(), "Moved %d of %d file(s). Plan %s.\n", n, len(plan.Moves), plan.ID)
	return err
}

func newUndoCmd(g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "undo",
		Short: "Move back the files of the last applied plan",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			j, err := core.OpenJournal(g.journal)
			if err != nil {
				return err
			}
			id, n, err := core.Undo(j)
			if errors.Is(err, core.ErrNothingToUndo) {
				fmt.Fprintln(cmd.OutOrStdout(), "Nothing to undo.")
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Restored %d file(s) from plan %s.\n", n, id)
			return err
		},
	}
}

func newWatchCmd(g *globalFlags) *cobra.Command {
	var (
		lf       llmFlags
		dest     string
		apply    bool
		debounce time.Duration
		rescan   time.Duration
	)
	cmd := &cobra.Command{
		Use:   "watch <dir>",
		Short: "Plan, and optionally apply, each time <dir> changes",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := args[0]
			if dest == "" {
				dest = dir
			}
			planner := lf.planner(dest)
			w := &daemon.Watcher{
				Dir:      dir,
				Debounce: debounce,
				Rescan:   rescan,
				OnChange: func(ctx context.Context) {
					files, err := core.Scan(dir)
					if err != nil {
						slog.Error("scan", "dir", dir, "err", err)
						return
					}
					plan, err := planner.Build(ctx, files)
					if err != nil {
						slog.Error("plan", "dir", dir, "err", err)
						return
					}
					if len(plan.Moves) == 0 {
						return
					}
					printPlan(cmd.OutOrStdout(), plan)
					if apply {
						if err := applyPlan(cmd, g, plan); err != nil {
							slog.Error("apply", "plan", plan.ID, "err", err)
						}
					}
				},
			}
			slog.Info("watching", "dir", dir, "apply", apply)
			return w.Run(cmd.Context())
		},
	}
	lf.register(cmd)
	cmd.Flags().StringVar(&dest, "dest", "", "folder that receives the category folders (default <dir>)")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply each plan instead of only printing it")
	cmd.Flags().DurationVar(&debounce, "debounce", 2*time.Second, "quiet time before a change triggers a plan")
	cmd.Flags().DurationVar(&rescan, "rescan", 5*time.Minute, "interval of the full reconcile scan")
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
