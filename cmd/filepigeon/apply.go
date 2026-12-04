package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/core"
)

func newApplyCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "apply <plan.json>",
		Short: "Apply every action in a plan written by `plan -o`, including the ones marked for review",
		Args:  cobra.ExactArgs(1),
		ValidArgsFunction: func(_ *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return []cobra.Completion{"json"}, cobra.ShellCompDirectiveFilterFileExt
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			var plan core.Plan
			if err := json.Unmarshal(data, &plan); err != nil {
				return fmt.Errorf("read plan: %w", err)
			}
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			c, err := a.daemon(cmd.Context())
			if err != nil {
				return err
			}
			return applyPlan(cmd.Context(), cmd.OutOrStdout(), c, store, plan)
		},
	}
}

func newUndoCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:               "undo [plan-id]",
		Short:             "Reverse the last applied plan, or the plan with this ID",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			planID := ""
			if len(args) == 1 {
				planID = args[0]
			}
			c, err := a.daemon(cmd.Context())
			if err != nil {
				return err
			}
			if c != nil {
				var res result
				path := "/api/undo"
				if planID != "" {
					path = "/api/history/" + url.PathEscape(planID) + "/undo"
				}
				err := c.do(cmd.Context(), http.MethodPost, path, nil, &res)
				if isStatus(err, http.StatusConflict) {
					fmt.Fprintln(cmd.OutOrStdout(), "Nothing to undo.")
					return nil
				}
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Reversed %d action(s) from plan %s.\n", res.Reverted, res.PlanID)
				return res.err()
			}
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			id, n, err := core.UndoPlan(store, newTrash(), planID)
			if errors.Is(err, core.ErrNothingToUndo) {
				fmt.Fprintln(cmd.OutOrStdout(), "Nothing to undo.")
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Reversed %d action(s) from plan %s.\n", n, id)
			return err
		},
	}
}
