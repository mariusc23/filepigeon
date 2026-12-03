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
| cgo | Not in the CLI or server | Keeps `CGO_ENABLED=0` cross-builds. Only the desktop build needs cgo. |

## Layout

```
cmd/filepigeon/     the binary: plan, apply, undo, watch, serve
internal/core/      scan, classify, plan, apply, undo journal
internal/extract/   text extraction per file type (pluggable)
internal/llm/       LLM classifier over an OpenAI-compatible API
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
3. **Every apply is journaled.** `undo` reverses the last plan that is not
   undone yet. The journal is append-only JSONL. Move it to SQLite
   (`modernc.org/sqlite`, pure Go) when the server needs queries over history.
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
- PDF, Office and HEIC extraction need a backend. Options: shell out to
  `pdftotext`, MuPDF through `go-fitz` (cgo, AGPL), or send rendered pages to
  a vision model.
- Moves across volumes fail (`EXDEV`). A copy-then-remove fallback is needed.
- Apply checks the target and then renames. A file that appears between the
  two steps gets overwritten. Use `renameat2(RENAME_NOREPLACE)` on Linux and
  `renamex_np(RENAME_EXCL)` on macOS to close that gap.
- The HTTP API has no authentication. `serve` listens on loopback by default.
- No config file yet. Watched folders, rules and schedules come from flags.
