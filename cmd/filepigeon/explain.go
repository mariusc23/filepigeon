package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/extract"
	"github.com/mariusc23/filepigeon/internal/photo"
)

func newExplainCmd(a *app) *cobra.Command {
	var ff folderFlags
	cmd := &cobra.Command{
		Use:   "explain <file>",
		Short: "Show the signals, rules and model answer that decide what happens to a file",
		Args:  cobra.ExactArgs(1),
		ValidArgsFunction: func(_ *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return nil, cobra.ShellCompDirectiveDefault
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			f, err := core.Stat(path)
			if err != nil {
				return err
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
			targets, err := a.targets(cfg, []string{filepath.Dir(path)}, &ff, store)
			if err != nil {
				return err
			}
			t := targets[0]

			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			row := func(k, v string) {
				if v != "" {
					fmt.Fprintf(w, "%s\t%s\n", k, v)
				}
			}
			row("File", tildePath(f.Path))
			row("Type", f.Type)
			if f.Bundle {
				row("Bundle", "yes, moved as one item")
			} else {
				row("Size", fmt.Sprintf("%d bytes", f.Size))
			}
			row("Modified", f.ModTime.Format(time.DateTime))
			if !f.Added.IsZero() {
				row("Added", f.Added.Format(time.DateTime))
			}
			row("Source", f.Source)
			if f.Screenshot {
				row("Screenshot", "yes")
			}
			if strings.HasPrefix(f.Type, "image/") || strings.HasPrefix(f.Type, "video/") {
				taken := "unknown"
				if t, ok := photo.Taken(f.Path, f.Type); ok {
					taken = t.Format(time.DateTime)
				}
				row("Taken", taken)
			}
			folder := tildePath(t.folder.Path) + " (not in config: default rules, review mode)"
			if t.configured {
				folder = fmt.Sprintf("%s (mode %s)", tildePath(t.folder.Path), t.folder.Mode)
			}
			row("Folder", folder)
			w.Flush()

			d, err := t.planner.Decide(cmd.Context(), f)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "\nRules (first match wins):")
			if len(t.planner.Rules) == 0 {
				fmt.Fprintln(out, "  none")
			}
			first := true
			for _, r := range t.planner.Rules {
				mark := "·"
				switch {
				case !r.Match(f):
				case len(r.ModelCategories) > 0 && (d.Answer == nil || !slices.Contains(r.ModelCategories, d.Answer.Category)):
				case first:
					mark, first = "✓ used", false
				default:
					mark = "✓"
				}
				fmt.Fprintf(out, "  %-7s %s%s\n", mark, r.Name, ruleTarget(r))
			}

			fmt.Fprintln(out, "\nModel:")
			if f.Ext() == ".pdf" && t.planner.Model != nil && !t.folder.MetadataOnly {
				if err := extract.CheckPDF(); err != nil {
					fmt.Fprintf(out, "  %v; the model sees only metadata\n", err)
				}
			}
			switch {
			case d.Answer != nil:
				fmt.Fprintf(out, "  %s\n", d.Answer.Reason)
				if d.Answer.Category != "" {
					fmt.Fprintf(out, "  category  %s\n", d.Answer.Category)
				}
				keys := make([]string, 0, len(d.Answer.Fields))
				for k := range d.Answer.Fields {
					keys = append(keys, k)
				}
				slices.Sort(keys)
				for _, k := range keys {
					fmt.Fprintf(out, "  %-9s %s\n", k, d.Answer.Fields[k])
				}
			case t.planner.Model == nil:
				fmt.Fprintln(out, "  not configured")
			default:
				fmt.Fprintln(out, "  not needed")
			}

			plan, err := t.planner.Build(cmd.Context(), []core.File{f})
			if err != nil {
				return err
			}
			fmt.Fprintln(out, "\nResult:")
			printPlan(out, t.folder, plan)
			return nil
		},
	}
	ff.register(cmd)
	return cmd
}

func ruleTarget(r core.Rule) string {
	var parts []string
	if len(r.ModelCategories) > 0 {
		parts = append(parts, "if category is "+strings.Join(r.ModelCategories, " or "))
	}
	switch {
	case r.Trash:
		parts = append(parts, "trash")
	case r.Keep:
		parts = append(parts, "keep")
	case !r.Dir.IsZero():
		parts = append(parts, "move to "+r.Dir.String())
	case r.Category != "":
		parts = append(parts, "category "+r.Category)
	}
	if !r.Rename.IsZero() {
		parts = append(parts, "rename "+r.Rename.String())
	}
	if len(parts) == 0 {
		return ""
	}
	return " → " + strings.Join(parts, ", ")
}
