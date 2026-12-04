package daemon

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

type Schedule interface {
	Next(time.Time) time.Time
}

type Folder struct {
	Path     string
	Schedule Schedule
	Run      func(ctx context.Context) (retry time.Duration, err error)
}

type Daemon struct {
	Folders  []Folder
	Debounce time.Duration
	Rescan   time.Duration
	// The CLI pauses folders through the state database, so the daemon must
	// poll to see that a folder is active again.
	PausePoll time.Duration
	Paused    func(path string) bool
	// A watched folder can be missing, such as a camera card that is not
	// mounted. The daemon tries to watch it again after this delay.
	RetryWatch time.Duration
	Log        *slog.Logger

	mu   sync.Mutex
	q    *runQueue
	jobs chan job
	done chan struct{}
}

type job struct {
	run      func(context.Context)
	finished chan struct{}
}

var ErrNotRunning = errors.New("the daemon does not run")

// Do runs fn between folder runs and waits for it to end.
func (d *Daemon) Do(ctx context.Context, fn func(context.Context)) error {
	d.mu.Lock()
	jobs, done := d.jobs, d.done
	d.mu.Unlock()
	if jobs == nil {
		return ErrNotRunning
	}
	j := job{run: fn, finished: make(chan struct{})}
	select {
	case jobs <- j:
	case <-done:
		return ErrNotRunning
	case <-ctx.Done():
		return ctx.Err()
	}
	<-j.finished
	return nil
}

// Trigger adds the folder to the run queue. It returns false when the daemon
// does not run or does not know the folder.
func (d *Daemon) Trigger(path string) bool {
	d.mu.Lock()
	q := d.q
	d.mu.Unlock()
	if q == nil {
		return false
	}
	for i, f := range d.Folders {
		if f.Path == path {
			q.add(i)
			return true
		}
	}
	return false
}

// Run runs one folder at a time, so that LLM calls and file changes never
// overlap. Watchers and schedules only add folders to the run queue.
func (d *Daemon) Run(ctx context.Context) error {
	q := &runQueue{queued: map[int]bool{}, ch: make(chan int, len(d.Folders))}
	jobs, done := make(chan job), make(chan struct{})
	d.mu.Lock()
	d.q, d.jobs, d.done = q, jobs, done
	d.mu.Unlock()
	defer close(done)
	var wg sync.WaitGroup
	for i, f := range d.Folders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if f.Schedule != nil {
				d.schedule(ctx, f, func() { q.add(i) })
			} else {
				d.watch(ctx, f, func() { q.add(i) })
			}
		}()
	}
	skipped := map[int]bool{}
	poll := time.NewTicker(d.PausePoll)
	defer poll.Stop()
	defer wg.Wait()

	for {
		select {
		case <-ctx.Done():
			return nil
		case j := <-jobs:
			j.run(ctx)
			close(j.finished)
		case <-poll.C:
			for i := range skipped {
				if !d.Paused(d.Folders[i].Path) {
					delete(skipped, i)
					q.add(i)
				}
			}
		case i := <-q.ch:
			q.take(i)
			f := d.Folders[i]
			if d.Paused(f.Path) {
				skipped[i] = true
				continue
			}
			retry, err := f.Run(ctx)
			if err != nil && ctx.Err() == nil {
				d.Log.Error("run", "folder", f.Path, "err", err)
			}
			if retry > 0 {
				time.AfterFunc(retry, func() { q.add(i) })
			}
		}
	}
}

func (d *Daemon) watch(ctx context.Context, f Folder, trigger func()) {
	w := &Watcher{
		Dir:      f.Path,
		Debounce: d.Debounce,
		Rescan:   d.Rescan,
		OnChange: func(context.Context) time.Duration { trigger(); return 0 },
	}
	for {
		err := w.Run(ctx)
		if err == nil {
			return
		}
		d.Log.Warn("watch", "folder", f.Path, "err", err, "retry", d.RetryWatch)
		select {
		case <-ctx.Done():
			return
		case <-time.After(d.RetryWatch):
		}
	}
}

func (d *Daemon) schedule(ctx context.Context, f Folder, trigger func()) {
	for {
		next := f.Schedule.Next(time.Now())
		d.Log.Info("scheduled", "folder", f.Path, "next", next.Format(time.DateTime))
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
			trigger()
		}
	}
}

// runQueue holds each folder at most once. Its channel has room for every
// folder, so add never blocks.
type runQueue struct {
	mu     sync.Mutex
	queued map[int]bool
	ch     chan int
}

func (q *runQueue) add(i int) {
	q.mu.Lock()
	if q.queued[i] {
		q.mu.Unlock()
		return
	}
	q.queued[i] = true
	q.mu.Unlock()
	q.ch <- i
}

func (q *runQueue) take(i int) {
	q.mu.Lock()
	delete(q.queued, i)
	q.mu.Unlock()
}
