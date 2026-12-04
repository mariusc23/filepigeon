package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/recipe"
	"github.com/mariusc23/filepigeon/recipes"
)

func newRecipeCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "recipe",
		Short: "Add tested rules to the config from recipes",
		Long: `A recipe is a set of rules, the categories that they use and the folder
that uses them, such as "installers" or "receipts". filepigeon has recipes
built in. --from reads recipes from a folder, or from the index.json of a
recipe repository.

"recipe add" copies the recipe into the config, with a comment that names
the recipe and its version. The config never refers to the recipe, so a
change to the recipe never changes what runs.`,
	}
	var from string
	cmd.PersistentFlags().StringVar(&from, "from", "", "a folder of recipes, or the URL of an index.json")

	load := func(cmd *cobra.Command) ([]recipe.Recipe, *recipe.Index, error) {
		switch {
		case from == "":
			rs, err := recipe.LoadDir(recipes.FS, recipe.Builtin)
			return rs, nil, err
		case strings.HasPrefix(from, "https://") || strings.HasPrefix(from, "http://"):
			idx, err := recipe.FetchIndex(cmd.Context(), from)
			return nil, &idx, err
		}
		dir, err := filepath.Abs(config.ExpandPath(from))
		if err != nil {
			return nil, nil, err
		}
		rs, err := recipe.LoadDir(os.DirFS(dir), dir)
		return rs, nil, err
	}
	find := func(cmd *cobra.Command, name string) (recipe.Recipe, error) {
		rs, idx, err := load(cmd)
		if err != nil {
			return recipe.Recipe{}, err
		}
		if idx != nil {
			return recipe.Fetch(cmd.Context(), from, *idx, name)
		}
		r, ok := recipe.Find(rs, name)
		if !ok {
			return recipe.Recipe{}, fmt.Errorf("no recipe %q; run `filepigeon recipe list`", name)
		}
		return r, nil
	}
	completeNames := func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
		rs, _ := recipe.LoadDir(recipes.FS, recipe.Builtin)
		var out []cobra.Completion
		for _, r := range rs {
			out = append(out, cobra.CompletionWithDesc(r.Name, r.Description))
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}

	var all bool
	list := &cobra.Command{
		Use:   "list",
		Short: "List the recipes for this computer",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rs, idx, err := load(cmd)
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			row := func(name, desc string, platforms []string, model bool) {
				r := recipe.Recipe{Platforms: platforms}
				if !all && !r.OnThisOS() {
					return
				}
				var notes []string
				if model {
					notes = append(notes, "needs a provider")
				}
				if len(platforms) > 0 {
					notes = append(notes, strings.Join(platforms, ", ")+" only")
				}
				if len(notes) > 0 {
					desc += " (" + strings.Join(notes, "; ") + ")"
				}
				fmt.Fprintf(w, "%s\t%s\n", name, desc)
			}
			if idx != nil {
				for _, e := range idx.Recipes {
					row(e.Name, e.Description, e.Platforms, e.NeedsModel)
				}
			}
			for _, r := range rs {
				row(r.Name, r.Description, r.Platforms, r.NeedsModel)
			}
			return w.Flush()
		},
	}
	list.Flags().BoolVar(&all, "all", false, "include recipes for other systems")

	show := &cobra.Command{
		Use:               "show <name>",
		Short:             "Print a recipe",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeNames,
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := find(cmd, args[0])
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(r.YAML())
			return err
		},
	}

	var (
		sets     []string
		folder   string
		provider string
		dryRun   bool
	)
	add := &cobra.Command{
		Use:   "add <name>",
		Short: "Copy a recipe into the config",
		Long: `Copy a recipe into the config. Its rules go to the recipe's folder, or to
--folder, before a built-in rule such as extensions. A folder that the config
does not have yet starts in review mode. A rule with the name of a different
rule in the config gets a free name, such as screenshots-2.

A recipe that needs the model uses the provider of its folder, or --provider.
When the config has no provider, or --provider names lmstudio, ollama or
apple and the config does not have it, the model server that runs on this
computer goes into the config as a provider.

The config is checked before it is saved, and the old file stays as
config.yaml.bak. A running serve, watch or app loads the new config.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeNames,
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := find(cmd, args[0])
			if err != nil {
				return err
			}
			params := map[string]string{}
			for _, s := range sets {
				k, v, ok := strings.Cut(s, "=")
				if !ok {
					return fmt.Errorf("--set %q: use name=value", s)
				}
				params[k] = v
			}
			path := a.configFile()
			data, err := os.ReadFile(path)
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%s does not exist; run `filepigeon config init` first", tildePath(path))
			}
			if err != nil {
				return err
			}
			if folder != "" {
				if folder, err = filepath.Abs(config.ExpandPath(folder)); err != nil {
					return err
				}
			}
			opts := recipe.AddOptions{Params: params, Folder: folder, Provider: provider}
			if r.NeedsModel {
				opts.Provider, opts.NewProvider = localProvider(cmd.Context(), data, provider)
			}
			out, d, err := recipe.Add(data, r, opts)
			if err != nil {
				if r.NeedsModel && opts.NewProvider == nil && strings.Contains(err.Error(), "add a provider") {
					err = fmt.Errorf("%w, or start LM Studio, Ollama or the filepigeon app and run this again", err)
				}
				return err
			}
			if dryRun {
				_, err = cmd.OutOrStdout().Write(d.YAML())
				return err
			}
			if bytes.Equal(out, data) {
				fmt.Fprintf(cmd.OutOrStdout(), "%s has recipe %s already.\n", tildePath(path), r.Name)
				return nil
			}
			if _, err := config.Save(path, out, config.Version(data)); err != nil {
				return err
			}
			if np := opts.NewProvider; np != nil && bytes.Contains(out, []byte(np.URL)) && !bytes.Contains(data, []byte(np.URL)) {
				fmt.Fprintf(cmd.OutOrStdout(), "Added provider %s: model %s at %s.\n", np.Name, np.Model, np.URL)
			}
			return printAdded(cmd.OutOrStdout(), r, d, path)
		},
	}
	add.Flags().StringArrayVar(&sets, "set", nil, "set a recipe parameter, as name=value")
	add.Flags().StringVar(&folder, "folder", "", "put the rules on this folder instead of the recipe's folder")
	add.Flags().StringVar(&provider, "provider", "", "the provider for a recipe that needs the model: a provider of the config, or lmstudio, ollama or apple")
	add.Flags().BoolVar(&dryRun, "dry-run", false, "print what would go into the config and save nothing")
	_ = add.RegisterFlagCompletionFunc("folder", completeDirs)

	test := &cobra.Command{
		Use:   "test [folder...]",
		Short: "Run the fixtures of recipes",
		Long: `Run the fixtures of recipes. A folder can be one recipe, with recipe.yaml
and test.yaml, or a folder of recipes. Without a folder, test the built-in
recipes. Each file in test.yaml is planned without reading it, and the
result must be what it expects.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := cmd.OutOrStdout()
			failed := 0
			runDir := func(fsys fs.FS, source string) error {
				rs, err := recipe.LoadDir(fsys, source)
				if err != nil {
					return err
				}
				for _, r := range rs {
					data, err := fs.ReadFile(fsys, r.Name+"/"+recipe.Test)
					if err != nil {
						return fmt.Errorf("recipe %s needs %s", r.Name, recipe.Test)
					}
					n, err := testRecipe(w, r, data)
					if err != nil {
						return err
					}
					failed += n
				}
				return nil
			}
			if len(args) == 0 {
				if err := runDir(recipes.FS, recipe.Builtin); err != nil {
					return err
				}
			}
			for _, arg := range args {
				dir, err := filepath.Abs(config.ExpandPath(arg))
				if err != nil {
					return err
				}
				data, err := os.ReadFile(filepath.Join(dir, recipe.File))
				if errors.Is(err, fs.ErrNotExist) {
					if err := runDir(os.DirFS(dir), dir); err != nil {
						return err
					}
					continue
				}
				if err != nil {
					return err
				}
				r, err := recipe.Parse(data, dir)
				if err != nil {
					return err
				}
				fixtures, err := os.ReadFile(filepath.Join(dir, recipe.Test))
				if err != nil {
					return fmt.Errorf("recipe %s needs %s", r.Name, recipe.Test)
				}
				n, err := testRecipe(w, r, fixtures)
				if err != nil {
					return err
				}
				failed += n
			}
			if failed > 0 {
				return fmt.Errorf("%d fixture files failed", failed)
			}
			return nil
		},
	}

	var out string
	index := &cobra.Command{
		Use:   "index <folder>",
		Short: "Write the index.json of a folder of recipes",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := filepath.Abs(config.ExpandPath(args[0]))
			if err != nil {
				return err
			}
			idx, err := recipe.BuildIndex(os.DirFS(dir))
			if err != nil {
				return err
			}
			data, err := json.MarshalIndent(idx, "", "  ")
			if err != nil {
				return err
			}
			data = append(data, '\n')
			if out == "-" {
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}
			if out == "" {
				out = filepath.Join(dir, recipe.IndexFile)
			}
			if err := os.WriteFile(out, data, 0o644); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Wrote %s with %d recipes.\n", tildePath(out), len(idx.Recipes))
			return nil
		},
	}
	index.Flags().StringVarP(&out, "output", "o", "", "the file to write, or - for stdout (default <folder>/index.json)")

	cmd.AddCommand(list, show, add, test, index)
	return cmd
}

