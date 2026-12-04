package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/recipe"
	"github.com/mariusc23/filepigeon/recipes"
)

type RecipeInfo struct {
	recipe.Recipe
	// The web UI reads these as lists, and the omitempty tags of
	// recipe.Recipe drop an empty list.
	Platforms config.StringList `json:"platforms"`
	Tags      config.StringList `json:"tags"`
	Params    []recipe.Param    `json:"params"`
	// FolderDir is the recipe's folder on this computer.
	FolderDir string `json:"folder_dir"`
	// Here is true when the recipe is for this computer.
	Here bool   `json:"here"`
	YAML string `json:"yaml"`
}

func (s *Server) listRecipes(w http.ResponseWriter, _ *http.Request) {
	rs, err := recipe.LoadDir(recipes.FS, recipe.Builtin)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]RecipeInfo, len(rs))
	for i, r := range rs {
		out[i] = RecipeInfo{Recipe: r, Platforms: nonNil(r.Platforms), Tags: nonNil(r.Tags), Params: nonNil(r.Params), FolderDir: config.ExpandPath(r.Folder.Path), Here: r.OnThisOS(), YAML: string(r.YAML())}
	}
	writeJSON(w, out)
}

type RecipeAddRequest struct {
	Name string `json:"name"`
	// YAML is the config that gets the recipe, such as the editor's text.
	// Without it, the saved config is used.
	YAML     *string           `json:"yaml"`
	Params   map[string]string `json:"params"`
	Folder   string            `json:"folder"`
	Provider string            `json:"provider"`
	// Detected names a model server on this computer, such as ollama, for
	// the config to get as a provider. The server finds its URL and model
	// itself, so a request cannot point the config at another host.
	Detected string `json:"detected"`
}

type RecipeAddResult struct {
	// YAML is the whole config with the recipe. Section is what the recipe
	// adds.
	YAML    string   `json:"yaml"`
	Section string   `json:"section"`
	Rules   []string `json:"rules"`
	Folder  string   `json:"folder"`
	New     bool     `json:"new"`
	Changed bool     `json:"changed"`
	// NewProvider is the provider that the recipe added to the config.
	NewProvider string `json:"new_provider,omitempty"`
}

// addRecipe returns the config with the recipe in it and saves nothing, so
// that the editor shows the change before the user saves it.
func (s *Server) addRecipe(w http.ResponseWriter, r *http.Request) {
	var req RecipeAddRequest
	if !readJSON(w, r, &req) {
		return
	}
	rs, err := recipe.LoadDir(recipes.FS, recipe.Builtin)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	rec, ok := recipe.Find(rs, req.Name)
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("no recipe "+req.Name))
		return
	}
	var data []byte
	if req.YAML != nil {
		data = []byte(*req.YAML)
	} else if data, err = os.ReadFile(s.Config().Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	folder := strings.TrimSpace(req.Folder)
	if folder != "" {
		folder = config.ExpandPath(folder)
	}
	opts := recipe.AddOptions{Params: req.Params, Folder: folder, Provider: req.Provider}
	if req.Detected != "" {
		np, err := s.detected(r.Context(), req.Detected)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err)
			return
		}
		opts.NewProvider = np
	}
	out, d, err := recipe.Add(data, rec, opts)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	res := RecipeAddResult{YAML: string(out), Section: string(d.YAML()), Rules: []string{}, Changed: string(out) != string(data)}
	if np := opts.NewProvider; np != nil && addsProvider(data, out, np.Name) {
		res.NewProvider = np.Name
	}
	for _, rule := range d.Rules {
		res.Rules = append(res.Rules, rule.Name)
	}
	if len(d.Folders) > 0 {
		res.Folder, res.New = config.ExpandPath(d.Folders[0].Path), d.Folders[0].New
	}
	writeJSON(w, res)
}

func (s *Server) detected(ctx context.Context, name string) (*recipe.NamedProvider, error) {
	if s.Detect != nil {
		for _, srv := range s.Detect(ctx) {
			if srv.Name == name && srv.Found {
				return &recipe.NamedProvider{Name: srv.Name, Provider: config.Provider{URL: srv.URL, Model: srv.Model}}, nil
			}
		}
	}
	return nil, fmt.Errorf("%s is not running on this computer, or it has no chat model", name)
}

func addsProvider(before, after []byte, name string) bool {
	old, err := config.Parse("", before)
	if err != nil {
		return false
	}
	next, err := config.Parse("", after)
	if err != nil {
		return false
	}
	_, had := old.Providers[name]
	_, has := next.Providers[name]
	return !had && has
}
