# filepigeon architecture

filepigeon organizes files with deterministic rules first and an LLM second.
It runs as a CLI, a background server with a web UI, and a desktop app. All
three share one Go core and one binary.

## Decisions

| Area | Choice | Reason |
|---|---|---|
| Language | Go | Single static binary, easy cross-compilation, good fit for daemons. |
| CLI | `spf13/cobra` | Subcommands, help, and shell completion. |
| Web UI | Preact and TypeScript in `web/src`, bundled by esbuild into `web/dist`, embedded with `go:embed`. CSS modules and custom properties for styles. | Preact updates only what changed, so a live refresh keeps focus, edits and open sections, and it escapes text. Preact is the only runtime dependency, vendored with its types. esbuild runs from Go, so a build needs no Node. |
| Desktop | Wails v3 (tray + window) | Uses the system webview and renders the same SPA. |
| File watching | `fsnotify` + periodic reconcile scan | Watchers drop events. The scan is the source of truth. |
| LLM | One OpenAI-compatible client with JSON-schema output | Ollama, LM Studio, llama.cpp, vLLM and OpenRouter all accept it. Apple's on-device model comes through `filepigeon-fm`, a Swift helper that serves the same API, so the Go code needs no cgo and no second client. |
| Config | One YAML file, `~/.config/filepigeon/config.yaml` | Readable by hand and in git. A YAML node API lets the web UI edit it and keep comments. |
| State | SQLite (`modernc.org/sqlite`) from M1 | LLM cache, stored plans, journal. Pure Go, so no cgo. |
| cgo | Not in the CLI or server | Keeps `CGO_ENABLED=0` cross-builds. Only the desktop build needs cgo. |

## Layout

