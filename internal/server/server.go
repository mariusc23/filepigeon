package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/daemon"
	"github.com/mariusc23/filepigeon/internal/state"
)

const cookieName = "filepigeon_session"

type Server struct {
	Store  *state.Store
	Config func() *config.Config
	Reload func() error
	// Files is held during every change to files, so that the daemon and
	// the API never move files at the same time.
	Files *sync.Mutex
	Trash core.Trash
	Token string
	UI    fs.FS
	Hub   *Hub
	// Addr is the listen address. On a loopback address, requests must name
	// a loopback host, which blocks DNS rebinding from web pages.
	Addr    string
	Trigger func(folder string) bool
	Detect  func(ctx context.Context) []config.Server
	Preview func(ctx context.Context, data []byte, folder string, useModel bool) (core.Plan, error)
	// Organize plans the files with the rules of their folders. It applies
	// what an auto folder may apply and queues the rest for review.
	Organize func(ctx context.Context, paths []string) (OrganizeResult, error)
	// Suggest asks the model for a config draft. It saves nothing.
	Suggest func(ctx context.Context, req SuggestRequest) (SuggestResult, error)

	WebAccessOverride string

	configMu sync.Mutex
}

func (s *Server) Handler() http.Handler {
	if s.Files == nil {
		s.Files = &sync.Mutex{}
	}
	api := http.NewServeMux()
	api.HandleFunc("POST /api/session", s.session)
	api.HandleFunc("GET /api/status", s.status)
	api.HandleFunc("POST /api/folders/run", s.runFolder)
	api.HandleFunc("POST /api/pause", s.pause(true))
	api.HandleFunc("POST /api/resume", s.pause(false))
	api.HandleFunc("GET /api/queue", s.queue)
	api.HandleFunc("POST /api/queue/approve", s.approve)
	api.HandleFunc("POST /api/queue/reject", s.reject)
	api.HandleFunc("GET /api/history", s.history)
	api.HandleFunc("GET /api/history/{id}", s.plan)
	api.HandleFunc("POST /api/history/{id}/undo", s.undo)
	api.HandleFunc("GET /api/activity", s.activity)
	api.HandleFunc("GET /api/providers", s.providers)
	api.HandleFunc("GET /api/events", s.events)
	api.HandleFunc("POST /api/apply", s.apply)
	api.HandleFunc("POST /api/undo", s.undo)
	api.HandleFunc("GET /api/config", s.getConfig)
	api.HandleFunc("GET /api/config/reference", s.configReference)
	api.HandleFunc("PUT /api/config", s.putConfig)
	api.HandleFunc("POST /api/config/set", s.setConfig)
	api.HandleFunc("POST /api/config/providers", s.addProvider)
	api.HandleFunc("POST /api/preview", s.preview)
	api.HandleFunc("POST /api/organize", s.organize)
	api.HandleFunc("POST /api/suggest", s.suggest)
	api.HandleFunc("GET /api/recipes", s.listRecipes)
	api.HandleFunc("POST /api/recipes/add", s.addRecipe)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]string{"status": "ok"})
	})
	mux.Handle("/api/", s.auth(api))
	ui := http.FileServerFS(s.UI)
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Embedded files have no modification time, so without this header a
		// browser keeps an old UI after an upgrade.
		w.Header().Set("Cache-Control", "no-cache")
		ui.ServeHTTP(w, r)
	}))
	return s.checkHost(mux)
}

