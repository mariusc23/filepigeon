//go:build desktop

package main

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/server"
)

//go:embed tray.png
var trayIcon []byte

const bundleID = "com.github.mariusc23.filepigeon"

// onFiles receives the files that are dropped on the menu bar icon or sent
// with the Finder service.
var onFiles func(paths []string)

func init() {
	extraCommands = append(extraCommands, newAppCmd)
	// Finder starts the app bundle without arguments.
	if len(os.Args) == 1 && strings.Contains(os.Args[0], ".app/Contents/MacOS/") {
		os.Args = append(os.Args, "app")
	}
}

func newAppCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "app",
		Short: "Run filepigeon in the menu bar, with the daemon inside",
		Long: `Run filepigeon in the menu bar. The app runs the daemon, like serve. If a serve or
watch already runs on the same state database, the app uses that one.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runApp(cmd.Context())
		},
	}
}

type desktop struct {
	a     *app
	ctx   context.Context
	app   *application.App
	tray  *application.SystemTray
	notes *notifications.NotificationService

	summary, problem, pause, run, allowNotes *application.MenuItem

	daemons sync.WaitGroup

	mu     sync.Mutex
	client *client
	paused bool
	window *application.WebviewWindow
	// windowBase is the daemon that the window shows. Only the main thread
	// uses it.
	windowBase string
}

func (a *app) runApp(ctx context.Context) error {
	if f, err := a.openAppLog(); err == nil {
		defer f.Close()
		slog.SetDefault(slog.New(slog.NewTextHandler(io.MultiWriter(os.Stderr, f), nil)))
	}
	signalled := ctx
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var started sync.Once

	d := &desktop{a: a, ctx: ctx, notes: notifications.New()}
	d.app = application.New(application.Options{
		Name:        "filepigeon",
		Description: "Organizes files with rules and local or cloud LLMs",
		Services:    []application.Service{application.NewService(d.notes)},
		Assets:      application.AssetOptions{Handler: http.NotFoundHandler()},
		Mac:         application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:               bundleID,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { d.show("") },
		},
		OnShutdown: func() {
			// connect adds to daemons only while it holds mu and the
			// context is live, so Wait cannot miss a daemon.
			d.mu.Lock()
			stop()
			d.mu.Unlock()
			stopped := make(chan struct{})
			go func() {
				d.daemons.Wait()
				close(stopped)
			}()
			select {
			case <-stopped:
			case <-time.After(5 * time.Second):
			}
		},
	})
	d.buildTray()
	go func() {
		<-signalled.Done()
		d.app.Quit()
	}()
	// The daemon starts only here, after Wails has made sure that this is
	// the one instance of the app.
	d.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		started.Do(func() {
			onFiles = d.organize
			application.InvokeAsync(registerServices)
			go d.enableDrop()
			go d.connect()
			d.setupNotifications()
		})
	})
	return d.app.Run()
}

// openAppLog keeps a log next to the state database, because an app that
// Finder starts has no terminal for its output.
func (a *app) openAppLog() (*os.File, error) {
	dir := filepath.Dir(a.statePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, "app.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

func (d *desktop) buildTray() {
	menu := d.app.NewMenu()
	d.summary = menu.Add("Starting").OnClick(func(*application.Context) { d.show("review") })
	d.problem = menu.Add("").SetHidden(true).OnClick(func(*application.Context) { d.show("folders") })
	menu.AddSeparator()
	menu.Add("Open filepigeon").OnClick(func(*application.Context) { d.show("") })
	d.run = menu.Add("Run all folders now").OnClick(func(*application.Context) {
		d.post("/api/folders/run", map[string]string{})
	})
	d.pause = menu.Add("Pause all").OnClick(func(*application.Context) {
		d.mu.Lock()
		path := "/api/pause"
		if d.paused {
			path = "/api/resume"
		}
		d.mu.Unlock()
		d.post(path, map[string]string{})
	})
	menu.AddSeparator()
	d.allowNotes = menu.Add("Allow notifications…").SetHidden(true).OnClick(func(*application.Context) {
		if err := d.app.Browser.OpenURL(notificationSettingsURL); err != nil {
			slog.Error("open notification settings", "err", err)
		}
	})
	login := menu.AddCheckbox("Open at login", false)
	if st, err := d.app.Autostart.Status(); err == nil {
		login.SetChecked(st.Enabled)
	}
	login.OnClick(func(ctx *application.Context) {
		item := ctx.ClickedMenuItem()
		var err error
		if item.Checked() {
			err = d.app.Autostart.Enable()
		} else {
			err = d.app.Autostart.Disable()
		}
		if err != nil {
			item.SetChecked(!item.Checked())
			d.app.Dialog.Error().SetTitle("Open at login").SetMessage(err.Error()).Show()
		}
	})
	menu.AddSeparator()
	menu.Add("Quit filepigeon").SetAccelerator("CmdOrCtrl+Q").OnClick(func(*application.Context) { d.app.Quit() })

	d.tray = d.app.SystemTray.New()
	d.tray.SetTemplateIcon(trayIcon)
	d.tray.SetTooltip("filepigeon")
	d.tray.SetMenu(menu)
	d.setOnline(false)
}

// connect runs the daemon, or uses the one that a serve or watch on the same
// state database runs, and keeps the menu up to date. When that daemon stops,
// connect starts its own.
func (d *desktop) connect() {
	o := daemonOptions{debounce: 2 * time.Second, rescan: 5 * time.Minute, settle: 3 * time.Second, anyPort: true}
	var own chan error
	var retry time.Time
	for d.ctx.Err() == nil {
		if own == nil && time.Now().After(retry) && !d.a.daemonLocked() {
			d.mu.Lock()
			if d.ctx.Err() != nil {
				d.mu.Unlock()
				return
			}
			d.daemons.Add(1)
			d.mu.Unlock()
			own = make(chan error, 1)
			go func(done chan<- error) {
				defer d.daemons.Done()
				defer startAppleHelper()()
				done <- d.a.runDaemon(d.ctx, defaultAddr, nil, nil, o)
			}(own)
		}
		c := d.a.reachDaemon(d.ctx)
		if c == nil {
			select {
			case err := <-own:
				own = nil
				if err != nil && !errors.Is(err, errLocked) {
					slog.Error("daemon stopped", "err", err)
					d.setSummary("Not running: " + firstLine(err.Error()))
					retry = time.Now().Add(10 * time.Second)
				}
			case <-time.After(500 * time.Millisecond):
			case <-d.ctx.Done():
				return
			}
			continue
		}
		slog.Info("using daemon", "addr", c.base, "own", own != nil)
		d.mu.Lock()
		d.client = c
		d.mu.Unlock()
		application.InvokeAsync(func() { d.follow(c, "") })
		d.setOnline(true)
		d.refresh()
		err := followEvents(d.ctx, c, func(e daemonEvent) {
			d.refresh()
			d.notify(e)
		})
		if d.ctx.Err() != nil {
			return
		}
		slog.Warn("lost the daemon", "err", err)
		d.mu.Lock()
		d.client = nil
		d.mu.Unlock()
		d.setOnline(false)
	}
}

// startAppleHelper starts filepigeon-fm from the app bundle before the daemon,
// so that the first run of an "apple" provider finds it.
func startAppleHelper() (stop func()) {
	exe, err := os.Executable()
	if err != nil {
		return func() {}
	}
	host, port, _ := net.SplitHostPort(config.AppleAddr)
	stop, err = startHelper(filepath.Join(filepath.Dir(exe), "filepigeon-fm"), config.AppleAddr, 5*time.Second,
		"--host", host, "--port", port, "--exit-with-stdin")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("start the Apple Intelligence helper", "err", err)
	}
	return stop
}

// enableDrop waits for the menu bar icon, because Wails creates it after the
// app starts.
func (d *desktop) enableDrop() {
	for range 50 {
		done := make(chan bool, 1)
		application.InvokeAsync(func() { done <- enableTrayDrop() })
		if <-done {
			return
		}
		select {
		case <-d.ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	slog.Warn("the menu bar icon does not take dropped files")
}

// organize waits for the daemon, because the Finder service can start the
// app.
func (d *desktop) organize(paths []string) {
	go func() {
		c := d.current()
		for wait := 0; c == nil && wait < 300 && d.ctx.Err() == nil; wait++ {
			time.Sleep(100 * time.Millisecond)
			c = d.current()
		}
		if c == nil {
			d.showError("The daemon did not start, so the files were not organized.")
			return
		}
		var res server.OrganizeResult
		if err := c.do(d.ctx, http.MethodPost, "/api/organize", map[string]any{"paths": paths}, &res); err != nil {
			slog.Error("organize", "err", err)
			d.showError(err.Error())
			return
		}
		slog.Info("organize", "files", len(paths), "organized", res.Organized, "review", res.Review, "unchanged", res.Unchanged, "problems", len(res.Problems))
		d.refresh()
		if res.Review > 0 {
			d.show("review")
		}
		if len(res.Problems) > 0 {
			var lines []string
			for _, p := range res.Problems {
				lines = append(lines, tildePath(p.Path)+": "+p.Error)
			}
			d.showError(strings.Join(lines, "\n"))
		}
		if res.Organized == 0 && res.Review == 0 && len(res.Problems) == 0 {
			d.tell("Nothing to change", files(res.Unchanged)+" already in place")
		}
	}()
}

func (d *desktop) showError(msg string) {
	application.InvokeAsync(func() {
		d.app.Dialog.Error().SetTitle("filepigeon").SetMessage(msg).Show()
	})
}

func (d *desktop) tell(title, body string) {
	err := d.notes.SendNotification(notifications.NotificationOptions{ID: fmt.Sprint(time.Now().UnixNano()), Title: title, Body: body})
	if err != nil {
		slog.Info("notification", "err", err)
	}
}

func (d *desktop) current() *client {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.client
}

func (d *desktop) refresh() {
	c := d.current()
	if c == nil {
		return
	}
	st, err := readTrayStatus(d.ctx, c)
	if err != nil {
		slog.Warn("read status", "err", err)
		return
	}
	d.mu.Lock()
	d.paused = st.Paused
	d.mu.Unlock()
	notesOn, _ := d.notes.CheckNotificationAuthorization()
	application.InvokeAsync(func() {
		d.allowNotes.SetHidden(notesOn)
		d.tray.SetLabel(st.label())
		d.summary.SetLabel(st.summary()).SetEnabled(true)
		d.problem.SetLabel(st.problem()).SetHidden(st.problem() == "")
		if st.Paused {
			d.pause.SetLabel("Resume all")
		} else {
			d.pause.SetLabel("Pause all")
		}
		tip := "filepigeon: " + st.summary()
		if st.Paused {
			tip += ", paused"
		}
		d.tray.SetTooltip(tip)
	})
}

func (d *desktop) setOnline(online bool) {
	application.InvokeAsync(func() {
		d.run.SetEnabled(online)
		d.pause.SetEnabled(online)
		if !online {
			d.tray.SetLabel("")
			d.summary.SetLabel("Starting").SetEnabled(false)
			d.problem.SetHidden(true)
		}
	})
}

func (d *desktop) setSummary(text string) {
	application.InvokeAsync(func() { d.summary.SetLabel(text).SetEnabled(false) })
}

func (d *desktop) post(path string, body any) {
	c := d.current()
	if c == nil {
		return
	}
	go func() {
		if err := c.do(d.ctx, http.MethodPost, path, body, nil); err != nil {
			slog.Error("menu action", "path", path, "err", err)
			d.showError(err.Error())
			return
		}
		d.refresh()
	}()
}

// show opens the web UI in a window, at route when it is not empty. The
// first load signs the window in with the token, which stays in this
// process.
func (d *desktop) show(route string) {
	c := d.current()
	if c == nil {
		return
	}
	application.InvokeAsync(func() {
		if d.window == nil {
			to := route
			if to == "" {
				to = "review"
			}
			d.window = d.app.Window.NewWithOptions(application.WebviewWindowOptions{
				Name:      "main",
				Title:     "filepigeon",
				Width:     1180,
				Height:    800,
				MinWidth:  420,
				MinHeight: 480,
				URL:       windowURL(c, to),
			})
			d.windowBase = c.base
			d.window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
				d.window.Hide()
				e.Cancel()
				application.InvokeAsync(func() { showInAppSwitcher(false) })
			})
		} else if !d.follow(c, route) && route != "" {
			d.window.ExecJS(fmt.Sprintf("location.hash = %q", route))
		}
		showInAppSwitcher(true)
		d.window.Show()
		d.window.Focus()
		d.app.Show()
	})
}

// follow loads the UI of the daemon c in the window when the window shows
// another daemon, for example one that stopped. It runs on the main thread
// and returns true when it loads the window.
func (d *desktop) follow(c *client, route string) bool {
	if d.window == nil || d.windowBase == c.base {
		return false
	}
	d.window.SetURL(windowURL(c, cmp.Or(route, "review")))
	d.windowBase = c.base
	return true
}

func windowURL(c *client, to string) string {
	return c.base + "/#token=" + url.QueryEscape(c.token) + "&to=" + url.QueryEscape(to)
}

const (
	organizedCategory = "organized"
	undoAction        = "undo"
	// macOS asks for permission only once per bundle ID. After that, the
	// user can only turn notifications on in System Settings.
	notificationSettingsURL = "x-apple.systempreferences:com.apple.Notifications-Settings.extension?id=" + bundleID
)

func (d *desktop) setupNotifications() {
	err := d.notes.RegisterNotificationCategory(notifications.NotificationCategory{
		ID:      organizedCategory,
		Actions: []notifications.NotificationAction{{ID: undoAction, Title: "Undo"}},
	})
	if err != nil {
		slog.Warn("register notification actions", "err", err)
	}
	d.notes.OnNotificationResponse(func(r notifications.NotificationResult) {
		if r.Error != nil {
			slog.Warn("notification response", "err", r.Error)
			return
		}
		plan, _ := r.Response.UserInfo["plan_id"].(string)
		switch r.Response.ActionIdentifier {
		case undoAction:
			if plan != "" {
				d.post("/api/history/"+url.PathEscape(plan)+"/undo", nil)
			}
		default:
			d.show("history")
		}
	})
	ok, err := d.notes.RequestNotificationAuthorization()
	if err != nil || !ok {
		slog.Info("notifications are off", "err", err)
	}
	application.InvokeAsync(func() { d.allowNotes.SetHidden(ok) })
}

func (d *desktop) notify(e daemonEvent) {
	title, body, ok := organizedMessage(e)
	if !ok {
		return
	}
	err := d.notes.SendNotificationWithActions(notifications.NotificationOptions{
		ID:         e.Data.PlanID,
		Title:      title,
		Body:       body,
		CategoryID: organizedCategory,
		Data:       map[string]any{"plan_id": e.Data.PlanID},
	})
	if err != nil {
		slog.Warn("notification", "err", err)
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
