package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/state"
)

func newPlanCmd(a *app) *cobra.Command {
	var (
		ff      folderFlags
		out     string
		asJSON  bool
		applyIt bool
	)
	cmd := &cobra.Command{
		Use:               "plan [folder...]",
		Short:             "Show what would happen to the files in each folder",
		Long:              "Show what would happen to the files in each folder. Without arguments, plan every folder in the config.",
		ValidArgsFunction: completeDirs,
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
			if out != "" && len(targets) != 1 {
				return errors.New("-o needs exactly one folder")
			}

			var plans []core.Plan
			for _, t := range targets {
				files, _, err := core.Scan(t.folder.Path, t.folder.ScanOptions(0))
				if err != nil {
					return err
				}
				plan, err := t.planner.Build(cmd.Context(), files)
				if err != nil {
					return err
				}
				plans = append(plans, plan)
				if !asJSON {
					printPlan(cmd.OutOrStdout(), t.folder, plan)
				}
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				if err := enc.Encode(plans); err != nil {
					return err
				}
			}
			if out != "" {
				data, err := json.MarshalIndent(plans[0], "", "  ")
				if err != nil {
					return err
				}
				if err := os.WriteFile(out, data, 0o644); err != nil {
					return err
				}
			}
			if !applyIt {
				return nil
			}
			c, err := a.daemon(cmd.Context())
			if err != nil {
				return err
			}
			for _, plan := range plans {
				if err := applyPlan(cmd.Context(), cmd.ErrOrStderr(), c, store, plan.Auto()); err != nil {
					return err
				}
			}
			return nil
		},
	}
	ff.register(cmd)
	cmd.Flags().StringVarP(&out, "output", "o", "", "write the plan as JSON to this file, for filepigeon apply")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the plans as JSON")
	cmd.Flags().BoolVar(&applyIt, "apply", false, "apply the actions that do not need review")
	return cmd
}

func applyPlan(ctx context.Context, w io.Writer, c *client, store *state.Store, plan core.Plan) error {
	if len(plan.Actions) == 0 {
		return nil
	}
	var (
		n   int
		err error
	)
	if c != nil {
		var res result
		if err = c.do(ctx, http.MethodPost, "/api/apply", plan, &res); err != nil {
			return err
		}
		n, err = res.Applied, res.err()
	} else {
		n, err = core.Apply(plan, store, newTrash())
	}
	fmt.Fprintf(w, "Applied %d of %d action(s) from plan %s.\n", n, len(plan.Actions), plan.ID)
	return err
}

func printPlan(w io.Writer, folder config.Folder, p core.Plan) {
	arrow := "→"
	if folder.Copy {
		arrow = "⇒ copy to"
	}
	if folder.Dest != folder.Path {
		fmt.Fprintf(w, "%s %s %s\n", tildePath(folder.Path), arrow, tildePath(folder.Dest))
	} else {
		fmt.Fprintln(w, tildePath(folder.Path))
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	rel := func(path string) string {
		for _, base := range []string{folder.Path, folder.Dest} {
			if r, err := filepath.Rel(base, path); err == nil && !strings.HasPrefix(r, "..") {
				return r
			}
		}
		return tildePath(path)
	}
	for _, a := range p.Actions {
		verb := string(a.Kind)
		if a.Review {
			verb = "review"
		}
		switch a.Kind {
		case core.KindTrash:
			fmt.Fprintf(tw, "  %s\t%s\t\t%s\n", verb, rel(a.From), a.Reason)
		case core.KindTag:
			fmt.Fprintf(tw, "  %s\t%s\t+ %s\t%s\n", verb, rel(a.From), strings.Join(a.Tags, ", "), a.Reason)
		default:
			fmt.Fprintf(tw, "  %s\t%s\t→ %s\t%s\n", verb, rel(a.From), rel(a.To), a.Reason)
		}
	}
	tw.Flush()
	if len(p.Actions) == 0 && len(p.Skipped) == 0 && len(p.AlreadyCopied) == 0 && len(p.Problems) == 0 {
		fmt.Fprintln(w, "  nothing to do")
	}
	if n := len(p.AlreadyCopied); n > 0 {
		fmt.Fprintf(w, "  %d file(s) already copied, or same content as a copied file\n", n)
	}
	if n := len(p.Skipped); n > 0 {
		fmt.Fprintf(w, "  %d file(s) left alone: no rule or category\n", n)
	}
	for _, pr := range p.Problems {
		fmt.Fprintf(w, "  could not plan %s: %s\n", rel(pr.Path), pr.Error)
	}
	if n := p.ReviewCount(); n > 0 {
		fmt.Fprintf(w, "  %d action(s) need review: `serve` and `watch` queue them for `filepigeon review`, or use `plan -o plan.json` and `apply plan.json`\n", n)
	}
}

func tildePath(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + path[len(home):]
	}
	return path
}
