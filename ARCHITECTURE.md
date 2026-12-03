# filepigeon architecture

filepigeon organizes files with deterministic rules first and an LLM second.
It runs as a CLI, a background server with a web UI, and a desktop app. All
three share one Go core and one binary.

## Decisions

| Area | Choice | Reason |
|---|---|---|
| Language | Go | Single static binary, easy cross-compilation, good fit for daemons. |
| CLI | `spf13/cobra` | Subcommands, help, and shell completion. |
| Web UI | SPA built into `web/dist`, embedded with `go:embed` | `filepigeon serve` ships the UI with no extra files. |
| Desktop | Wails v3 (tray + window) | Uses the system webview and renders the same SPA. |
| File watching | `fsnotify` + periodic reconcile scan | Watchers drop events. The scan is the source of truth. |
| LLM | One OpenAI-compatible client with JSON-schema output | Ollama, LM Studio, llama.cpp, vLLM and OpenRouter all accept it. Native SDKs come later if a provider needs them. |
| Config | One YAML file, `~/.config/filepigeon/config.yaml` | Readable by hand and in git. A YAML node API lets the web UI edit it and keep comments. |
| State | SQLite (`modernc.org/sqlite`) from M1 | LLM cache, stored plans, journal. Pure Go, so no cgo. |
| cgo | Not in the CLI or server | Keeps `CGO_ENABLED=0` cross-builds. Only the desktop build needs cgo. |

## Layout

```
cmd/filepigeon/     the binary: plan, apply, undo, watch, serve
internal/core/      file signals, rules, templates, planner, apply/undo, safe moves
internal/config/    YAML config, rule compiler, built-in rules
internal/extract/   text extraction per file type (plain text, PDF, OOXML)
internal/llm/       model over an OpenAI-compatible API, answer cache
internal/state/     SQLite: journal and LLM cache
internal/trash/     macOS /usr/bin/trash (keeps Put Back), freedesktop trash
internal/daemon/    HTTP server, folder watcher
web/                SPA source and embedded build output (web/dist)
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
   must answer from a fixed category list.

## Processes

Only one process may own the watchers. The CLI talks to a running daemon over
its local API and falls back to in-process work for one-off commands.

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
- The HTTP API has no authentication. `serve` listens on loopback by default.
- Schedules in the config are parsed but not run until the M2 daemon.
