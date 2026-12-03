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