```
cmd/filepigeon/     the binary: plan, apply, undo, watch, serve, review, pause, status, suggest, recipe, app
internal/core/      file signals, rules, templates, planner, apply/undo, safe moves
internal/config/    YAML config, rule compiler, built-in rules, places
internal/recipe/    recipe files, copy into a config, fixtures, index and download
internal/extract/   text extraction per file type (plain text, PDF, OOXML)
internal/llm/       model over an OpenAI-compatible API, answer cache
internal/suggest/   folder survey and model-written config drafts
internal/state/     SQLite: journal, LLM cache, review queue, folder state
internal/trash/     macOS /usr/bin/trash (keeps Put Back), freedesktop trash
internal/daemon/    folder watcher, run queue and schedules
internal/server/    HTTP API, token auth, event stream
web/src/            the web UI source: TSX views, CSS modules, tokens.css
web/vendor/preact/  Preact runtime and types, copied from the npm package
web/dist/           the bundle that the binary embeds, committed
desktop/            app bundle: Info.plist, icons, build script
desktop/fm/         filepigeon-fm: Swift helper that serves Apple's on-device model
recipes/            the built-in recipes, one folder each, embedded in the binary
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
   planner picks a free name (`name (2).ext`) before that. A file that has
   a free name already keeps it, so a second run plans nothing.
3. **Every apply is journaled.** Each action is recorded in SQLite right after
   it succeeds. `undo` reverses the last plan that is not undone yet, or the
   plan that `undo <plan-id>` names, one action at a time, so an interrupted
   undo can run again. When one file cannot go back, undo continues with
   the other files, but not with the earlier steps of that file.
4. **Rules come first.** Small local models are inconsistent. Extension and
   metadata rules decide what they can. The LLM only gets the rest, and it
   must answer from a fixed category list. A rule can also match on the
   LLM's category (`match: { category: Finance }`). The planner asks the
   model only when a category rule's other conditions match, and asks for
   the category and every field the remaining rules can use in one call.
5. **Tags do not move files.** A tag action has `To` equal to `From`, so it
   chains with the moves before and after it, and a queue item, a rename in
   review and undo treat it like any other step. The journal keeps the tags
   that the action added, not the tags that it asked for, so undo leaves
   tags that the file had before.
6. **File signals come from the system.** "Added" is Finder's Date Added on
   macOS (`ATTR_CMN_ADDEDTIME`), which changes when a file moves, and the
   birth time on Linux. A screenshot is an image with the macOS screen
   capture flag, a screenshot name, or the screenshot comment that macOS
   writes into PNG files, which survives a rename. The date taken of a
   photo or video comes from `github.com/mariusc23/pho/extract`, and the
   planner reads it only for templates that use `{taken}`, because it opens
   the file.

## Processes

Only one process may own the watchers. `serve` and `watch` are the same
daemon: `watch` runs chosen folders in the foreground and serves the API on a
random loopback port, `serve` runs every folder on a fixed address.

- **One daemon.** A daemon holds an exclusive `flock` on `daemon.lock` next
  to the state database. A second `serve` or `watch` fails at once. The
  kernel drops the lock when the process ends, so a crash leaves no stale
  lock.
- **CLI routing.** The daemon writes its address and PID to `daemon.json`
  and removes the file when it stops. CLI commands that change files or
  state (`review approve` and `reject`, `pause`, `resume`, `run`, `undo`,
  `apply`, `plan --apply`) read that file, check `/api/health` with a
  one-second timeout, and send the change with the bearer token. With no
  daemon, they work in their own process; a local `run` takes the daemon
  lock. A daemon that holds the lock but does not answer is an error, so
  that a local change cannot race with its runs. `--no-daemon` skips the
  daemon. Reads (`review`, `status`, `plan`) use the state database
  directly.

The CLI and the daemon share the SQLite state:

- **One run at a time.** Watchers and schedules only add a folder to the run
  queue. One worker runs the folders one by one, so LLM calls and file
  changes never overlap. A folder with `schedule` runs only on its schedule;
  other folders are watched.
- **Review queue.** A run applies what may run without review (`auto`
  folders, except held renames) and syncs the rest into the `queue` table:
  one row for each file, keyed by its path. A new scan updates the row
  instead of adding one. When the actions do something else (a new reason
  alone does not count), the row gets a new ID, so an approval of the old
  actions fails instead of applying the new ones. A
  row goes away when its file goes away or no longer gets an action. A
  rejected file stays out until its size or mtime changes.
- **Planning errors.** An error about one file, such as a bad model answer,
  a 400, 413 or 422, or no answer in time from a server that took the
  request, skips that file and goes into the plan's `problems` and the folder's last
  error. The other files still get planned. An error that every file would
  get (the model server is down, or answers 401, 404, 429 or 5xx) stops the
  plan. `review approve` applies the chosen rows as one plan, so `undo`
  reverses them together.
- **Organize.** `filepigeon organize <file...>` and `POST /api/organize`
  plan only the given files. A file gets the rules and mode of the configured
  folder whose path or destination holds it, the closest one first. A file
  outside every configured folder gets the built-in rules of an unconfigured
  folder and goes to review, also when `watch --apply` runs. In the daemon
  the request runs on the worker (`daemon.Do`), between folder runs; during a
  config reload it waits up to 10 seconds for the new daemon. It ignores pause, because the user asked
  for it, and it reopens files that the user rejected before. Without a
  daemon, the CLI takes the daemon lock and does the work itself.
- **Pause.** `pause` and `resume` write a flag in the `folders` table. The
  daemon reads it before each run and polls it every 5 seconds to restart
  folders that it skipped.
- **File lock.** In serve, one mutex covers every change to files: the apply
  step of a daemon run, and the API's approve, apply and undo. Planning,
  with its LLM calls, runs outside the lock.
- **Config reload.** The daemon watches the config's folder, because editors save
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
  from the address bar. Scripts can send it as a bearer token instead. The
  cookie value is an HMAC of the token, not the token, and the API does not
  accept it as a bearer token.
- **Request key.** The browser sends the cookie to every server on the host,
  whatever the port, and a server that gets it can send any `Origin`. So the
  session answer also has a key, a second HMAC of the token, which the page
  keeps in `localStorage`. Other ports cannot read that storage. Each API
  request needs the cookie and the key in `X-Filepigeon-Key`. Only
  `GET /api/events` needs just the cookie, because `EventSource` cannot send
  a header, and the stream changes nothing. Thus a cookie that leaks to
  another local server gives no access to the API.
- **Other local pages.** `SameSite` does not separate ports, so a page on
  another local port could send the cookie. The API refuses a cookie request
  that is not a GET unless `Origin` is the API's own origin.
- **Web access.** `web.access` (or `serve --web-access`, which wins) limits
  what the cookie session may change: `full`, `review` or `read`. `review`
  allows only approve, reject, undo of one plan, run, pause and resume.
  `read` allows only GET and `/api/preview`, and a `read` preview cannot ask
  the model, which can cost money. Below `full`, a preview uses the saved
  config and ignores the YAML in the request, because a config can name any
  folder and send its files to any model server. The bearer token
  is not limited, so the CLI keeps working. The limit is in the API, so a
  browser cannot get around it by calling the API directly, and it cannot
  raise its own level, because `review` and `read` block config writes.
  `/api/status` reports the level, and the UI hides what it cannot do.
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
- **Preview.** `/api/preview` parses and validates the editor's text, plans
  one folder with it, and returns the plan without applying it. Without the
  model, rules that need a category do not match; with it, answers come
  from the LLM cache when they can.
- **Config reference.** The source of truth for the config docs is
  `internal/config/reference.go`. `Reference()` walks the `yaml` tags of the
  types that `Parse` loads, and takes each description from the `docs`
  table. Enum values come from the same constants and tables that
  validation uses (`ModeReview`, `AccessLevels`, `typeAliases`,
  `BuiltinRuleNames`). Placeholders come from `core.BuiltinFields` and
  `llm.FieldHints`. `TestEveryConfigKeyHasADescription` fails when a key has
  no description, and `TestEveryDescriptionNamesAConfigKey` fails when a
  description names a key that the parser does not have.
  `GET /api/config/reference` serves the tree. The Config screen shows it
  next to the editor and uses it for completion: `web/src/yamlpath.ts` finds
  the YAML path at the cursor from indentation and flow brackets, and
  `web/src/complete.ts` offers keys, enum values, and the rule, provider and
  category names that the text defines. It reads the text, not the parsed
  config, so completion works while the text is invalid.
- **Config drafts.** `/api/suggest` and `filepigeon suggest` are described
  in [Config drafts](#config-drafts). The endpoint needs full web access,
  because it reads folders, sends them to a model, and takes the config
  text from the request.
- **Trust.** The token gives full control of the user's files: `/api/apply`
  runs any plan, and the config chooses which folders run. The token has the
  same trust as the user's shell.

- **macOS:** the daemon runs inside the signed `.app` bundle as a login item
  (`SMAppService`). macOS privacy consent (TCC) for Documents, Downloads and
  Desktop is tied to the app identity. A bare binary under launchd gets
  unreliable prompts.
- **Linux:** the same binary runs as a systemd user service. The desktop app
  connects to it.

### Config drafts

`filepigeon suggest <folder>`, `suggest --prompt "…"` and `POST /api/suggest`
ask the model for a change to the config. They never save the config and
never move a file.

1. **Survey.** `suggest.SurveyFolder` reads the files directly in the folder
   (`core.Scan`), and the folders directly in it. It counts files by
   extension, year and download site, takes up to 40 names (the newest of
   each extension in turn), and up to 6 excerpts of 300 characters through
   `internal/extract`. It tries at most 12 files for excerpts, because a
   folder of scanned PDFs gives no text and each try can run `pdftotext`.
   With `--metadata-only`, or when the folder or a configured folder that
   holds it has `metadata_only`, the survey has no excerpts. The folder is
   compared on the disk, so a name in other case still matches on macOS.
2. **Prompt.** The model gets the current config text, the categories in
   effect, the provider names, the survey and the user's request. Names,
   excerpts and the config are inside tags that the system prompt marks as
   data. `<` and `>` in names and excerpts become `‹` and `›`, so a file
   cannot close its tag. Because file text can still try to steer the
   model, a draft for a folder may change only that folder, and it replaces
   no rule: a rule with a taken name gets a free name. The answer is JSON with a strict schema that maps onto the config
   types: categories, rules (match and action) and folder entries.
3. **Check.** Each rule must compile. `config.Merge` writes the draft into the
   config text with byte edits at the positions that the YAML parser
   reports, as the structured edits do, so comments and blank lines stay.
   New rules, folders and categories go after the last entry of their
   section; a new folder is in review mode. Then the real parser and
   `Validate` check the whole config. Only problems that the config did not
   have before count, so a folder that is missing on this computer does not
   reject every draft.
4. **Retry.** An answer that is not JSON, does not match the schema, or
   fails the check goes back to the model once, with the error. A second
   failure returns `suggest.ErrInvalid` with the error (HTTP 422). A model
   that is down stops at once (HTTP 502).
5. **Preview.** Each folder in the draft is planned with the merged config
   and without the model, as `/api/preview` does. Rules on a category match
   nothing in this preview.

- **Names.** With only a folder, a draft rule that has the name of a
  different rule gets a free name (`invoices-2`), and the folder entry
  follows it. With `--prompt`, the draft replaces the rule, because the user
  asked for a change. A draft rule that equals the rule in the config is
  dropped. A rule cannot take the name of a built-in rule.
- **Categories.** Without a `categories` key, the default categories apply.
  A draft that adds a category writes the defaults too, with the
  descriptions of the starter config, so that they stay in effect.
- **Provider.** The answer comes from `--provider`, `--model`, the folder's
  provider, the first provider that a folder uses, or the first by name. A
  new folder that has a category rule or a rename template gets that
  provider.
- **Output.** The CLI writes the draft alone to stdout (`--full` writes the
  whole config, `--json` everything) and the summary and preview to stderr.
  The web UI (the Folders page, and each folder's page) sends the editor's
  text, so a draft starts from unsaved changes. "Put in the config editor"
  replaces the editor's text with the merged config, if that text did not
  change in the meantime; the user saves it as usual.
- **Examples.** The prompt shows the rules of the built-in recipes as
  examples, and tells the model to use places in paths.
- **Model.** The draft goes through the `suggest.Chat` interface, so any
  provider that answers JSON with a schema can write it. The CLI and the
  daemon use the OpenAI-compatible client, with a 5-minute timeout.

### Places and platforms

One config works on each computer of the user:

- **Places.** A folder `path`, `dest`, or the start of a `move` folder can be
  a place: `{home}`, `{desktop}`, `{documents}`, `{downloads}`, `{music}`,
  `{pictures}`, `{videos}`, `{screenshots}`, `{volumes}`
  (`internal/config/places*.go`). macOS uses the folders in the home folder,
  `Movies` for videos, the `com.apple.screencapture` location for
  screenshots, and `/Volumes`. Linux reads `user-dirs.dirs`, so localized
  folders work, and uses `/run/media/$USER` or `/media/$USER`, whichever
  exists. That folder can appear at the first mount, so `{volumes}` is not
  cached. Windows asks
  for the Known Folders and has no `{volumes}`. `config.ExpandPath` replaces
  `~` and a leading place; every path from the config and the command line
  goes through it.
- **YAML.** A plain value that starts with `{` is a flow mapping in YAML.
  `Parse` turns `path: {downloads}` back into the place, and a syntax error
  near `{downloads}/Invoices` gets a hint to quote the value.
- **Fields and places.** In a `move` template, only a leading name that is a
  place is a place: `{category}/Archive` stays a template field.
- **os.** `os: [darwin, linux, windows]` (or `macos`) on a rule makes it match
  only there, and its `move` may use a place that this system does not have,
  such as `{volumes}` on Windows. On a folder, `Parse` leaves the folder out
  on other systems, so a config can list `/Volumes/CARD` for the Mac only.
  `Folder.Index` keeps the position in the file, which edits of the text
  use, because the list without those folders has other positions.
- **Installers.** `type: installer` matches by MIME type and by extension,
  because a disk image has its mark at the end and an AppImage is a plain
  ELF program. The built-in `extensions` rule uses the same list.

### Recipes

A recipe (`recipes/<name>/recipe.yaml`) has a name, a description, a
version, optional platforms and parameters, the categories and rules it
needs, and the folder that uses the rules. `test.yaml` next to it lists
fixture files and what must happen to each.

- **Copy in.** `recipe.Add` substitutes the parameters (`${dest}`) into the
  string values, then builds a `config.Draft` and writes it with
  `config.Merge`. A comment above each rule names the recipe and its
  version, and for a downloaded recipe the URL and the start of its SHA-256.
  The config never refers to a recipe, so config load never uses the network
  and a change to a recipe never changes what runs. The merged config must
  pass `Validate`.
- **Folder rules.** The draft folder has `AddRules`: the recipe's rules join
  the folder's list before the first built-in rule (`extensions` matches by
  type alone, and the first match decides). A rule with the name of a
  different rule gets a free name; an equal rule is dropped, also when it has
  a free name from an earlier add, so adding a recipe twice changes nothing.
  The new names go into a block list as new items, so the list keeps its
  comments. A new folder starts in review mode. A folder that the config has
  keeps its `dest`, because its other rules use it; the recipe's relative
  moves then start with the recipe's `dest`.
- **Model.** A recipe needs the model when a rule matches on a category or a
  template uses a model field. Then the folder gets `--provider`, or the only
  provider of the config, or `Add` fails with the choices.
- **Fixtures.** `recipe.Run` adds the recipe to an empty config with a
  temporary folder and plans each fixture file with `core.Planner.Decide`,
  without reading it. The fixture gives the type, dates (absolute, or an age
  such as `40d`, because age conditions use the current time), the screenshot
  flag, the date taken and the model's answer. `go test ./internal/recipe`
  runs the fixtures of every built-in recipe, and `filepigeon recipe test
  <dir>` runs any recipe folder.
- **Repository.** `filepigeon recipe index <dir>` writes `index.json`: name,
  description, version, platforms, path and SHA-256 of each recipe. `--from
  <index URL>` downloads the index, then the file (1 MB at most), and
  rejects a file whose checksum differs. The index must come over HTTPS
  (plain HTTP only on loopback), redirects must stay on the same host and
  scheme, the path in the index must stay inside the index's folder, and
  the file must be the recipe that the index names. `--from <dir>` reads a
  folder.
- **Web UI.** `GET /api/recipes` lists the built-in recipes with the folder on
  this computer. `POST /api/recipes/add` returns the editor's text with the
  recipe in it and saves nothing; it needs full web access, as config writes
  do. The Config screen lists the recipes below the editor, and "Put in the
  editor" replaces the text if it did not change in the meantime.
- **Starter config.** `config init` writes places and points to the recipes.

### Desktop app

`filepigeon app` puts filepigeon in the menu bar. The code is in
`cmd/filepigeon/desktop.go` behind the `desktop` build tag, so the CLI and
server builds have no Wails and no cgo. `mise run app:build` builds
`dist/filepigeon.app` with the tag. The binary in the bundle is the full CLI.
When Finder starts it without arguments, it runs `app`.

- **One instance.** Wails stops a second launch and shows the window of the
  first one. The daemon starts only after that check.
- **Daemon.** The app runs the same daemon as `serve`, on `127.0.0.1:7777`,
  or on a free loopback port when 7777 is in use. When a `serve` or `watch`
  already holds the lock for the same state database, the app uses that
  daemon. When that daemon stops, the app starts its own. After a failure
  that is not the lock, such as an invalid config, it tries again after 10
  seconds. Quit waits up to 5 seconds for the daemon to stop.
- **Through the API.** The menu reads `/api/status` and follows
  `/api/events` with the bearer token, also for its own daemon, so both
  cases use one path. The label next to the icon is `queued` from
  `/api/status`, the number of files that wait for review, and is empty when
  nothing waits.
- **Window.** "Open filepigeon" loads the web UI from the daemon at
  `#token=…&to=<route>`. The page exchanges the token for the session cookie
  and removes it from the URL, as with `filepigeon open`. Close hides the
  window. While the window is open, the app shows in the Dock and in
  Cmd-Tab.
- **Notifications.** A `run` event with applied files sends "Organized N
  files" with an Undo action, which undoes that plan. macOS asks for
  permission only once for each bundle ID: if that prompt goes away without
  an answer, later requests fail without a prompt. While notifications are
  off, the menu shows "Allow notifications…", which opens the app's page in
  System Settings.
- **Drop and Service.** Files dropped on the menu bar icon, and the Finder
  service "Organize with filepigeon" (Services menu or right-click), go to
  `/api/organize`. Wails has no drop support for the tray, so
  `desktop_darwin.m` gives the status button a runtime subclass that takes
  file URLs. `Info.plist` declares the service and the app answers it while
  it runs. When files go to review, the window opens on Review.
- **Signature.** `app:build` signs ad hoc, or with the identity in
  `FILEPIGEON_SIGN`.
- **Login item.** "Open at login" uses `SMAppService` through Wails.
- **Log.** The app writes its log to `app.log` next to the state database,
  because an app that Finder starts has no terminal.

Each ad hoc build has a new signature, so macOS can ask again for access to
protected folders such as Desktop and Documents after a rebuild.

### Apple Intelligence helper

`filepigeon-fm` (`desktop/fm/`) serves Apple's on-device model
(`SystemLanguageModel`) as an OpenAI-compatible API on `127.0.0.1:11535`:
`GET /v1/models` lists `apple-on-device`, and `POST /v1/chat/completions`
answers. To the Go code it is one more local server, like LM Studio. It is
Swift with no dependencies, built with `swiftc` by `mise run fm:build`
(alone, into `dist/`) and by `app:build` (into `Contents/MacOS/`). It needs
Apple silicon and macOS 26.4 or later.

- **Structured output.** The helper converts the request's JSON schema into
  a `DynamicGenerationSchema`, so guided generation makes the answer match
  it. It supports objects, strings with `enum`, numbers, integers, booleans,
  arrays, `anyOf` and `oneOf` (a `null` branch makes the value nullable),
  `null` types and local `$ref` to any of these. A string `pattern` is
  converted, but Foundation Models refuses it with "An unsupported generation
  guide was used", so `llm.Model` does not send one. JSON
  objects lose the order of their keys, so the properties are generated in
  the order of `required`. `temperature: 0` uses greedy sampling.
- **Context window.** Before it asks the model, the helper counts tokens with
  `tokenCount(for:)` for the instructions, the schema and the prompt, and
  keeps 512 tokens (or `max_tokens`) free for the answer. When the request
  does not fit `contextSize` (8192 tokens on macOS 27), it cuts the text in
  the last `<content>` element, where `llm.Model` puts the file text. If the
  request still does not fit, it answers 413.
- **Errors.** The helper answers with OpenAI-style error bodies, and
  `llm.Client` shows their `message`. The status codes put each error on the
  existing path:

  | Model state or error | Status | In the plan |
  |---|---|---|
  | `deviceNotEligible`, `appleIntelligenceNotEnabled`, `modelNotReady` | 503 | the plan stops with `ErrModelUnavailable` and the message |
  | `rateLimited`, `concurrentRequests` | 429 with `Retry-After` | the plan stops; the next change or rescan runs the folder again |
  | `guardrailViolation`, `refusal`, unsupported language, context too large | 400 or 413 | a problem for that file; the plan goes on |
  | `timeout` | 504 | the plan stops |

  The HTTP layer adds its own: 400 for a malformed request, 403 for a request
  with an `Origin` header or a `Host` that is not the helper's loopback
  address (a web page cannot start inference), 408 when the request does not
  arrive in 30 seconds, 415 for a POST that is not JSON, and 429 above 16
  open connections. When the client closes the connection, the model run
  stops.

  `/v1/models` also answers 503 while the model is not available, so
  `config init` does not offer it and `config check` reports the status.
- **Life cycle.** The app starts the helper from its bundle before its own
  daemon, waits up to 5 seconds until the port takes connections, and stops
  it after the daemon stops. The helper gets a pipe as standard input and
  stops at the end of it (`--exit-with-stdin`), so it also stops when the app
  is killed. When the port already answers, for example a helper that you
  started by hand, the app starts none. The app does not start the helper
  when it uses the daemon of a `serve` or `watch`; run
  `Contents/MacOS/filepigeon-fm` by hand for that case.
- **Limits.** No streaming. Text content only; image parts get 400. A
  conversation with more than one non-system message is sent as one prompt
  with role labels. A helper that stops while the daemon runs starts again
  only with the next daemon.

## Web UI build

- **Build.** `go generate ./web` (or `mise run ui:build`) runs `web/build`,
  which calls the esbuild Go API. esbuild is a module dependency of that
  command only, not of the filepigeon binary.
- **Committed output.** `web/dist` is in git, so `go build` and
  `go install` work from a clean checkout. `TestDistMatchesSource` builds in
  memory and fails if `web/dist` is out of date.
- **Types.** `mise run ui:check` runs TypeScript (`tsc -p web`). The build
  does not need it. Node and TypeScript come from `mise.toml`.
- **Styles.** `tokens.css` holds the palette, type and sizes as custom
  properties, with a dark set for `prefers-color-scheme: dark`. The colors
  are Uplift's, as in minuteheap and sendcrate. `base.css` holds the global
  element styles and the shared classes (`frame`, `rows`, `empty`, `tag`). Each view has a CSS
  module. esbuild renames the classes of a module, and leaves custom
  properties as they are, so the tokens apply everywhere.
- **Fonts.** Roboto (body) and Bitter (headings) come from the
  `@fontsource/roboto` and `@fontsource/bitter` npm packages (OFL-1.1). The
  latin and latin-ext `woff2` files are in `web/vendor/fonts`, with their
  licenses. The build copies them into `web/dist/fonts` with a content hash,
  so the UI needs no network. To upgrade, download the packages, check the
  integrity hash, and copy the same files.
- **Development.** `mise run ui:dev` rebuilds on change. `serve --ui-dir
  web/dist` (a hidden flag) serves the files from disk, so a reload shows
  the new build without a new binary.
- **Upgrade Preact.** Download the package from the npm registry, check its
  integrity hash, and copy the same files into `web/vendor/preact`.

## Shell completion

`filepigeon completion zsh` (or `bash`, `fish`, `powershell`) prints the
script; in zsh, `source <(filepigeon completion zsh)`. The script calls the
binary for each completion, so the values come from the current state:

- Folder arguments and `--dest` complete directories only. `--config`
  completes YAML files, `--state` `.db` files, `apply` JSON files.
- `--model` lists the chat models at `--llm-url` (the default URL when the
  flag is not given), with the key from `$FILEPIGEON_LLM_API_KEY`. The
  request has a one-second timeout, because the shell waits for it.
- `--llm-url` offers the provider URLs from the config and the LM Studio,
  Ollama and `filepigeon-fm` defaults.
- `review approve` and `reject` complete queued item IDs with the file name,
  and `--folder` the folders that have queued items. A completion reads the
  state database only when it exists, so it never creates one.
- Other flags and commands without arguments complete nothing.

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
- On systems without `flock` (Windows), nothing stops two daemons.
- `github.com/mariusc23/pho` is a private module. A build needs git access
  to it and `GOPRIVATE`, which `mise.toml` sets, so that Go skips the public
  proxy and checksum database.
- Undo of an approved rename in an `auto` folder does not queue it again,
  because the file is in a subfolder that the scan does not visit.
