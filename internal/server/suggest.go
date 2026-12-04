package server

import (
	"errors"
	"net/http"

	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/suggest"
)

type SuggestRequest struct {
	// YAML is the config that the draft changes, such as the editor's text.
	// Without it, the saved config is used.
	YAML     *string `json:"yaml"`
	Folder   string  `json:"folder"`
	Prompt   string  `json:"prompt"`
	Provider string  `json:"provider"`
	// MetadataOnly keeps file content out of the prompt. A configured
	// folder with metadata_only never sends content.
	MetadataOnly bool `json:"metadata_only"`
}

type SuggestResult struct {
	Summary  string `json:"summary"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Section is the draft alone. YAML is the whole config with the draft.
	Section  string           `json:"section"`
	YAML     string           `json:"yaml"`
	Previews []SuggestPreview `json:"previews"`
}

// SuggestPreview is the plan of one folder in the draft, without the model,
// as /api/preview returns it.
type SuggestPreview struct {
	Folder        string          `json:"folder"`
	Dest          string          `json:"dest"`
	Groups        [][]core.Action `json:"groups"`
	Skipped       []string        `json:"skipped"`
	AlreadyCopied []string        `json:"already_copied"`
	Problems      []core.Problem  `json:"problems"`
	Error         string          `json:"error,omitempty"`
}

// suggest reads folders and sends them to a model, and the request chooses
// the config, so it needs full web access, as config writes do.
func (s *Server) suggest(w http.ResponseWriter, r *http.Request) {
	var req SuggestRequest
	if !readJSON(w, r, &req) {
		return
	}
	if s.Suggest == nil {
		writeError(w, http.StatusNotImplemented, errors.New("this server cannot suggest a config"))
		return
	}
	res, err := s.Suggest(r.Context(), req)
	switch {
	case errors.Is(err, suggest.ErrInvalid):
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	case errors.Is(err, core.ErrModelUnavailable):
		writeError(w, http.StatusBadGateway, err)
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, err)
		return
	}
	res.Previews = nonNil(res.Previews)
	for i := range res.Previews {
		p := &res.Previews[i]
		p.Groups, p.Skipped, p.AlreadyCopied, p.Problems = nonNil(p.Groups), nonNil(p.Skipped), nonNil(p.AlreadyCopied), nonNil(p.Problems)
	}
	writeJSON(w, res)
}