func (s *Server) checkHost(next http.Handler) http.Handler {
	host, port, err := net.SplitHostPort(s.Addr)
	loopback := err == nil && (host == "localhost" || net.ParseIP(host).IsLoopback())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loopback {
			h, p, err := net.SplitHostPort(r.Host)
			if err != nil || p != port || !(h == "localhost" || net.ParseIP(h).IsLoopback()) {
				http.Error(w, "unexpected host", http.StatusMisdirectedRequest)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			if s.validToken(bearer) {
				next.ServeHTTP(w, r)
				return
			}
			writeError(w, http.StatusUnauthorized, errors.New("bad token"))
			return
		}
		c, err := r.Cookie(cookieName)
		events := r.Method == http.MethodGet && r.URL.Path == "/api/events"
		if err != nil || !s.validSession(c.Value) || !events && !s.validKey(r.Header.Get(keyHeader)) {
			writeError(w, http.StatusUnauthorized, errors.New("open the UI with `filepigeon open`"))
			return
		}
		// The session cookie goes with any request to this host, so a page
		// on another local port could send one. Such a page cannot fake the
		// Origin header.
		if r.Method != http.MethodGet && r.Header.Get("Origin") != "http://"+r.Host {
			writeError(w, http.StatusForbidden, errors.New("cross-origin request"))
			return
		}
		level := s.webAccess()
		if err := allowWeb(level, r); err != nil {
			writeError(w, http.StatusForbidden, err)
			return
		}
		if level != config.AccessFull {
			r = r.WithContext(context.WithValue(r.Context(), limitedKey{}, true))
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) webAccess() string {
	if s.WebAccessOverride != "" {
		return s.WebAccessOverride
	}
	return s.Config().Web.Level()
}

// limitedKey marks a browser request below full access. Such a request must
// not choose the config that the server uses, because the config names the
// folders to read and the URLs and API keys to send them to.
type limitedKey struct{}

func limited(r *http.Request) bool {
	v, _ := r.Context().Value(limitedKey{}).(bool)
	return v
}

var reviewWrites = []string{"/api/folders/run", "/api/pause", "/api/resume", "/api/queue/approve", "/api/queue/reject"}

func allowWeb(level string, r *http.Request) error {
	p := r.URL.Path
	switch {
	case r.Method == http.MethodGet, level == config.AccessFull, p == "/api/preview":
		return nil
	case level == config.AccessReview:
		undo := strings.HasPrefix(p, "/api/history/") && strings.HasSuffix(p, "/undo")
		if undo || slices.Contains(reviewWrites, p) {
			return nil
		}
		return errors.New("the web UI can only review, undo, run and pause (web access: review)")
	}
	return errors.New("the web UI is read-only (web access: read)")
}

func (s *Server) validToken(t string) bool {
	return subtle.ConstantTimeCompare([]byte(t), []byte(s.Token)) == 1
}

// keyHeader carries the request key. The browser sends the session cookie to
// every server on this host, whatever the port, so a cookie alone is not
// enough. The page keeps the key in its own storage, which other ports cannot
// read. EventSource cannot send a header, so the event stream needs only the
// cookie; it changes nothing.
const keyHeader = "X-Filepigeon-Key"

func (s *Server) requestKey() string {
	mac := hmac.New(sha256.New, []byte(s.Token))
	mac.Write([]byte("filepigeon web request"))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) validKey(v string) bool {
	return subtle.ConstantTimeCompare([]byte(v), []byte(s.requestKey())) == 1
}

// sessionValue is the cookie value. It is not the token: other servers on
// localhost get the cookie too, and the token as a bearer token has no web
// access limit. The value comes from the token, so a session stays valid
// when serve restarts.
func (s *Server) sessionValue() string {
	mac := hmac.New(sha256.New, []byte(s.Token))
	mac.Write([]byte("filepigeon web session"))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) validSession(v string) bool {
	return subtle.ConstantTimeCompare([]byte(v), []byte(s.sessionValue())) == 1
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") == "" {
		writeError(w, http.StatusUnauthorized, errors.New("send the token as a bearer token"))
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    s.sessionValue(),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, map[string]string{"key": s.requestKey()})
}

type folderStatus struct {
	Path      string    `json:"path"`
	Dest      string    `json:"dest"`
	Mode      string    `json:"mode"`
	Schedule  string    `json:"schedule,omitempty"`
	Copy      bool      `json:"copy,omitempty"`
	Provider  string    `json:"provider,omitempty"`
	Rules     []string  `json:"rules"`
	Rename    string    `json:"rename,omitempty"`
	Recursive bool      `json:"recursive,omitempty"`
	Paused    bool      `json:"paused"`
	LastRun   time.Time `json:"last_run"`
	LastError string    `json:"last_error,omitempty"`
	Applied   int       `json:"applied"`
	Queued    int       `json:"queued"`
}

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	all, err := s.Store.Folder(state.AllFolders)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	waiting, err := s.Store.Queue("")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	cfg := s.Config()
	folders := []folderStatus{}
	for _, f := range cfg.Folders {
		st, err := s.Store.Folder(f.Path)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		items, err := s.Store.Queue(f.Path)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		folders = append(folders, folderStatus{
			Path: f.Path, Dest: f.Dest, Mode: f.Mode, Schedule: f.Schedule, Copy: f.Copy, Provider: f.Provider,
			Rules: append([]string{}, f.Rules...), Rename: f.Rename, Recursive: f.Recursive,
			Paused: st.Paused || all.Paused, LastRun: st.LastRun, LastError: st.LastError, Applied: st.Applied, Queued: len(items),
		})
	}
	home, _ := os.UserHomeDir()
	writeJSON(w, map[string]any{
		"paused_all": all.Paused, "config": cfg.Path, "home": home, "folders": folders, "web_access": s.webAccess(),
		"queued": len(waiting),
	})
}

