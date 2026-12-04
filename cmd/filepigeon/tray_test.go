package main

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func (r *rig) client() *client {
	return &client{base: r.base, token: r.token, http: http.DefaultClient}
}

func TestEventsReportOrganizedFilesWithTheirPlan(t *testing.T) {
	r := startDaemon(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := make(chan daemonEvent, 8)
	followed := make(chan error, 1)
	go func() {
		followed <- followEvents(ctx, r.client(), func(e daemonEvent) {
			if e.Type == "run" {
				got <- e
			}
		})
	}()
	time.Sleep(200 * time.Millisecond)
	if !r.sorts(t, "a.txt") {
		t.Fatal("the daemon did not sort a.txt")
	}

	var e daemonEvent
	for e.Data.Files == 0 {
		select {
		case e = <-got:
		case <-ctx.Done():
			t.Fatal("no run event with organized files")
		}
	}
	title, body, ok := organizedMessage(e)
	if !ok || title != "Organized 1 file" || body != "In "+tildePath(r.in) || e.Data.PlanID == "" {
		t.Fatalf("message %q %q %v for %+v", title, body, ok, e)
	}
	cancel()
	if err := <-followed; !errors.Is(err, context.Canceled) {
		t.Fatalf("follow ended with %v", err)
	}
}

func TestTrayStatusShowsPauseAll(t *testing.T) {
	r := startDaemon(t, "")
	st, err := readTrayStatus(context.Background(), r.client())
	if err != nil {
		t.Fatal(err)
	}
	if st.Paused || st.problem() != "" {
		t.Fatalf("status %+v", st)
	}
	if code, body := r.do(t, "POST", "/api/pause", map[string]any{}, r.bearer()); code != http.StatusNoContent {
		t.Fatalf("pause: %d %s", code, body)
	}
	if st, _ = readTrayStatus(context.Background(), r.client()); !st.Paused {
		t.Fatalf("status after pause %+v", st)
	}
}

func TestTrayTextForTheQueue(t *testing.T) {
	cases := []struct {
		st             trayStatus
		label, summary string
	}{
		{trayStatus{}, "", "Nothing waits for review"},
		{trayStatus{Queued: 1}, "1", "1 file waits for review"},
		{trayStatus{Queued: 12}, "12", "12 files wait for review"},
	}
	for _, c := range cases {
		if c.st.label() != c.label || c.st.summary() != c.summary {
			t.Errorf("%+v: %q %q", c.st, c.st.label(), c.st.summary())
		}
	}
	if got := (trayStatus{Failing: []string{"Inbox", "Desktop"}}).problem(); got != "Last run failed in Inbox, Desktop" {
		t.Errorf("problem %q", got)
	}
}
