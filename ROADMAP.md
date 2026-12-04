# filepigeon roadmap

filepigeon is a personal tool for now. Build for one user and one config. Skip
onboarding, notarization, presets for other people, and packaging until the
tool is in daily use.

## Decisions

| Topic | Decision |
|---|---|
| Audience | Personal. AGPL and cgo dependencies are acceptable when they save time. |
| Autonomy | Each folder has a mode: `review` or `auto`. New folders start in `review`. Every apply goes to the journal and can be undone. |
| Config | One YAML file at `~/.config/filepigeon/config.yaml`. The CLI, daemon and web UI read it. The web UI writes it without removing comments. |
| LLM | Local by default (LM Studio, Ollama, or Apple Intelligence through the app's `filepigeon-fm` helper). Cloud is opt-in per folder. A folder can send only metadata to the model, never the content. |
| Delete | filepigeon never deletes. The strongest action is "move to trash". |
| Trash | Keep Finder's "Put Back" on macOS: run `/usr/bin/trash` (macOS 15+), which needs no cgo. Use the freedesktop trash spec on Linux. |
| Rename | Renames follow the folder mode only when `auto_rename: true` (CLI: `--auto-rename`). If it is off in an `auto` folder, the file moves with its current name and the rename goes to review. |
| Rules | The first matching rule decides. A rule owns its files: the folder `rename` applies only to files that no rule matched, or that the built-in `extensions` rule matched. `extensions` sorts only into configured categories. Bundles are never renamed. A rule must have at least one condition. |
| Copy mode | A folder with `copy: true` (CLI: `--copy`) copies files into `dest` and leaves the originals. Content that was copied before is skipped, by a hash of size plus the first and last MiB. Trash rules do nothing in copy mode. Undo moves the copies to the trash. `copy` and `recursive` need a `dest` outside the folder. |
| Indexes | The index file lives inside the folder it describes. With `recursive: true`, each subfolder gets its own index. |

## Priority jobs

1. **Downloads cleanup**: sort new downloads by rules, then by LLM.
2. **Rename documents**: `scan0042.pdf` becomes `2026-11-14 Comcast Invoice.pdf`.
3. **Folder indexes**: write a CSV, TXT or Markdown index of a folder, with an
   optional one-line LLM summary per file.
4. **Photos and screenshots**: sort by date taken or by month.
5. **Desktop archive and dedupe**: archive stale Desktop files; find duplicates.

## Config sketch

`filepigeon config init` writes a commented starter config; `config init --print`
shows it without writing. The `indexes` key arrives in M4.

```yaml
providers:
  local:
    url: http://localhost:1234/v1        # LM Studio
    model: qwen3-8b
  cloud:
    url: https://openrouter.ai/api/v1
    model: anthropic/claude-sonnet
    api_key_env: OPENROUTER_API_KEY

categories:
  Finance: receipts, invoices, bank and card statements, tax forms
  Work: contracts, specs, slide decks
  Manuals: product manuals and warranty documents

folders:
  - path: ~/Downloads
    mode: review
    dest: ~/Documents/Sorted
    provider: local
    rules: [installers, screenshots]
    rename: "{date} {vendor} {doc_type}"
    auto_rename: false
  - path: ~/Desktop
    mode: auto
    schedule: "0 3 * * *"
    rules: [stale-desktop]

rules:
  installers:
    match: { ext: [dmg, pkg], age: ">7d" }
    action: trash
  screenshots:
    match: { name: "Screenshot *", type: image }
    action: { move: "~/Pictures/Screenshots/{created:yyyy-mm}" }
  stale-desktop:
    match: { added: ">14d" }
    action: { move: "~/Desktop Archive/{now:yyyy-mm}" }

indexes:
  - path: ~/Documents/Sorted/Finance
    file: _index.csv
    columns: [name, size, modified, category, summary]
    recursive: true
```

## M1: CLI for daily use (Downloads and documents)

Goal: you run `filepigeon plan ~/Downloads` every day and trust the output.

- [x] Config loader, `config check`, and `--config` flag. Flags override config.
- [x] `config init`: starter config that uses a running LM Studio, Ollama or
      `filepigeon-fm`.
- [x] Copy mode (`copy`, `--copy`) and recursive scans (`recursive`, `--recursive`),
      for example from a camera card into a photo library.
- [x] Rules engine. Match on extension, content type, name glob, size, age,
      date added, download source, and the LLM's category. Actions: move,
      rename, trash.
- [x] Categories with descriptions from config, sent to the LLM.
- [x] Rename templates. The LLM extracts the fields (`date`, `vendor`,
      `doc_type`, `title`) as structured output. Rules fill fixed fields.
      `auto_rename` / `--auto-rename` lets renames apply without review.
- [x] Plan actions carry a review flag, so one plan can apply its moves and
      hold its renames for review.
- [x] File signals: detect the content type from bytes; read the download
      source (`kMDItemWhereFroms` on macOS, `user.xdg.origin.url` on Linux).
- [x] PDF text with `pdftotext` (install with `brew install poppler`; without
      it, PDFs are classified from metadata only, and `config check` and
      `explain` say so). DOCX, XLSX and PPTX text in pure Go.
- [x] SQLite state (`modernc.org/sqlite`): LLM answer cache keyed by content
      hash, model and prompt version. Move the journal into it.
- [x] Safety:
  - treat bundles (`.app`, `.photoslibrary`, `.pages`) as single files;
  - skip files changed within `settle`; the watcher checks again when they settle;
  - move files across volumes with copy, verify, remove (folders and bundles
    across volumes are refused);
  - never overwrite: `renamex_np(RENAME_EXCL)` on macOS, `renameat2(RENAME_NOREPLACE)` on Linux;
  - trash with Put Back: `/usr/bin/trash` on macOS (verified: Finder offers
    Put Back; requires macOS 15+). Linux: the freedesktop trash spec
    (`.trashinfo` keeps the original path).
    Undo of a trash action restores the file from the trash.
- [x] `filepigeon explain <file>`: show the rule or model that decided, and why.
- [x] `--json` output on `plan`.
- [x] Providers from config. Each folder picks a provider.

Verified on 2026-12-03 against LM Studio (`google/gemma-4-26b-a4b-qat`):
structured output, category choice and field extraction work.

## M2: daemon and review queue

Goal: filepigeon runs all the time and you review its plans in a browser.

- [x] `serve` runs every folder in the config: watchers, cron schedules
      (`schedule: "@daily"`, `"0 9 * * 1"`), one run queue, and
      `pause`/`resume`. `watch` does the same in the foreground for chosen
      folders. `status` shows each folder.
- [x] Review queue in SQLite, one item per file. `review` folders queue their
      actions; `auto` folders apply them and queue only held renames.
      `review`, `review approve`, `review reject` in the CLI.
- [x] HTTP API with a local token. Server-sent events for live updates.
      `filepigeon open` opens the UI signed in.
- [x] The CLI uses the daemon when it runs, and works alone when it does not.
      `run` runs folders once. `--no-daemon` forces local work.
- [x] serve reloads the config when the file changes. The web UI edits the
      config: a YAML editor that validates before it saves, the folder mode,
      and adding a detected model server as a provider.
- [x] Web UI:
  - review queue: approve, reject, or change the proposed name first;
  - folders: queue size, last run, run now, pause and resume;
  - activity feed;
  - history with undo for each plan;
  - models: provider status, and Ollama on `:11434` and LM Studio on
    `:1234` when they run.
- [x] Web access levels: `web.access` in the config or `serve --web-access`
      limits the browser to `review` (decide, undo, run and pause) or `read`.
      The CLI keeps full access.
- [x] One daemon per state database: `watch` and `serve` share the runtime,
      the API, config reload and a `flock` on `daemon.lock`.
- [x] Screenshot detection: the macOS screen capture flag, localized
      screenshot names, and the screenshot comment in PNG files.
      `match: { screenshot: true }`.
- [x] Photo dates: `{taken:yyyy-mm}` in templates, from pho's `extract`
      package (XMP sidecar, EXIF and QuickTime metadata, then the file name).
      A file without a date taken keeps its place.
- [x] Desktop archive: `added` rules use Finder's Date Added on macOS
      (`getattrlist`, `ATTR_CMN_ADDEDTIME`), so a file keeps no old date when
      it moves. The starter config has a commented Desktop example.
- [x] Finder tags (macOS) and `user.xdg.tags` (Linux) as an action:
      `tag: [Receipts]`, alone or with a move. Undo removes only the tags
      that the action added.
- [x] Rules preview: the config editor plans a folder with the unsaved text,
      with or without the model, and updates as you type.

## M3: desktop app (personal build)

Goal: you do not need a terminal to use filepigeon on the Mac.

- [x] Wails v3 menubar app: count of pending reviews, pause, open the web UI.
- [ ] Notifications ("Organized 12 files") with an Undo button. The code is
      done. macOS showed its one-time permission prompt while nobody was
      there, so the test needs notifications turned on in System Settings.
- [x] The daemon runs inside the `.app` as a login item, so macOS asks for
      folder access once, for one identity.
- [x] Drag files onto the menubar icon to organize them. Finder Quick Action
      (a macOS service, "Organize with filepigeon"), and `filepigeon organize`.
- [x] Ad-hoc signing is enough. No notarization or auto-update.
- [x] Apple Intelligence as a provider: `filepigeon-fm` serves the on-device
      model as an OpenAI-compatible API, and the app starts and stops it with
      its daemon. Verified on 2026-12-03 on macOS 27.2: `plan` with
      `provider: apple` chose categories and extracted dates, vendors and
      document types for text files, and cut long file text to fit 8192
      tokens.
- [ ] Check in the running app that the helper starts and stops with the
      daemon. The unit tests cover the launcher, but another app instance
      was running when the helper was added.
- [ ] Linux: tray icon and a systemd user unit.

## M4: smarter

- [ ] **Folder indexes:**
  - write CSV, TXT or Markdown inside the indexed folder, with configurable
    columns; with `recursive: true`, write one index per subfolder;
  - the `summary` column uses the LLM cache, so only changed files cost a call;
  - rewrite the index when the folder changes or on a schedule;
  - watchers and scans ignore filepigeon's own index files.
- [ ] Duplicates: group by size, then partial hash, then full hash. Trash or
      hard-link the copies.
- [ ] Vision model descriptions for photos. OCR for scanned PDFs. On macOS
      27, `filepigeon-fm` can send photos to the Apple model as a
      `Transcript.ImageAttachment` when the client sends `image_url` parts.
- [x] Config drafts: `filepigeon suggest <folder>` reads the folder (names,
      types, dates, subfolders, short excerpts) and asks the model for rules.
      `suggest --prompt "put invoices by year under Documents"` changes the
      config as described. The draft is checked with the config parser,
      previewed without the model, and never saved. The web UI shows it on
      the Folders pages and puts it into the config editor.
- [ ] Learn from corrections: after three similar manual fixes, suggest a rule.
- [ ] Learn the existing layout: show the model sample names from each
      destination folder.
- [ ] Search across index summaries ("find the lease PDF"), with embeddings.

## M5: recipes and cross-platform configs

Goal: you start from tested recipes instead of a blank config, and one config
works on the Mac and on Linux.

- [x] **Folder placeholders:** `{downloads}`, `{desktop}`, `{documents}`,
      `{pictures}`, `{screenshots}` and `{volumes}` in any path. macOS uses
      `~/…` and `/Volumes`. Linux reads XDG `user-dirs.dirs`, so localized
      folders work, and uses `/media/$USER` or `/run/media/$USER`. Design for
      Windows Known Folders, but test only macOS and Linux.
- [x] **Matchers for each OS:** `type: installer` and `screenshot: true` know
      the names and extensions of each platform (`.dmg`/`.pkg`;
      `.deb`/`.rpm`/`.AppImage`; GNOME and KDE screenshot names). An
      `os: [darwin, linux]` condition on a rule or folder covers the rest.
- [x] **Recipe format:** one YAML file with metadata (`name`, `description`,
      `platforms`, `version`, `author`), named rules, the categories they
      use, an optional folder suggestion, and parameters with defaults.
- [x] **Copy in, never link:** `filepigeon recipe add <name>` writes the rules
      into the config with a comment that names the recipe, its version and
      commit. Config load never uses the network, and a remote change never
      changes what runs. `recipe update` shows a diff to accept. A folder
      added from a recipe starts in `mode: review`.
- [x] **Starter set:** 8 recipes in `recipes/`, embedded in the binary. The
      Config screen lists them; `config init` writes places and points to
      `filepigeon recipe list`.
- [x] **Recipe tests:** each recipe has fixtures (file names and metadata)
      and the plan that they must give. `filepigeon recipe test <dir>` checks
      them.
- [ ] **Community repo:** one folder for each recipe, with a README and
      fixtures. CI runs `recipe test` on macOS and Linux and builds
      `index.json` with checksums. A pull request is the review. The client
      side is done: `recipe index`, and `recipe list|show|add --from <index
      URL>` check the checksum. The repository and its CI do not exist yet.
- [x] **Gallery:** the Config screen lists the built-in recipes for this
      platform and puts one into the editor, where the preview shows it before
      it saves. Community recipes join it when the repository exists.
- [x] **Model drafts:** the model that drafts a config from a folder gets
      recipes as examples.

## Not planned while the tool is personal

Onboarding flows, notarization, auto-update,
Homebrew tap, telemetry, multi-user auth.
