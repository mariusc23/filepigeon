package config

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

var errBadModels = errors.New("unexpected /models response")

type StatusError struct {
	Status string
}

func (e *StatusError) Error() string {
	return "/models answered " + e.Status
}

func ListModels(ctx context.Context, url, key string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(url, "/")+"/models", nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &StatusError{Status: resp.Status}
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, errBadModels
	}
	ids := make([]string, len(body.Data))
	for i, m := range body.Data {
		ids[i] = m.ID
	}
	return ids, nil
}

func IsEmbedding(model string) bool {
	return strings.Contains(strings.ToLower(model), "embed")
}

// loadedModels gets the models that LM Studio or Ollama has in memory. The
// OpenAI API of these servers lists every downloaded model, and a model that
// is not loaded is slow to start or does not fit.
func loadedModels(ctx context.Context, url string) []string {
	base := strings.TrimSuffix(strings.TrimSuffix(url, "/"), "/v1")
	var lmstudio struct {
		Data []struct {
			ID    string `json:"id"`
			Type  string `json:"type"`
			State string `json:"state"`
		} `json:"data"`
	}
	var loaded []string
	if getJSON(ctx, base+"/api/v0/models", &lmstudio) {
		for _, m := range lmstudio.Data {
			if m.State == "loaded" && m.Type != "embeddings" {
				loaded = append(loaded, m.ID)
			}
		}
		return loaded
	}
	var ollama struct {
		Models []struct {
			Model string `json:"model"`
		} `json:"models"`
	}
	if getJSON(ctx, base+"/api/ps", &ollama) {
		for _, m := range ollama.Models {
			loaded = append(loaded, m.Model)
		}
	}
	return loaded
}

func getJSON(ctx context.Context, url string, v any) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(v) == nil
}
