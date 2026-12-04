package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/mariusc23/filepigeon/internal/config"
)

func (s *Server) getConfig(w http.ResponseWriter, _ *http.Request) {
	path := s.Config().Path
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, map[string]string{"path": path, "yaml": string(data), "version": config.Version(data)})
}

func (s *Server) configReference(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, config.Reference())
}

type putConfigRequest struct {
	YAML    string `json:"yaml"`
	Version string `json:"version"`
}

func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) {
	var req putConfigRequest
	if !readJSON(w, r, &req) {
		return
	}
	s.editConfig(w, r, req.Version, func([]byte) ([]byte, error) { return []byte(req.YAML), nil })
}

type setConfigRequest struct {
	Version string `json:"version"`
	// Folder, when set, makes Path relative to the entry of this folder
	// under folders. The entry is found in the same bytes as Version, so a
	// stale list of folders cannot select the wrong entry.
	Folder string `json:"folder"`
	Path   []any  `json:"path"`
	Value  string `json:"value"`
}

func (s *Server) setConfig(w http.ResponseWriter, r *http.Request) {
	var req setConfigRequest
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Path) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("path is empty"))
		return
	}
	path := make([]any, len(req.Path))
	for i, p := range req.Path {
		switch v := p.(type) {
		case string:
			path[i] = v
		case float64:
			if v != float64(int(v)) {
				writeError(w, http.StatusBadRequest, fmt.Errorf("path item %v is not an index", v))
				return
			}
			path[i] = int(v)
		default:
			writeError(w, http.StatusBadRequest, fmt.Errorf("path item %v is not a key or an index", p))
			return
		}
	}
	s.editConfig(w, r, req.Version, func(data []byte) ([]byte, error) {
		if req.Folder == "" {
			return config.SetScalar(data, path, req.Value)
		}
		cfg, err := config.Parse("", data)
		if err != nil {
			return nil, err
		}
		for _, f := range cfg.Folders {
			if f.Path == req.Folder {
				return config.SetScalar(data, append([]any{"folders", f.Index}, path...), req.Value)
			}
		}
		return nil, fmt.Errorf("%s is not in the config", req.Folder)
	})
}

type addProviderRequest struct {
	Version string `json:"version"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Model   string `json:"model"`
}

func (s *Server) addProvider(w http.ResponseWriter, r *http.Request) {
	var req addProviderRequest
	if !readJSON(w, r, &req) {
		return
	}
	s.editConfig(w, r, req.Version, func(data []byte) ([]byte, error) {
		return config.AddProvider(data, req.Name, config.Provider{URL: req.URL, Model: req.Model})
	})
}

func (s *Server) editConfig(w http.ResponseWriter, r *http.Request, version string, edit func([]byte) ([]byte, error)) {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	path := s.Config().Path
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if version == "" || config.Version(data) != version {
		writeError(w, http.StatusConflict, config.ErrChanged)
		return
	}
	out, err := edit(data)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	if _, err := config.Save(path, out, version); err != nil {
		code := http.StatusUnprocessableEntity
		if errors.Is(err, config.ErrChanged) {
			code = http.StatusConflict
		}
		writeError(w, code, err)
		return
	}
	resp := map[string]string{"version": config.Version(out)}
	if s.Reload != nil {
		if err := s.Reload(); err != nil {
			resp["reload_error"] = err.Error()
		}
	}
	writeJSON(w, resp)
}

type previewRequest struct {
	YAML   string `json:"yaml"`
	Folder string `json:"folder"`
	Model  bool   `json:"model"`
}

func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	var req previewRequest
	if !readJSON(w, r, &req) {
		return
	}
	if s.Preview == nil {
		writeError(w, http.StatusNotImplemented, errors.New("preview is not available"))
		return
	}
	if req.Model && limited(r) && s.webAccess() == config.AccessRead {
		writeError(w, http.StatusForbidden, errors.New("read access cannot ask the model; preview without it"))
		return
	}
	data := []byte(req.YAML)
	if limited(r) {
		saved, err := os.ReadFile(s.Config().Path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		data = saved
	}
	plan, err := s.Preview(r.Context(), data, req.Folder, req.Model)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, map[string]any{
		"groups":         nonNil(plan.Groups()),
		"skipped":        nonNil(plan.Skipped),
		"already_copied": nonNil(plan.AlreadyCopied),
		"problems":       nonNil(plan.Problems),
	})
}