type folderRequest struct {
	Path string `json:"path"`
}

func (s *Server) runFolder(w http.ResponseWriter, r *http.Request) {
	var req folderRequest
	if !readJSON(w, r, &req) {
		return
	}
	paths := []string{req.Path}
	if req.Path == "" {
		paths = nil
		for _, f := range s.Config().Folders {
			paths = append(paths, f.Path)
		}
	}
	var queued []string
	for _, p := range paths {
		if s.Trigger != nil && s.Trigger(p) {
			queued = append(queued, p)
		}
	}
	if req.Path != "" && len(queued) == 0 {
		writeError(w, http.StatusNotFound, fmt.Errorf("%s is not a running folder", req.Path))
		return
	}
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{"queued": nonNil(queued)})
}

func (s *Server) pause(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req folderRequest
		if !readJSON(w, r, &req) {
			return
		}
		var err error
		switch {
		case req.Path != "":
			err = s.Store.SetPaused(req.Path, paused)
		case paused:
			err = s.Store.SetPaused(state.AllFolders, true)
		default:
			err = s.Store.ResumeAll()
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		s.Hub.Publish(Event{Type: "status"})
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) queue(w http.ResponseWriter, _ *http.Request) {
	items, err := s.Store.Queue("")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if items == nil {
		items = []state.QueueItem{}
	}
	writeJSON(w, items)
}

type decideRequest struct {
	IDs   []int64           `json:"ids"`
	Names map[string]string `json:"names"`
}

func (s *Server) items(w http.ResponseWriter, r *http.Request) ([]state.QueueItem, map[string]string, bool) {
	var req decideRequest
	if !readJSON(w, r, &req) {
		return nil, nil, false
	}
	if len(req.IDs) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("ids is empty"))
		return nil, nil, false
	}
	var items []state.QueueItem
	for _, id := range req.IDs {
		it, err := s.Store.QueueItem(id)
		if err != nil {
			writeError(w, statusFor(err), err)
			return nil, nil, false
		}
		if it.Status == state.StatusRejected {
			writeError(w, http.StatusConflict, fmt.Errorf("queue item %d was rejected", id))
			return nil, nil, false
		}
		items = append(items, it)
	}
	return items, req.Names, true
}

func (s *Server) approve(w http.ResponseWriter, r *http.Request) {
	items, names, ok := s.items(w, r)
	if !ok {
		return
	}
	for i := range items {
		name, ok := names[strconv.FormatInt(items[i].ID, 10)]
		if !ok {
			continue
		}
		if err := rename(&items[i], name); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("item %d: %w", items[i].ID, err))
			return
		}
	}
	s.Files.Lock()
	planID, done, err := s.Store.Approve(items, s.Trash)
	s.Files.Unlock()
	s.Hub.Publish(Event{Type: "queue"})
	resp := map[string]any{"plan_id": planID, "done": done}
	if err != nil {
		resp["error"] = err.Error()
	}
	writeJSON(w, resp)
}

