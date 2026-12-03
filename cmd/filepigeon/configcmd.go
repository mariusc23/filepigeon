package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/extract"
)

func newConfigCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Create and inspect the config file",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "path",
		Short: "Print the config file path",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			path := a.configFile()
			fmt.Fprintln(cmd.OutOrStdout(), path)
		},
	})
	cmd.AddCommand(newConfigInitCmd(a))
	cmd.AddCommand(&cobra.Command{
		Use:   "check",
		Short: "Validate the config and check that each provider answers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path := a.configFile()
			cfg, err := config.Load(path)
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("no config at %s; create one with `filepigeon config init`", path)
			}
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Config %s\n", tildePath(path))
			readsContent := false
			for _, f := range cfg.Folders {
				readsContent = readsContent || (f.Provider != "" && !f.MetadataOnly)
				fmt.Fprintf(out, "  folder %s: mode %s, rules %s", tildePath(f.Path), f.Mode, strings.Join(f.Rules, ", "))
				if f.Provider != "" {
					fmt.Fprintf(out, ", provider %s", f.Provider)
				}
				if f.Schedule != "" {
					fmt.Fprint(out, ", schedule ignored until the daemon supports it")
				}
				fmt.Fprintln(out)
			}
			names := make([]string, 0, len(cfg.Providers))
			for name := range cfg.Providers {
				names = append(names, name)
			}
			slices.Sort(names)
			for _, name := range names {
				fmt.Fprintf(out, "  provider %s: %s\n", name, probe(cmd.Context(), cfg.Providers[name]))
			}
			if readsContent {
				if err := extract.CheckPDF(); err != nil {
					fmt.Fprintf(out, "  pdf text: %v; the LLM sees only the metadata of PDFs\n", err)
				} else {
					fmt.Fprintln(out, "  pdf text: ok")
				}
			}
			if err := cfg.Validate(); err != nil {
				return err
			}
			fmt.Fprintln(out, "OK")
			return nil
		},
	})
	return cmd
}

func probe(ctx context.Context, p config.Provider) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(p.URL, "/")+"/models", nil)
	if err != nil {
		return err.Error()
	}
	if p.APIKeyEnv != "" {
		if key := os.Getenv(p.APIKeyEnv); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		} else {
			return fmt.Sprintf("$%s is not set", p.APIKeyEnv)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Sprintf("not reachable at %s", p.URL)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("%s answered %s", p.URL, resp.Status)
	}
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&models); err != nil {
		return fmt.Sprintf("%s: unexpected /models response", p.URL)
	}
	for _, m := range models.Data {
		if m.ID == p.Model {
			return fmt.Sprintf("ok, %s is available", p.Model)
		}
	}
	return fmt.Sprintf("reachable, but %s is not in its %d models", p.Model, len(models.Data))
}

func (a *app) configFile() string {
	if a.configPath != "" {
		return a.configPath
	}
	return config.DefaultPath()
}

func newConfigInitCmd(a *app) *cobra.Command {
	var force, printOnly, noDetect bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write a starter config, using any local model server that is running",
		Long: `Write a starter config. It looks for LM Studio (port 1234) and Ollama (port 11434)
and uses the first chat model it finds. It adds ~/Downloads in review mode when it exists.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path := a.configFile()
			if _, err := os.Stat(path); err == nil && !force && !printOnly {
				return fmt.Errorf("%s exists; use --force to replace it (the old file is kept as %s.bak)", path, path)
			}
			servers := config.LocalServers
			if !noDetect {
				servers = config.Detect(cmd.Context(), config.LocalServers)
			}
			home, _ := os.UserHomeDir()
			info, statErr := os.Stat(filepath.Join(home, "Downloads"))
			data, err := config.Render(config.InitOptions{
				Servers:   servers,
				Downloads: statErr == nil && info.IsDir(),
				Now:       time.Now(),
			})
			if err != nil {
				return err
			}
			if printOnly {
				_, err := cmd.OutOrStdout().Write(data)
				return err
			}

			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if _, err := os.Stat(path); err == nil {
				if err := os.Rename(path, path+".bak"); err != nil {
					return err
				}
			}
			if err := os.WriteFile(path, data, 0o644); err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Wrote %s\n", tildePath(path))
			found := false
			for _, s := range servers {
				if s.Found {
					fmt.Fprintf(out, "  %s at %s: using %s\n", s.Name, s.URL, s.Model)
					found = true
				}
			}
			switch {
			case noDetect:
				fmt.Fprintln(out, "  Skipped model server detection, so the config uses rules only.")
			case !found:
				fmt.Fprintln(out, "  No local model server found, so the config uses rules only.")
				fmt.Fprintln(out, "  Start LM Studio or Ollama and run `filepigeon config init --force`, or add a provider by hand.")
			}
			fmt.Fprintln(out, "Next: `filepigeon config check`, then `filepigeon plan` to preview.")
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "replace an existing config and keep the old one as .bak")
	cmd.Flags().BoolVar(&printOnly, "print", false, "print the config instead of writing it")
	cmd.Flags().BoolVar(&noDetect, "no-detect", false, "do not look for local model servers")
	return cmd
}
