package server

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/recipe"
	"github.com/mariusc23/filepigeon/recipes"
)

type RecipeInfo struct {
	recipe.Recipe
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
		r.Platforms, r.Params = nonNil(r.Platforms), nonNil(r.Params)
		out[i] = RecipeInfo{Recipe: r, FolderDir: config.ExpandPath(r.Folder.Path), Here: r.OnThisOS(), YAML: string(r.YAML())}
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
	out, d, err := recipe.Add(data, rec, recipe.AddOptions{Params: req.Params, Folder: folder, Provider: req.Provider})
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	res := RecipeAddResult{YAML: string(out), Section: string(d.YAML()), Rules: []string{}, Changed: string(out) != string(data)}
	for _, rule := range d.Rules {
		res.Rules = append(res.Rules, rule.Name)
	}
	if len(d.Folders) > 0 {
		res.Folder, res.New = config.ExpandPath(d.Folders[0].Path), d.Folders[0].New
	}
	writeJSON(w, res)
}
