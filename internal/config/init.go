package config

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"text/template"
	"time"
)

//go:embed init.yaml.tmpl
var initTemplate string

type Server struct {
	Name  string
	URL   string
	Model string
	Found bool
}

var LocalServers = []Server{
	{Name: "lmstudio", URL: "http://localhost:1234/v1"},
	{Name: "ollama", URL: "http://localhost:11434/v1"},
}

func Detect(ctx context.Context, servers []Server) []Server {
	out := make([]Server, len(servers))
	var wg sync.WaitGroup
	for i, s := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Model = firstChatModel(ctx, s.URL)
			s.Found = s.Model != ""
			out[i] = s
		}()
	}
	wg.Wait()
	return out
}

func firstChatModel(ctx context.Context, url string) string {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(url, "/")+"/models", nil)
	if err != nil {
		return ""
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&models) != nil {
		return ""
	}
	for _, m := range models.Data {
		if !strings.Contains(strings.ToLower(m.ID), "embed") {
			return m.ID
		}
	}
	return ""
}

type InitOptions struct {
	Servers   []Server
	Downloads bool
	Now       time.Time
}

func Render(opts InitOptions) ([]byte, error) {
	tmpl, err := template.New("config").Parse(initTemplate)
	if err != nil {
		return nil, err
	}
	data := struct {
		Date      string
		Providers []Server
		Default   string
		Downloads bool
	}{Date: opts.Now.Format(time.DateOnly), Providers: opts.Servers, Downloads: opts.Downloads}
	for _, s := range opts.Servers {
		if s.Found {
			data.Default = s.Name
			break
		}
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func Probe(ctx context.Context, p Provider) string {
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
