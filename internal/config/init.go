package config

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"slices"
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

// filepigeon-fm binds to IPv4 loopback only. Do not use "localhost" in its
// URL, because it can resolve to ::1 first.
const AppleAddr = "127.0.0.1:11535"

// LocalServers is in order of preference. The Apple model is last because it
// is small, and a server that the user starts is a deliberate choice.
var LocalServers = []Server{
	{Name: "lmstudio", URL: "http://localhost:1234/v1"},
	{Name: "ollama", URL: "http://localhost:11434/v1"},
	{Name: "apple", URL: "http://" + AppleAddr + "/v1"},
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
	models, err := ListModels(ctx, url, "")
	if err != nil {
		return ""
	}
	for _, m := range loadedModels(ctx, url) {
		if !IsEmbedding(m) && slices.Contains(models, m) {
			return m
		}
	}
	for _, m := range models {
		if !IsEmbedding(m) {
			return m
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
	key := ""
	if p.APIKeyEnv != "" {
		if key = os.Getenv(p.APIKeyEnv); key == "" {
			return fmt.Sprintf("$%s is not set", p.APIKeyEnv)
		}
	}
	models, err := ListModels(ctx, p.URL, key)
	var status *StatusError
	switch {
	case errors.As(err, &status):
		return fmt.Sprintf("%s answered %s", p.URL, status.Status)
	case errors.Is(err, errBadModels):
		return fmt.Sprintf("%s: unexpected /models response", p.URL)
	case err != nil:
		return fmt.Sprintf("not reachable at %s", p.URL)
	}
	if slices.Contains(models, p.Model) {
		return fmt.Sprintf("ok, %s is available", p.Model)
	}
	return fmt.Sprintf("reachable, but %s is not in its %d models", p.Model, len(models))
}
