package main

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/state"
)

// The shell waits for the completion, so a model server that does not answer
// must not block the prompt for long.
const completionTimeout = time.Second

func completeFlag(cmd *cobra.Command, name string, fn cobra.CompletionFunc) {
	if err := cmd.RegisterFlagCompletionFunc(name, fn); err != nil {
		panic(err)
	}
}

func completeDirs(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveFilterDirs
}

func completeExt(ext ...string) cobra.CompletionFunc {
	return func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return ext, cobra.ShellCompDirectiveFilterFileExt
	}
}

func completeModels(ff *folderFlags) cobra.CompletionFunc {
	return func(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		ctx, cancel := context.WithTimeout(cmd.Context(), completionTimeout)
		defer cancel()
		models, err := config.ListModels(ctx, ff.llmURL, os.Getenv(apiKeyEnv))
		if err != nil {
			cobra.CompDebugln(err.Error(), true)
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var out []cobra.Completion
		for _, m := range models {
			if !config.IsEmbedding(m) && strings.HasPrefix(m, toComplete) {
				out = append(out, m)
			}
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
}

func (a *app) completeLLMURL(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
	var out []cobra.Completion
	seen := map[string]bool{}
	add := func(url, name string) {
		if url != "" && !seen[url] {
			seen[url] = true
			out = append(out, cobra.CompletionWithDesc(url, name))
		}
	}
	if cfg, err := a.loadConfig(); err == nil {
		for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
			add(cfg.Providers[name].URL, name)
		}
	}
	for _, s := range config.LocalServers {
		add(s.URL, s.Name)
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// queueItems opens the state database only when it exists, because opening
// it creates the file and a completion must not change anything.
func (a *app) queueItems() []state.QueueItem {
	if _, err := os.Stat(a.statePath); err != nil {
		return nil
	}
	store, err := a.openStore()
	if err != nil {
		return nil
	}
	defer store.Close()
	items, err := store.Queue("")
	if err != nil {
		return nil
	}
	return items
}

func (a *app) completeQueueIDs(_ *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
	var out []cobra.Completion
	for _, it := range a.queueItems() {
		id := strconv.FormatInt(it.ID, 10)
		if !slices.Contains(args, id) {
			out = append(out, cobra.CompletionWithDesc(id, filepath.Base(it.Path)))
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func (a *app) completeQueueFolders(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
	var out []cobra.Completion
	for _, it := range a.queueItems() {
		if !slices.Contains(out, it.Folder) {
			out = append(out, it.Folder)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// completeNothing stops the shell from offering files for commands without
// arguments and for flags that are not paths.
func completeNothing(root *cobra.Command) {
	for _, cmd := range root.Commands() {
		completeNothing(cmd)
	}
	if root.ValidArgsFunction == nil && !strings.ContainsAny(root.Use, "<[") {
		root.ValidArgsFunction = cobra.NoFileCompletions
	}
	root.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
		if f.Value.Type() == "bool" {
			return
		}
		if _, ok := root.GetFlagCompletionFunc(f.Name); !ok && !pathFlags[f.Name] {
			completeFlag(root, f.Name, cobra.NoFileCompletions)
		}
	})
}

var pathFlags = map[string]bool{"output": true}
