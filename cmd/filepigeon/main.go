package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/extract"
	"github.com/mariusc23/filepigeon/internal/llm"
	"github.com/mariusc23/filepigeon/internal/photo"
	"github.com/mariusc23/filepigeon/internal/state"
	"github.com/mariusc23/filepigeon/internal/trash"
)

const apiKeyEnv = "FILEPIGEON_LLM_API_KEY"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		os.Exit(1)
	}
}

// extraCommands holds the commands of optional build tags, such as the
// desktop app.
var extraCommands []func(*app) *cobra.Command

type app struct {
	configPath string
	statePath  string
	noDaemon   bool
}

func newRootCmd() *cobra.Command {
	a := &app{}
	root := &cobra.Command{
		Use:          "filepigeon",
		Short:        "Organize files with rules and local or cloud LLMs",
		Version:      appVersion(),
		SilenceUsage: true,
	}
	root.PersistentFlags().StringVar(&a.configPath, "config", "", "config file (default "+config.DefaultPath()+")")
	root.PersistentFlags().BoolVar(&a.noDaemon, "no-daemon", false, "do not send changes to a running filepigeon serve or watch")
	root.PersistentFlags().StringVar(&a.statePath, "state", defaultStatePath(), "state database (journal and LLM cache)")
	root.AddCommand(
		newPlanCmd(a),
		newApplyCmd(a),
		newUndoCmd(a),
		newWatchCmd(a),
		newRunCmd(a),
		newOrganizeCmd(a),
		newSuggestCmd(a),
		newRecipeCmd(a),
		newExplainCmd(a),
		newConfigCmd(a),
		newReviewCmd(a),
		newPauseCmd(a, true),
		newPauseCmd(a, false),
		newStatusCmd(a),
		newOpenCmd(a),
		newServeCmd(a),
	)
	for _, cmd := range extraCommands {
		root.AddCommand(cmd(a))
	}
	completeFlag(root, "config", completeExt("yaml", "yml"))
	completeFlag(root, "state", completeExt("db"))
	for _, cmd := range root.Commands() {
		if cmd.Flags().Lookup("llm-url") != nil {
			completeFlag(cmd, "llm-url", a.completeLLMURL)
		}
	}
	completeNothing(root)
	return root
}

func defaultStatePath() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "filepigeon", "state.db")
}

func (a *app) loadConfig() (*config.Config, error) {
	if a.configPath != "" {
		return config.Load(a.configPath)
	}
	cfg, err := config.Load(config.DefaultPath())
	if errors.Is(err, fs.ErrNotExist) {
		return &config.Config{Path: config.DefaultPath()}, nil
	}
	return cfg, err
}

func (a *app) tokenPath() string {
	return filepath.Join(filepath.Dir(a.statePath), "token")
}

func (a *app) openStore() (*state.Store, error) {
	return state.Open(a.statePath)
}

type folderFlags struct {
	dest         string
	llmURL       string
	model        string
	rename       string
	autoRename   bool
	metadataOnly bool
	copy         bool
	recursive    bool
	fs           *pflag.FlagSet
}

func (ff *folderFlags) register(cmd *cobra.Command) {
	fs := cmd.Flags()
	ff.fs = fs
	fs.StringVar(&ff.dest, "dest", "", "folder that receives the category folders (default: the scanned folder)")
	fs.StringVar(&ff.llmURL, "llm-url", "http://localhost:11434/v1", "OpenAI-compatible API URL for --model (API key from $"+apiKeyEnv+")")
	fs.StringVar(&ff.model, "model", "", "LLM model; overrides the folder's provider")
	fs.StringVar(&ff.rename, "rename", "", `rename template, such as "{date} {vendor} {doc_type}"`)
	fs.BoolVar(&ff.autoRename, "auto-rename", false, "apply renames without review")
	fs.BoolVar(&ff.metadataOnly, "metadata-only", false, "send only file metadata to the LLM, never content")
	fs.BoolVar(&ff.copy, "copy", false, "copy files into dest and leave the originals; needs --dest outside the folder")
	fs.BoolVar(&ff.recursive, "recursive", false, "include files in subfolders; needs --dest outside the folder")
	completeFlag(cmd, "model", completeModels(ff))
	completeFlag(cmd, "dest", completeDirs)
}