// rename changes the file name of the item's last move or copy. The folder
// stays, so a name from the UI cannot move a file somewhere else. Tag actions
// after it follow the file to its new name.
func rename(it *state.QueueItem, name string) error {
	n := len(it.Actions) - 1
	for n >= 0 && it.Actions[n].Kind == core.KindTag {
		n--
	}
	if n < 0 {
		return errors.New("a tag action has no name")
	}
	last := &it.Actions[n]
	if last.Kind == core.KindTrash {
		return errors.New("a trash action has no name")
	}
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || len(name) > 255 {
		return fmt.Errorf("%q is not a valid file name", name)
	}
	last.To = filepath.Join(filepath.Dir(last.To), name)
	for j := n + 1; j < len(it.Actions); j++ {
		it.Actions[j].From, it.Actions[j].To = last.To, last.To
	}
	return nil
}

func (s *Server) reject(w http.ResponseWriter, r *http.Request) {
	items, _, ok := s.items(w, r)
	if !ok {
		return
	}
	for _, it := range items {
		if err := s.Store.Reject(it.ID); err != nil {
			writeError(w, statusFor(err), err)
			return
		}
	}
	s.Hub.Publish(Event{Type: "queue"})
	w.WriteHeader(http.StatusNoContent)
}

func limit(r *http.Request, def int) int {
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 1000 {
		return n
	}
	return def
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	plans, err := s.Store.History(limit(r, 50))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if plans == nil {
		plans = []state.PlanSummary{}
	}
	writeJSON(w, plans)
}

func (s *Server) plan(w http.ResponseWriter, r *http.Request) {
	s.entries(w, r.PathValue("id"), 1000)
}

func (s *Server) activity(w http.ResponseWriter, r *http.Request) {
	s.entries(w, "", limit(r, 100))
}

func (s *Server) entries(w http.ResponseWriter, planID string, n int) {
	entries, err := s.Store.Entries(planID, n)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if entries == nil {
		entries = []state.Entry{}
	}
	writeJSON(w, entries)
}

func (s *Server) undo(w http.ResponseWriter, r *http.Request) {
	s.Files.Lock()
	id, n, err := core.UndoPlan(s.Store, s.Trash, r.PathValue("id"))
	s.Files.Unlock()
	s.Hub.Publish(Event{Type: "history"})
	resp := map[string]any{"plan_id": id, "reverted": n}
	switch {
	case errors.Is(err, core.ErrNothingToUndo):
		writeError(w, http.StatusConflict, err)
		return
	case err != nil:
		resp["error"] = err.Error()
	}
	writeJSON(w, resp)
}

func (s *Server) providers(w http.ResponseWriter, r *http.Request) {
	type provider struct {
		Name   string `json:"name"`
		URL    string `json:"url"`
		Model  string `json:"model"`
		Status string `json:"status"`
	}
	cfg := s.Config()
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		names = append(names, name)
	}
	slices.Sort(names)
	configured := []provider{}
	for _, name := range names {
		p := cfg.Providers[name]
		configured = append(configured, provider{name, p.URL, p.Model, config.Probe(r.Context(), p)})
	}
	detected := []config.Server{}
	if s.Detect != nil {
		detected = s.Detect(r.Context())
	}
	writeJSON(w, map[string]any{"configured": configured, "detected": detected})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, errors.New("streaming is not supported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	events, cancel := s.Hub.Subscribe()
	defer cancel()
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
		case e := <-events:
			data, _ := json.Marshal(e)
			fmt.Fprintf(w, "data: %s\n\n", data)
		}
		flusher.Flush()
	}
}

func (s *Server) apply(w http.ResponseWriter, r *http.Request) {
	var plan core.Plan
	if !readJSON(w, r, &plan) {
		return
	}
	if plan.ID == "" || len(plan.Actions) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("the plan has no id or no actions"))
		return
	}
	s.Files.Lock()
	n, err := core.Apply(plan, s.Store, s.Trash)
	s.Files.Unlock()
	s.Hub.Publish(Event{Type: "history"})
	resp := map[string]any{"plan_id": plan.ID, "applied": n}
	if err != nil {
		resp["error"] = err.Error()
	}
	writeJSON(w, resp)
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func statusFor(err error) int {
	switch {
	case errors.Is(err, state.ErrNoItem):
		return http.StatusNotFound
	case errors.Is(err, daemon.ErrNotRunning):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.ContentLength == 0 {
		return true
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