func testRecipe(w io.Writer, r recipe.Recipe, fixtures []byte) (int, error) {
	failures, err := recipe.RunFixtures(r, fixtures)
	if err != nil {
		return 0, fmt.Errorf("recipe %s: %w", r.Name, err)
	}
	if len(failures) == 0 {
		fmt.Fprintf(w, "ok    %s\n", r.Name)
		return 0, nil
	}
	fmt.Fprintf(w, "FAIL  %s\n", r.Name)
	for _, f := range failures {
		fmt.Fprintf(w, "      %s\n", f)
	}
	return len(failures), nil
}

func printAdded(w io.Writer, r recipe.Recipe, d config.Draft, path string) error {
	var names []string
	for _, rule := range d.Rules {
		names = append(names, rule.Name)
	}
	what := "no new rules (the config has them already)"
	if len(names) > 0 {
		what = "rules " + strings.Join(names, ", ")
	}
	where := ""
	if len(d.Folders) > 0 {
		f := d.Folders[0]
		where = " on " + tildePath(config.ExpandPath(f.Path))
		if f.New {
			where += " (a new folder, in review mode)"
		}
	}
	fmt.Fprintf(w, "Added recipe %s to %s: %s%s.\n", r.Name, tildePath(path), what, where)
	fmt.Fprintln(w, "Preview it with `filepigeon plan`. The old config is in config.yaml.bak.")
	return nil
}

// localProvider finds a model server on this computer for a recipe that
// needs the model. It looks when the config has no provider, or when name is
// a known local server, such as ollama, that the config does not have yet.
// Otherwise it returns name as it is.
func localProvider(ctx context.Context, data []byte, name string) (string, *recipe.NamedProvider) {
	cfg, err := config.Parse("", data)
	if err != nil {
		return name, nil
	}
	if _, ok := cfg.Providers[name]; ok {
		return name, nil
	}
	servers := config.LocalServers
	switch {
	case name != "":
		i := slices.IndexFunc(servers, func(s config.Server) bool { return s.Name == name })
		if i < 0 {
			return name, nil
		}
		servers = servers[i : i+1]
	case len(cfg.Providers) > 0:
		return name, nil
	}
	for _, s := range config.Detect(ctx, servers) {
		if s.Found {
			return "", &recipe.NamedProvider{Name: s.Name, Provider: config.Provider{URL: s.URL, Model: s.Model}}
		}
	}
	return name, nil
}
