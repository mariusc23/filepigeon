package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/extract"
	"github.com/mariusc23/filepigeon/internal/server"
	"github.com/mariusc23/filepigeon/internal/state"
	"github.com/mariusc23/filepigeon/internal/suggest"
)

// A suggestion sends a whole folder survey and the config, and asks for a
// long answer, so a local model can take much longer than for one file.
const suggestTimeout = 5 * time.Minute

func newSuggestCmd(a *app) *cobra.Command {
	var (
		prompt       string
		provider     string
		model        string
		llm          folderFlags
		metadataOnly bool
		full         bool
		asJSON       bool
	)
	cmd := &cobra.Command{
		Use:   "suggest [folder]",
		Short: "Ask the model for config rules for a folder, or for a change to the config",
		Long: `Ask the model for config rules for a folder, or for a change to the config.

With a folder, filepigeon reads the names, types, dates and subfolders in it,
and a short part of a few files, and asks the model for rules. The folder
starts in review mode. With --prompt, the model changes the config as you
describe, for example "put invoices by year under Documents".

The draft is checked like a saved config and previewed without the model.
Nothing is saved and no file moves: the YAML goes to stdout, the summary and
the preview to stderr.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeDirs,
		RunE: func(cmd *cobra.Command, args []string) error {
			in := suggestInput{prompt: prompt, provider: provider, metadataOnly: metadataOnly}
			if len(args) == 1 {
				in.folder = args[0]
			}
			if model != "" {
				in.adHoc = &config.Provider{URL: llm.llmURL, Model: model, APIKeyEnv: apiKeyEnv}
			} else if cmd.Flags().Changed("llm-url") {
				return errors.New("--llm-url needs --model")
			}
			data, err := os.ReadFile(a.configFile())
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			in.yaml = data
			store, err := a.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			res, err := a.suggest(cmd.Context(), in, store)
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}
			printSuggestion(cmd.ErrOrStderr(), res, a.configFile())
			if full {
				_, err = io.WriteString(cmd.OutOrStdout(), res.YAML)
			} else {
				_, err = io.WriteString(cmd.OutOrStdout(), res.Section)
			}
			return err
		},
	}
	f := cmd.Flags()
	f.StringVarP(&prompt, "prompt", "p", "", `the change to make, such as "put invoices by year under Documents"`)
	f.StringVar(&provider, "provider", "", "configured provider that writes the draft (default: the folder's, or the first in the config)")
	f.StringVar(&model, "model", "", "LLM model; overrides --provider")
	f.StringVar(&llm.llmURL, "llm-url", "http://localhost:11434/v1", "OpenAI-compatible API URL for --model (API key from $"+apiKeyEnv+")")
	f.BoolVar(&metadataOnly, "metadata-only", false, "send only names and metadata to the model, never file content")
	f.BoolVar(&full, "full", false, "print the whole config with the draft in it, not the draft alone")
	f.BoolVar(&asJSON, "json", false, "print the draft, the whole config and the previews as JSON")
	completeFlag(cmd, "provider", a.completeProviders)
	completeFlag(cmd, "model", completeModels(&llm))
	return cmd
}

func (a *app) completeProviders(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	cfg, err := a.loadConfig()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	for name := range cfg.Providers {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, cobra.ShellCompDirectiveNoFileComp
}

type suggestInput struct {
	yaml         []byte
	folder       string
	prompt       string
	provider     string
	adHoc        *config.Provider
	metadataOnly bool
}

func (a *app) suggest(ctx context.Context, in suggestInput, store *state.Store) (server.SuggestResult, error) {
	path := a.configFile()
	cfg, err := config.Parse(path, in.yaml)
	if err != nil {
		return server.SuggestResult{}, fmt.Errorf("the current config does not parse: %w", err)
	}
	req := suggest.Request{ConfigPath: path, Config: in.yaml, Prompt: in.prompt, Display: tildePath}
	var folder config.Folder
	if in.folder != "" {
		if req.Folder, err = filepath.Abs(config.ExpandPath(in.folder)); err != nil {
			return server.SuggestResult{}, err
		}
		if info, err := os.Stat(req.Folder); err != nil || !info.IsDir() {
			return server.SuggestResult{}, fmt.Errorf("%s is not a folder", req.Folder)
		}
		var exact bool
		folder, exact = folderOf(cfg, req.Folder)
		if exact {
			req.Folder = folder.Path
		}
	}

	name, provider, err := chooseProvider(cfg, in.provider, folder)
	if in.adHoc != nil {
		name, provider, err = "", *in.adHoc, nil
	}
	if err != nil {
		return server.SuggestResult{}, err
	}
	req.Provider = name

	if req.Folder != "" {
		var ex suggest.Extractor
		if !in.metadataOnly && !folder.MetadataOnly {
			ex = extract.Default()
		}
		if req.Survey, err = suggest.SurveyFolder(ctx, req.Folder, ex, time.Now()); err != nil {
			return server.SuggestResult{}, err
		}
	}

	res, err := suggest.Suggest(ctx, llmClient(provider, suggestTimeout), req)
	if err != nil {
		return server.SuggestResult{}, err
	}
	out := server.SuggestResult{
		Summary:  res.Summary,
		Provider: name,
		Model:    provider.Model,
		Section:  string(res.Draft.YAML()),
		YAML:     string(res.YAML),
	}
	for _, f := range res.Draft.Folders {
		abs := config.ExpandPath(f.Path)
		pv := server.SuggestPreview{Folder: abs}
		if cf, ok := res.Config.Folder(abs); ok {
			pv.Dest = cf.Dest
		}
		plan, err := a.previewFolder(ctx, res.Config, abs, false, store)
		if err != nil {
			pv.Error = err.Error()
		}
		pv.Groups, pv.Skipped, pv.AlreadyCopied, pv.Problems = plan.Groups(), plan.Skipped, plan.AlreadyCopied, plan.Problems
		out.Previews = append(out.Previews, pv)
	}
	return out, nil
}

// folderOf returns the folder of cfg that is dir, or else the nearest folder
// that holds dir, so that its provider and metadata_only apply. It compares
// folders on the disk, because macOS and Windows ignore the case of names.
func folderOf(cfg *config.Config, dir string) (f config.Folder, exact bool) {
	for d := dir; ; d = filepath.Dir(d) {
		if info, err := os.Stat(d); err == nil {
			for _, f := range cfg.Folders {
				if fi, err := os.Stat(f.Path); err == nil && os.SameFile(info, fi) {
					return f, d == dir
				}
			}
		}
		if filepath.Dir(d) == d {
			return config.Folder{}, false
		}
	}
}

// chooseProvider picks the provider that writes the draft: the one asked
// for, the folder's, the only one, or the first that a folder uses.
func chooseProvider(cfg *config.Config, name string, folder config.Folder) (string, config.Provider, error) {
	pick := func(n string) (string, config.Provider, error) {
		p, ok := cfg.Providers[n]
		if !ok {
			return "", config.Provider{}, fmt.Errorf("unknown provider %q", n)
		}
		return n, p, nil
	}
	if name != "" {
		return pick(name)
	}
	if folder.Provider != "" {
		return pick(folder.Provider)
	}
	if len(cfg.Providers) == 0 {
		return "", config.Provider{}, errors.New("the config has no provider: add one (filepigeon config init finds LM Studio and Ollama), or pass --model")
	}
	for _, f := range cfg.Folders {
		if _, ok := cfg.Providers[f.Provider]; ok {
			return pick(f.Provider)
		}
	}
	names := make([]string, 0, len(cfg.Providers))
	for n := range cfg.Providers {
		names = append(names, n)
	}
	slices.Sort(names)
	return pick(names[0])
}

// previewFolder plans one folder of cfg and returns the plan without
// applying it. Without the model, rules that need a category never match.
func (a *app) previewFolder(ctx context.Context, cfg *config.Config, folder string, useModel bool, store *state.Store) (core.Plan, error) {
	f, ok := cfg.Folder(folder)
	if !ok {
		return core.Plan{}, fmt.Errorf("%s is not in this config", folder)
	}
	if !useModel {
		f.Provider = ""
	}
	p, err := a.planner(cfg, f, nil, store)
	if err != nil {
		return core.Plan{}, err
	}
	files, _, err := core.Scan(f.Path, f.ScanOptions(0))
	if err != nil {
		return core.Plan{}, err
	}
	return p.Build(ctx, files)
}

func printSuggestion(w io.Writer, res server.SuggestResult, configPath string) {
	who := res.Model
	if res.Provider != "" {
		who = res.Provider + " (" + res.Model + ")"
	}
	fmt.Fprintf(w, "Draft by %s. Nothing is saved.\n", who)
	if res.Summary != "" {
		fmt.Fprintln(w, res.Summary)
	}
	for _, p := range res.Previews {
		fmt.Fprintln(w)
		if p.Error != "" {
			fmt.Fprintf(w, "%s: no preview: %s\n", tildePath(p.Folder), p.Error)
			continue
		}
		var plan core.Plan
		for _, g := range p.Groups {
			plan.Actions = append(plan.Actions, g...)
		}
		plan.Skipped, plan.AlreadyCopied, plan.Problems = p.Skipped, p.AlreadyCopied, p.Problems
		printPlan(w, config.Folder{Path: p.Folder, Dest: cmp.Or(p.Dest, p.Folder)}, plan)
	}
	fmt.Fprintf(w, "\nThe preview does not ask the model, so rules on a category match nothing in it.\nTo use the draft, add it to %s, or run again with --full and replace the file.\n\n", tildePath(configPath))
}
