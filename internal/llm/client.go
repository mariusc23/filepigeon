package llm

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/mariusc23/filepigeon/internal/core"
)

type Client struct {
	BaseURL string
	APIKey  string
	Model   string
	HTTP    *http.Client
}

type message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func (c *Client) ChatJSON(ctx context.Context, system, user, schemaName string, schema, out any) error {
	return c.ChatJSONImages(ctx, system, user, nil, schemaName, schema, out)
}

// ChatJSONImages sends JPEG images after the user text, in the OpenAI
// content-part format that vision models accept.
func (c *Client) ChatJSONImages(ctx context.Context, system, user string, images [][]byte, schemaName string, schema, out any) error {
	var content any = user
	if len(images) > 0 {
		parts := []map[string]any{{"type": "text", "text": user}}
		for _, img := range images {
			parts = append(parts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]string{"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(img)},
			})
		}
		content = parts
	}
	body, err := json.Marshal(map[string]any{
		"model":       c.Model,
		"temperature": 0,
		"messages":    []message{{"system", system}, {"user", content}},
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   schemaName,
				"strict": true,
				"schema": schema,
			},
		},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(c.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		// A server that took the request but did not answer in time is
		// slow on this file. The next file can work, so this is not a
		// server that is down.
		var ne net.Error
		var op *net.OpError
		if ctx.Err() == nil && errors.As(err, &ne) && ne.Timeout() && !(errors.As(err, &op) && op.Op == "dial") {
			return fmt.Errorf("llm: no answer in time: %w", err)
		}
		return fmt.Errorf("%w: %w", core.ErrModelUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		err := fmt.Errorf("llm: %s: %s", resp.Status, errorMessage(msg))
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
			return err
		}
		return fmt.Errorf("%w: %w", core.ErrModelUnavailable, err)
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				Reasoning        string `json:"reasoning"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return fmt.Errorf("llm: decode response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return fmt.Errorf("llm: response has no choices")
	}
	msg := parsed.Choices[0].Message
	answer := msg.Content
	if strings.TrimSpace(answer) == "" {
		// LM Studio puts the structured answer of a thinking model, such as
		// Qwen, in reasoning_content and leaves content empty.
		answer = cmp.Or(msg.ReasoningContent, msg.Reasoning)
	}
	if err := json.Unmarshal([]byte(answer), out); err != nil {
		return fmt.Errorf("llm: decode structured output: %w", err)
	}
	return nil
}

// errorMessage returns error.message from an OpenAI-style error body, which
// is easier to read than the JSON. Other bodies are returned as they are.
func errorMessage(body []byte) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		return parsed.Error.Message
	}
	return string(bytes.TrimSpace(body))
}
