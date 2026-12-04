package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
)

type trayStatus struct {
	Queued  int
	Paused  bool
	Failing []string
}

func readTrayStatus(ctx context.Context, c *client) (trayStatus, error) {
	var st struct {
		PausedAll bool `json:"paused_all"`
		Folders   []struct {
			Path      string `json:"path"`
			Queued    int    `json:"queued"`
			LastError string `json:"last_error"`
		} `json:"folders"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/status", nil, &st); err != nil {
		return trayStatus{}, err
	}
	out := trayStatus{Paused: st.PausedAll}
	for _, f := range st.Folders {
		out.Queued += f.Queued
		if f.LastError != "" {
			out.Failing = append(out.Failing, filepath.Base(f.Path))
		}
	}
	return out, nil
}

// label is the text next to the menu bar icon. It is empty when nothing
// needs attention, so that the icon stays small.
func (s trayStatus) label() string {
	if s.Queued == 0 {
		return ""
	}
	return fmt.Sprint(s.Queued)
}

func (s trayStatus) summary() string {
	switch {
	case s.Queued == 1:
		return "1 file waits for review"
	case s.Queued > 1:
		return fmt.Sprintf("%d files wait for review", s.Queued)
	}
	return "Nothing waits for review"
}

func (s trayStatus) problem() string {
	if len(s.Failing) == 0 {
		return ""
	}
	return "Last run failed in " + strings.Join(s.Failing, ", ")
}

type daemonEvent struct {
	Type string `json:"type"`
	Data struct {
		Folder string `json:"folder"`
		PlanID string `json:"plan_id"`
		Files  int    `json:"files"`
	} `json:"data"`
}

// followEvents calls on for each event of the daemon until ctx ends or the
// stream breaks.
func followEvents(ctx context.Context, c *client, on func(daemonEvent)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("events: %s", resp.Status)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var e daemonEvent
		if json.Unmarshal([]byte(data), &e) == nil {
			on(e)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return ctx.Err()
}

func organizedMessage(e daemonEvent) (title, body string, ok bool) {
	if e.Type != "run" || e.Data.Files == 0 || e.Data.PlanID == "" {
		return "", "", false
	}
	n := "1 file"
	if e.Data.Files > 1 {
		n = fmt.Sprintf("%d files", e.Data.Files)
	}
	return "Organized " + n, "In " + tildePath(e.Data.Folder), true
}
