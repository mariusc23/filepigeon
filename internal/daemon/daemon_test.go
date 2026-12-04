package daemon

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestWatcherRunsOnStartAndAfterChangesSettle(t *testing.T) {
	dir := t.TempDir()
	calls := make(chan struct{}, 10)
	w := &Watcher{
		Dir:      dir,
		Debounce: 50 * time.Millisecond,
		Rescan:   time.Hour,
		OnChange: func(context.Context) time.Duration { calls <- struct{}{}; return 0 },
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)

	wait := func(what string) {
		t.Helper()
		select {
		case <-calls:
		case <-time.After(5 * time.Second):
			t.Fatalf("no OnChange %s", what)
		}
	}
	wait("on start")
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(dir, "f"+string(rune('a'+i))), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wait("after writes")
	select {
	case <-calls:
		t.Fatal("debounce did not merge the writes into one call")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestWatcherRunsAgainWhenAskedToRetry(t *testing.T) {
	calls := make(chan struct{}, 10)
	n := 0
	w := &Watcher{
		Dir:      t.TempDir(),
		Debounce: 10 * time.Millisecond,
		Rescan:   time.Hour,
		OnChange: func(context.Context) time.Duration {
			calls <- struct{}{}
			if n++; n == 1 {
				return 50 * time.Millisecond
			}
			return 0
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)

	for i := range 2 {
		select {
		case <-calls:
		case <-time.After(5 * time.Second):
			t.Fatalf("call %d did not happen", i+1)
		}
	}
}

type every time.Duration

func (e every) Next(t time.Time) time.Time { return t.Add(time.Duration(e)) }

func TestDaemonRunsFoldersOneAtATimeAndHonorsPause(t *testing.T) {
	watched, scheduled := t.TempDir(), "/scheduled"
	var (
		mu      sync.Mutex
		running int
		overlap bool
		paused  = map[string]bool{scheduled: true}
		runs    = map[string]int{}
	)
	run := func(path string) func(context.Context) (time.Duration, error) {
		return func(context.Context) (time.Duration, error) {
			mu.Lock()
			running++
			overlap = overlap || running > 1
			runs[path]++
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			running--
			mu.Unlock()
			return 0, nil
		}
	}
	d := &Daemon{
		Folders: []Folder{
			{Path: watched, Run: run(watched)},
			{Path: scheduled, Schedule: every(30 * time.Millisecond), Run: run(scheduled)},
		},
		Debounce:   10 * time.Millisecond,
		Rescan:     40 * time.Millisecond,
		PausePoll:  10 * time.Millisecond,
		RetryWatch: time.Hour,
		Paused: func(p string) bool {
			mu.Lock()
			defer mu.Unlock()
			return paused[p]
		},
		Log: slog.New(slog.DiscardHandler),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- d.Run(ctx) }()

	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	if runs[scheduled] != 0 || runs[watched] < 2 {
		t.Errorf("while paused: runs %v", runs)
	}
	paused[scheduled] = false
	mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if runs[scheduled] < 2 || overlap {
		t.Fatalf("after resume: runs %v, overlap %v", runs, overlap)
	}
}

func TestDoRunsJobsBetweenFolderRuns(t *testing.T) {
	dir := t.TempDir()
	var (
		mu      sync.Mutex
		running int
		overlap bool
	)
	busy := func() {
		mu.Lock()
		running++
		overlap = overlap || running > 1
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
	}
	d := &Daemon{
		Folders: []Folder{{Path: dir, Run: func(context.Context) (time.Duration, error) {
			busy()
			return 0, nil
		}}},
		Debounce:   time.Millisecond,
		Rescan:     5 * time.Millisecond,
		PausePoll:  time.Hour,
		RetryWatch: time.Hour,
		Paused:     func(string) bool { return false },
		Log:        slog.New(slog.DiscardHandler),
	}
	if err := d.Do(context.Background(), func(context.Context) {}); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("before Run: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- d.Run(ctx) }()
	time.Sleep(20 * time.Millisecond)

	jobs := 0
	for range 5 {
		if err := d.Do(ctx, func(context.Context) { busy(); jobs++ }); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if jobs != 5 || overlap {
		t.Fatalf("jobs %d, overlap %v", jobs, overlap)
	}
	if err := d.Do(context.Background(), func(context.Context) {}); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("after Run: %v", err)
	}
}
