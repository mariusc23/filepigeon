package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/server"
	"github.com/mariusc23/filepigeon/internal/state"
)

func newOrganizeCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "organize <file...>",
		Short: "Organize the given files now, with the rules of their folders",
		Long: `Organize the given files now. A file in a configured folder, or in its destination,
gets the rules and mode of that folder: an auto folder applies the changes, other folders
queue them for review. A file anywhere else gets the built-in rules of an unconfigured
folder and goes to review. When serve, watch or the app runs, it does the work.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var paths []string
			for _, arg := range args {
				abs, err := filepath.Abs(config.ExpandPath(arg))
				if err != nil {
					return err
				}
				paths = append(paths, abs)
			}
			c, err := a.daemon(cmd.Context())
			if err != nil {
				return err
			}
			var res server.OrganizeResult
			if c != nil {
				err = c.do(cmd.Context(), http.MethodPost, "/api/organize", map[string]any{"paths": paths}, &res)
			} else {
				res, err = a.organizeLocal(cmd.Context(), paths)
			}
			if err != nil {
				return err
			}
			return printOrganized(cmd.OutOrStdout(), res)
		},
	}
}

func (a *app) organizeLocal(ctx context.Context, paths []string) (server.OrganizeResult, error) {
	unlock, err := a.lockDaemon()
	if err != nil {
		return server.OrganizeResult{}, err
	}
	defer unlock()
	cfg, err := a.loadConfig()
	if err != nil {
		return server.OrganizeResult{}, err
	}
	store, err := a.openStore()
	if err != nil {
		return server.OrganizeResult{}, err
	}
	defer store.Close()
	return a.organize(ctx, cfg, paths, nil, store, daemonOptions{})
}

func printOrganized(w io.Writer, res server.OrganizeResult) error {
	if res.Organized > 0 {
		fmt.Fprintf(w, "Organized %s. Undo with `filepigeon undo %s`.\n", files(res.Organized), strings.Join(res.PlanIDs, " "))
	}
	if res.Review > 0 {
		fmt.Fprintf(w, "%s wait for review: run `filepigeon review`.\n", files(res.Review))
	}
	if res.Unchanged > 0 {
		fmt.Fprintf(w, "%s need no change.\n", files(res.Unchanged))
	}
	for _, p := range res.Problems {
		fmt.Fprintf(w, "%s: %s\n", tildePath(p.Path), p.Error)
	}
	if len(res.Problems) > 0 {
		return errors.New("some files were not organized")
	}
	return nil
}

func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// organizeFolder returns the folder whose rules apply to path: the configured
// folder whose path or destination holds it, the closest one first. A file
// outside every configured folder belongs to its own folder.
func organizeFolder(cfg *config.Config, path string) string {
	best, depth := "", -1
	for _, f := range cfg.Folders {
		for _, base := range []string{f.Path, f.Dest} {
			if base == "" || !within(base, path) {
				continue
			}
			if d := len(filepath.Clean(base)); d > depth {
				best, depth = f.Path, d
			}
		}
	}
	if best == "" {
		return filepath.Dir(path)
	}
	return best
}

func within(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (a *app) organize(ctx context.Context, cfg *config.Config, paths []string, ff *folderFlags, store *state.Store, o daemonOptions) (server.OrganizeResult, error) {
	var res server.OrganizeResult
	problem := func(path string, err error) {
		res.Problems = append(res.Problems, server.OrganizeProblem{Path: path, Error: err.Error()})
	}
	groups := map[string][]core.File{}
	var dirs, all []string
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			problem(p, errors.New("needs an absolute path"))
			continue
		}
		p = filepath.Clean(p)
		f, err := core.Stat(p)
		if err != nil {
			problem(p, err)
			continue
		}
		if f.Bundle && !core.IsBundle(p) {
			problem(p, errors.New("is a folder; organize the files in it instead"))
			continue
		}
		dir := organizeFolder(cfg, p)
		if _, ok := groups[dir]; !ok {
			dirs = append(dirs, dir)
		}
		groups[dir] = append(groups[dir], f)
		all = append(all, p)
	}
	if len(dirs) == 0 {
		return res, nil
	}
	if err := store.ForgetRejections(all); err != nil {
		return res, err
	}
	targets, err := a.targets(cfg, dirs, ff, store)
	if err != nil {
		return res, err
	}
	for i, t := range targets {
		group := groups[dirs[i]]
		auto := t.configured && (o.forceAuto || t.folder.Mode == config.ModeAuto)
		r := settle(ctx, t, group, auto, store, o)
		if o.onRun != nil {
			o.onRun(r)
		}
		res.Organized += r.Files - r.Split
		res.Review += r.Waiting
		res.Unchanged += max(0, len(group)-(r.Files-r.Split)-r.Waiting-r.Failed)
		if r.Applied > 0 {
			res.PlanIDs = append(res.PlanIDs, r.PlanID)
		}
		if r.Err != nil {
			problem(t.folder.Path, r.Err)
		}
	}
	return res, nil
}
