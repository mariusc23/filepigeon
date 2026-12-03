package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/extract"
	"github.com/mariusc23/filepigeon/internal/llm"
)

const apiKeyEnv = "FILEPIGEON_LLM_API_KEY"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		os.Exit(1)
	}
}

type globalFlags struct {
	journal string
}

func newRootCmd() *cobra.Command {
	var g globalFlags
	root := &cobra.Command{
		Use:          "filepigeon",
		Short:        "Organize files with rules and local or cloud LLMs",
		SilenceUsage: true,
	}
	root.PersistentFlags().StringVar(&g.journal, "journal", defaultJournalPath(), "path of the undo journal")
	root.AddCommand(
		newPlanCmd(&g),
		newApplyCmd(&g),
		newUndoCmd(&g),
		newWatchCmd(&g),
		newServeCmd(),
	)
	return root
}

func defaultJournalPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "filepigeon", "journal.jsonl")
}

type llmFlags struct {
	url   string
	model string
}

func (f *llmFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.url, "llm-url", "http://localhost:11434/v1", "OpenAI-compatible API base URL (API key from $"+apiKeyEnv+")")
	cmd.Flags().StringVar(&f.model, "model", "", "LLM model for files the rules cannot classify; empty uses rules only")
}

func (f *llmFlags) planner(dest string) core.Planner {
	chain := core.Chain{core.DefaultExtensionRules}
	if f.model != "" {
		chain = append(chain, &llm.Classifier{
			Client:     &llm.Client{BaseURL: f.url, APIKey: os.Getenv(apiKeyEnv), Model: f.model},
			Categories: core.DefaultCategories,
			Extract:    extract.Default().Text,
			TextLimit:  4000,
		})
	}
	return core.Planner{Dest: dest, Classifier: chain}
}

func printPlan(w io.Writer, p core.Plan) {
	if len(p.Moves) == 0 {
		fmt.Fprintln(w, "Nothing to move.")
	}
	for _, m := range p.Moves {
		fmt.Fprintf(w, "%s → %s  (%s)\n", m.From, m.To, m.Reason)
	}
	if len(p.Skipped) > 0 {
		fmt.Fprintf(w, "%d file(s) not classified.\n", len(p.Skipped))
	}
}
