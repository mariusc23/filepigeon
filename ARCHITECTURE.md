# filepigeon architecture

filepigeon organizes files with deterministic rules first and an LLM second.
It runs as a CLI, a background server with a web UI, and a desktop app. All
three share one Go core and one binary.

## Decisions

| Area | Choice | Reason |
|---|---|---|
| Language | Go | Single static binary, easy cross-compilation, good fit for daemons. |
| CLI | `spf13/cobra` | Subcommands, help, and shell completion. |
| Web UI | Plain HTML, CSS and ES modules in `web/dist`, embedded with `go:embed`. No build step. | `go build` makes the whole product. The UI is a few views over a JSON API, so a framework would add a Node toolchain and little else. |
| Desktop | Wails v3 (tray + window) | Uses the system webview and renders the same SPA. |
| File watching | `fsnotify` + periodic reconcile scan | Watchers drop events. The scan is the source of truth. |
| LLM | One OpenAI-compatible client with JSON-schema output | Ollama, LM Studio, llama.cpp, vLLM and OpenRouter all accept it. Native SDKs come later if a provider needs them. |
| Config | One YAML file, `~/.config/filepigeon/config.yaml` | Readable by hand and in git. A YAML node API lets the web UI edit it and keep comments. |
| State | SQLite (`modernc.org/sqlite`) from M1 | LLM cache, stored plans, journal. Pure Go, so no cgo. |
| cgo | Not in the CLI or server | Keeps `CGO_ENABLED=0` cross-builds. Only the desktop build needs cgo. |

## Layout

```
cmd/filepigeon/     the binary: plan, apply, undo, watch, serve, review, pause, status
internal/core/      file signals, rules, templates, planner, apply/undo, safe moves
internal/config/    YAML config, rule compiler, built-in rules
internal/extract/   text extraction per file type (plain text, PDF, OOXML)
internal/llm/       model over an OpenAI-compatible API, answer cache
internal/state/     SQLite: journal, LLM cache, review queue, folder state
internal/trash/     macOS /usr/bin/trash (keeps Put Back), freedesktop trash
internal/daemon/    folder watcher, run queue and schedules
internal/server/    HTTP API, token auth, event stream
web/dist/           the web UI, embedded in the binary
desktop/            Wails v3 shell (not created yet)
```

## Core flow

```
scan ─▶ extract ─▶ classify (rules, then LLM) ─▶ Plan ─▶ review ─▶ apply ─▶ journal
                                                                              │
                                                              undo ◀──────────┘
```

1. **The LLM never touches the filesystem.** Classification produces a `Plan`,
   which is a list of moves. The CLI prints it, the web UI shows it as a
   review queue, and auto mode applies it.
2. **Apply never overwrites.** If a target exists, the action fails. The
   planner picks a free name (`name (2).ext`) before that.
3. **Every apply is journaled.** Each action is recorded in SQLite right after
   it succeeds. `undo` reverses the last plan that is not undone yet, one
   action at a time, so an interrupted undo can run again.
4. **Rules come first.** Small local models are inconsistent. Extension and
   metadata rules decide what they can. The LLM only gets the rest, and it
   must answer from a fixed category list. A rule can also match on the
   LLM's category (`match: { category: Finance }`). The planner asks the
   model only when a category rule's other conditions match, and asks for
   the category and every field the remaining rules can use in one call.

## Processes

Only one process may own the watchers. `serve` writes its address and PID
to `daemon.json` next to the state database and removes the file when it
stops. CLI commands that change files or state (`review approve` and
`reject`, `pause`, `resume`, `run`, `undo`, `apply`, `plan --apply`) read
that file, check `/api/health` with a one-second timeout, and send the change
to serve with the bearer token. When serve does not answer, or with
`--no-daemon`, they do the work in their own process. Reads (`review`,
`status`, `plan`) always use the state database directly. `watch` refuses to
start while serve runs.

The CLI and the daemon share the SQLite state:

- **One run at a time.** Watchers and schedules only add a folder to the run
  queue. One worker runs the folders one by one, so LLM calls and file
  changes never overlap. A folder with `schedule` runs only on its schedule;
  other folders are watched.