func (ff *folderFlags) override(f config.Folder) (config.Folder, error) {
	if ff.fs.Changed("dest") {
		dest, err := filepath.Abs(config.ExpandPath(ff.dest))
		if err != nil {
			return f, err
		}
		f.Dest = dest
	}
	if ff.fs.Changed("rename") {
		f.Rename = ff.rename
	}
	if ff.fs.Changed("auto-rename") {
		f.AutoRename = ff.autoRename
	}
	if ff.fs.Changed("metadata-only") {
		f.MetadataOnly = ff.metadataOnly
	}
	if ff.fs.Changed("copy") {
		f.Copy = ff.copy
	}
	if ff.fs.Changed("recursive") {
		f.Recursive = ff.recursive
	}
	if ff.fs.Changed("llm-url") && ff.model == "" {
		return f, errors.New("--llm-url needs --model")
	}
	return f, f.CheckLayout()
}

type target struct {
	folder     config.Folder
	configured bool
	planner    core.Planner
}

func (a *app) targets(cfg *config.Config, dirs []string, ff *folderFlags, store *state.Store) ([]target, error) {
	var targets []target
	if len(dirs) == 0 {
		if len(cfg.Folders) == 0 {
			return nil, fmt.Errorf("no folders in %s; pass a folder or add one to the config", cfg.Path)
		}
		for _, f := range cfg.Folders {
			targets = append(targets, target{folder: f, configured: true})
		}
	}
	for _, dir := range dirs {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		f, ok := cfg.Folder(abs)
		if !ok {
			f = config.Folder{Path: abs, Dest: abs, Mode: config.ModeReview, Rules: []string{"extensions"}}
		}
		targets = append(targets, target{folder: f, configured: ok})
	}
	for i := range targets {
		t := &targets[i]
		f := t.folder
		if ff != nil {
			var err error
			if f, err = ff.override(t.folder); err != nil {
				return nil, err
			}
		}
		t.folder = f
		var err error
		if t.planner, err = a.planner(cfg, f, ff, store); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
	}
	return targets, nil
}

func (a *app) planner(cfg *config.Config, f config.Folder, ff *folderFlags, store *state.Store) (core.Planner, error) {
	rules, err := cfg.FolderRules(f)
	if err != nil {
		return core.Planner{}, err
	}
	rename, err := core.ParseTemplate(f.Rename)
	if err != nil {
		return core.Planner{}, err
	}
	p := core.Planner{Dest: f.Dest, Rules: rules, Rename: rename, AutoRename: f.AutoRename, Copy: f.Copy, Taken: photo.Taken}
	if f.Copy {
		p.WasCopied = store.WasCopied
	}

	var provider config.Provider
	switch {
	case ff != nil && ff.model != "":
		provider = config.Provider{URL: ff.llmURL, Model: ff.model, APIKeyEnv: apiKeyEnv}
	case f.Provider != "":
		var ok bool
		if provider, ok = cfg.Providers[f.Provider]; !ok {
			return core.Planner{}, fmt.Errorf("unknown provider %q", f.Provider)
		}
	default:
		return p, nil
	}
	model := &llm.Model{
		Client:     llmClient(provider, 2*time.Minute),
		Categories: cfg.CategoryList(),
		TextLimit:  4000,
	}
	if !f.MetadataOnly {
		model.Extract = extract.Default()
		if provider.Vision {
			model.Images = extract.Images{MaxSide: 1280}
		}
	}
	p.Model = &llm.Cached{Model: model, Cache: store}
	return p, nil
}

func llmClient(p config.Provider, timeout time.Duration) *llm.Client {
	c := &llm.Client{BaseURL: p.URL, Model: p.Model, HTTP: &http.Client{Timeout: timeout}}
	if p.APIKeyEnv != "" {
		c.APIKey = os.Getenv(p.APIKeyEnv)
	}
	return c
}

type unsupportedTrash struct{ err error }

func (t unsupportedTrash) Trash(string) (string, error) { return "", t.err }
func (t unsupportedTrash) Restore(string, string) error { return t.err }

func newTrash() core.Trash {
	t, err := trash.New()
	if err != nil {
		return unsupportedTrash{err}
	}
	return t
}
