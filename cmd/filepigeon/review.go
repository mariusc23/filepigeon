package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/state"
)

func newReviewCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "review",
		Short: "List the actions that wait for review",
		Long:  "List the actions that wait for review. `serve` and `watch` fill the queue.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			items, err := store.Queue("")
			if err != nil {
				return err
			}
			printQueue(cmd.OutOrStdout(), items)
			return nil
		},
	}
	cmd.AddCommand(newDecideCmd(a, "approve", "Apply queued items; `undo` reverses them as one plan"))
	cmd.AddCommand(newDecideCmd(a, "reject", "Drop queued items; a rejected file stays out of the queue until it changes"))
	return cmd
}

func newDecideCmd(a *app, verb, short string) *cobra.Command {
	var all bool
	var folder string
	cmd := &cobra.Command{
		Use:               verb + " [id...]",
		Short:             short,
		ValidArgsFunction: a.completeQueueIDs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) > 0) {
				return errors.New("give item ids or --all")
			}
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			items, err := selectItems(store, args, all, folder)
			if err != nil {
				return err
			}
			if len(items) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "Nothing to "+verb+".")
				return nil
			}
			c, err := a.daemon(cmd.Context())
			if err != nil {
				return err
			}
			if verb == "reject" {
				if err := reject(cmd.Context(), c, store, items); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Rejected %d item(s).\n", len(items))
				return nil
			}
			return approve(cmd.Context(), cmd.OutOrStdout(), c, store, items)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "every queued item")
	cmd.Flags().StringVar(&folder, "folder", "", "with --all: only the items of this folder")
	completeFlag(cmd, "folder", a.completeQueueFolders)
	return cmd
}

func selectItems(store *state.Store, ids []string, all bool, folder string) ([]state.QueueItem, error) {
	if all {
		if folder != "" {
			abs, err := filepath.Abs(config.ExpandPath(folder))
			if err != nil {
				return nil, err
			}
			folder = abs
		}
		return store.Queue(folder)
	}
	var items []state.QueueItem
	for _, s := range ids {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("item id %q is not a number", s)
		}
		it, err := store.QueueItem(id)
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, nil
}

func itemIDs(items []state.QueueItem) map[string]any {
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return map[string]any{"ids": ids}
}

func reject(ctx context.Context, c *client, store *state.Store, items []state.QueueItem) error {
	if c != nil {
		return c.do(ctx, http.MethodPost, "/api/queue/reject", itemIDs(items), nil)
	}
	for _, it := range items {
		if err := store.Reject(it.ID); err != nil {
			return err
		}
	}
	return nil
}

func approve(ctx context.Context, w io.Writer, c *client, store *state.Store, items []state.QueueItem) error {
	var (
		planID string
		done   int
		err    error
	)
	if c != nil {
		var res result
		if err = c.do(ctx, http.MethodPost, "/api/queue/approve", itemIDs(items), &res); err == nil {
			planID, done, err = res.PlanID, res.Done, res.err()
		}
	} else {
		planID, done, err = store.Approve(items, newTrash())
	}
	if planID != "" {
		fmt.Fprintf(w, "Applied %d of %d item(s) as plan %s.\n", done, len(items), planID)
	}
	return err
}