- **Review queue.** A run applies what may run without review (`auto`
  folders, except held renames) and syncs the rest into the `queue` table:
  one row for each file, keyed by its path. A new scan updates the row
  instead of adding one. A row goes away when its file goes away or no
  longer gets an action. A rejected file stays out until its size or mtime
  changes. `review approve` applies the chosen rows as one plan, so `undo`
  reverses them together.
- **Pause.** `pause` and `resume` write a flag in the `folders` table. The
  daemon reads it before each run and polls it every 5 seconds to restart
  folders that it skipped.
- **File lock.** In serve, one mutex covers every change to files: the apply
  step of a daemon run, and the API's approve, apply and undo. Planning,
  with its LLM calls, runs outside the lock.
- **Config reload.** serve watches the config's folder, because editors save
  by renaming a new file over the old one. When the content hash changes, it
  parses and validates the file, builds the folders, stops the old daemon and
  starts a new one. An invalid file leaves the old daemon running and sends a
  `config` event with the error.

### API and web UI

`serve` runs the daemon and the HTTP API in one process.

- **Token.** `serve` creates a random token in `token` next to the state
  database (mode 0600). `filepigeon open` opens the UI with the token in the
  URL fragment, which the browser does not send to the server. The page
  trades it for an `HttpOnly`, `SameSite=Strict` cookie, then removes it
  from the address bar. Scripts can send it as a bearer token instead.
- **Other local pages.** `SameSite` does not separate ports, so a page on
  another local port could send the cookie. The API refuses a cookie request
  that is not a GET unless `Origin` is the API's own origin.
- **DNS rebinding.** On a loopback address, the server refuses requests whose
  `Host` is not a loopback name with the right port.
- **Live updates.** `/api/events` is a server-sent event stream. The daemon
  publishes after each run, and the API after each change. The UI reloads
  the current view on each event and every 30 seconds, which also picks up
  changes that the CLI made.
- **Edit before approve.** The UI can change the file name of an item's last
  action. It cannot change the folder, so a name from the browser cannot
  move a file somewhere else.
- **Config editing.** `PUT /api/config` saves the text exactly as sent, so
  comments and layout stay. Every save carries the version (a hash of the
  file) that the editor read; a different version on disk gives 409. The
  server validates before it writes, keeps the old file as `config.yaml.bak`,
  writes through a temporary file and a rename, and reloads. Structured edits
  (`/api/config/set` for one value, `/api/config/providers` to add a
  provider) change the bytes at the position that the YAML parser reports. A
  round trip through `yaml.Node` would remove blank lines and comment
  alignment. Layouts that such an edit cannot change safely, such as flow
  mappings, get an error that points to the editor.
- **Trust.** The token gives full control of the user's files: `/api/apply`
  runs any plan, and the config chooses which folders run. The token has the
  same trust as the user's shell.

- **macOS:** the daemon runs inside the signed `.app` bundle as a login item
  (`SMAppService`). macOS privacy consent (TCC) for Documents, Downloads and
  Desktop is tied to the app identity. A bare binary under launchd gets
  unreliable prompts.
- **Linux:** the same binary runs as a systemd user service. The desktop app
  connects to it.

## Known gaps

- `fsnotify` uses kqueue on macOS: one file descriptor per watched file.
  Watches stay shallow (the configured folder only) and the reconcile scan
  covers the rest.
- A copy across volumes does not keep extended attributes, so the download
  source and Finder tags are lost. Folders and bundles across volumes are
  refused.
- Office formats other than DOCX, XLSX and PPTX, and HEIC images, have no
  extractor. Such files are classified from metadata only.
- PDF text needs `pdftotext` from poppler on the PATH when the process
  starts. Without it, PDFs are classified from metadata only;
  `config check` and `explain` say so. Scanned PDFs have no text layer
  and need OCR or a vision model.
- Copy mode treats two files as the same when size, first MiB and last MiB
  match. Two large files that differ only in the middle count as one.
- `watch` refuses to start while serve runs, but serve does not see a
  running `watch`, and two `watch` processes do not see each other. Without
  serve, CLI changes do not lock against a `watch` run.
- `watch` reads the config once. Restart it after a change.
- Undo of an approved rename in an `auto` folder does not queue it again,
  because the file is in a subfolder that the scan does not visit.
