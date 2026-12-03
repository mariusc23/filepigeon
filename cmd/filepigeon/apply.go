package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/core"
)

func newApplyCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "apply <plan.json>",
		Short: "Apply every action in a plan written by `plan -o`, including the ones marked for review",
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
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			return applyPlan(cmd.OutOrStdout(), store, plan)
		},
	}
}

func newUndoCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "undo",
		Short: "Reverse the last applied plan",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			id, n, err := core.Undo(store, newTrash())
			if errors.Is(err, core.ErrNothingToUndo) {
				fmt.Fprintln(cmd.OutOrStdout(), "Nothing to undo.")
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Reversed %d action(s) from plan %s.\n", n, id)
			return err
		},
	}
}
