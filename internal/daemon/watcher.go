package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/fsnotify/fsnotify"
)

type Watcher struct {
	Dir string
	// Downloads write in many chunks and then rename. Debounce waits for the folder to settle.
	Debounce time.Duration
	// fsnotify can drop events. The periodic rescan reconciles what it missed.
	Rescan time.Duration
	// OnChange returns how long to wait before it must run again, or 0.
	OnChange func(ctx context.Context) time.Duration
}

func (w *Watcher) Run(ctx context.Context) error {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer fw.Close()
	if err := fw.Add(w.Dir); err != nil {
		return err
	}

	settle := time.NewTimer(w.Debounce)
	defer settle.Stop()
	rescan := time.NewTicker(w.Rescan)
	defer rescan.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-fw.Events:
			if !ok {
				return nil
			}
			settle.Reset(w.Debounce)
		case err, ok := <-fw.Errors:
			if !ok {
				return nil
			}
			if !errors.Is(err, fsnotify.ErrEventOverflow) {
				return err
			}
			settle.Reset(w.Debounce)
		case <-settle.C:
			if retry := w.OnChange(ctx); retry > 0 {
				settle.Reset(retry)
			}
		case <-rescan.C:
			if retry := w.OnChange(ctx); retry > 0 {
				settle.Reset(retry)
			}
		}
	}
}