func printQueue(w io.Writer, items []state.QueueItem) {
	if len(items) == 0 {
		fmt.Fprintln(w, "Nothing waits for review.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	folder := ""
	for _, it := range items {
		if it.Folder != folder {
			folder = it.Folder
			tw.Flush()
			fmt.Fprintln(w, tildePath(folder))
		}
		rel := func(p string) string {
			if r, err := filepath.Rel(folder, p); err == nil && !strings.HasPrefix(r, "..") {
				return r
			}
			return tildePath(p)
		}
		for i, a := range it.Actions {
			id := ""
			if i == 0 {
				id = strconv.FormatInt(it.ID, 10)
			}
			to := "→ " + rel(a.To)
			switch a.Kind {
			case core.KindTrash:
				to = ""
			case core.KindTag:
				to = "+ " + strings.Join(a.Tags, ", ")
			}
			kind := string(a.Kind)
			if a.Review {
				kind = "rename"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", id, kind, rel(a.From), to, a.Reason)
		}
		if it.Status == state.StatusFailed {
			fmt.Fprintf(tw, "  \tfailed\t%s\t\t\n", it.Error)
		}
	}
	tw.Flush()
	fmt.Fprintln(w, "Approve with `filepigeon review approve <id>...` or --all; reject with `filepigeon review reject`.")
}

func newPauseCmd(a *app, pause bool) *cobra.Command {
	verb, short := "resume", "Resume folders, or every folder without arguments"
	if pause {
		verb, short = "pause", "Pause folders, or every folder without arguments; a running daemon skips them"
	}
	return &cobra.Command{
		Use:               verb + " [folder...]",
		Short:             short,
		ValidArgsFunction: completeDirs,
		RunE: func(cmd *cobra.Command, args []string) error {
			title := strings.ToUpper(verb[:1]) + verb[1:]
			c, err := a.daemon(cmd.Context())
			if err != nil {
				return err
			}
			if c != nil {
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
					if err := c.do(cmd.Context(), http.MethodPost, "/api/"+verb, map[string]string{"path": p}, nil); err != nil {
						return err
					}
					if p == "" {
						fmt.Fprintf(cmd.OutOrStdout(), "%sd every folder.\n", title)
					} else {
						fmt.Fprintf(cmd.OutOrStdout(), "%sd %s.\n", title, tildePath(p))
					}
				}
				return nil
			}
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			if len(args) == 0 {
				if pause {
					err = store.SetPaused(state.AllFolders, true)
				} else {
					err = store.ResumeAll()
				}
				if err == nil {
					fmt.Fprintf(cmd.OutOrStdout(), "%sd every folder.\n", title)
				}
				return err
			}
			for _, dir := range args {
				abs, err := filepath.Abs(config.ExpandPath(dir))
				if err != nil {
					return err
				}
				if err := store.SetPaused(abs, pause); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%sd %s.\n", title, tildePath(abs))
			}
			return nil
		},
	}
}

func newStatusCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show each configured folder: mode, schedule, pause, last run and queue",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			out := cmd.OutOrStdout()
			switch info, _ := a.readDaemonInfo(); {
			case a.reachDaemon(cmd.Context()) != nil:
				fmt.Fprintf(out, "A filepigeon daemon (PID %d) runs at http://%s.\n", info.PID, info.Addr)
			case a.daemonLocked():
				fmt.Fprintln(out, "A filepigeon daemon runs, but its API does not answer.")
			default:
				fmt.Fprintln(out, "No filepigeon daemon runs. Folders run only with `serve`, `watch` or `run`.")
			}
			if all, err := store.Folder(state.AllFolders); err != nil {
				return err
			} else if all.Paused {
				fmt.Fprintln(out, "Every folder is paused. Run `filepigeon resume`.")
			}
			if len(cfg.Folders) == 0 {
				fmt.Fprintf(out, "No folders in %s.\n", tildePath(cfg.Path))
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "FOLDER\tMODE\tRUNS\tLAST RUN\tAPPLIED (TOTAL)\tQUEUED\t")
			for _, f := range cfg.Folders {
				st, err := store.Folder(f.Path)
				if err != nil {
					return err
				}
				items, err := store.Queue(f.Path)
				if err != nil {
					return err
				}
				runs := "on change"
				if f.Schedule != "" {
					runs = f.Schedule
				}
				if st.Paused {
					runs = "paused"
				}
				last := "never"
				if !st.LastRun.IsZero() {
					last = time.Since(st.LastRun).Round(time.Second).String() + " ago"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%d\t\n", tildePath(f.Path), f.Mode, runs, last, st.Applied, len(items))
				if st.LastError != "" {
					fmt.Fprintf(tw, "  error: %s\t\t\t\t\t\t\n", st.LastError)
				}
			}
			return tw.Flush()
		},
	}
}
