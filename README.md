# filepigeon

filepigeon keeps folders such as Downloads and Desktop in order. Rules that
you write decide first: by extension, type, name, download site, size, age or
screenshot flag. For the files that no rule decides, a language model can read
the file and give a category and fields such as the date and vendor of a
receipt. The model can run on your computer (LM Studio, Ollama, or Apple's
on-device model) or at any OpenAI-compatible provider.

It runs as a command-line tool, as a background server with a web UI, and as a
macOS menu bar app. All three are one binary.

- **Review first.** A new folder starts in review mode: filepigeon queues what
  it wants to do, and you approve or reject it. Switch a folder to auto when
  you trust its rules.
- **Undo.** Each applied plan goes into a journal. `filepigeon undo` reverses
  it.
- **Nothing is lost.** filepigeon never overwrites a file; a name that is in
  use gets a free one. Trash goes to the system trash, and on macOS Put Back
  works.
- **One config for each computer.** Paths such as `"{downloads}"` resolve to
  the right folder on macOS, Linux and Windows, and a rule or folder can be
  limited to some systems.

## Install

filepigeon builds from source. The toolchain comes from [mise](https://mise.jdx.dev):

```bash
mise install
```

```bash
go build -o bin/filepigeon ./cmd/filepigeon
```

The build needs access to the private module `github.com/mariusc23/pho`
(`mise.toml` sets `GOPRIVATE`). The CLI and the server need no cgo, so
`CGO_ENABLED=0` and cross-builds for Linux and Windows work.

On macOS, build the menu bar app into `dist/filepigeon.app`:

```bash
mise run app:build
```

Set `FILEPIGEON_SIGN` to a signing identity, or the app is signed ad hoc. The
bundle includes `filepigeon-fm`, the helper that serves Apple's on-device model
(macOS 26.4 or later on Apple silicon).

## Quick start

Write a starter config. `config init` looks for LM Studio, Ollama and
`filepigeon-fm`, uses the first chat model it finds, and adds Downloads in
review mode:

```bash
filepigeon config init
```

The config is at `~/.config/filepigeon/config.yaml`. Check it after an edit:

```bash
filepigeon config check
```

See what would happen, without changing anything:

```bash
filepigeon plan
```

Find out why a file gets an action:

```bash
filepigeon explain ~/Downloads/statement.pdf
```

Run the server. It watches each folder, runs folders on their schedule, and
serves the web UI on `127.0.0.1:7777`:

```bash
filepigeon serve
```

Open the web UI in the browser:

```bash
filepigeon open
```

Work through the review queue from the terminal:

```bash
filepigeon review
```

```bash
filepigeon review approve --all
```

Reverse the last plan:

```bash
filepigeon undo
```

Other commands: `watch` (like `serve`, without a fixed web address), `run`
(run folders once), `organize <file...>` (organize files now), `status`,
`pause` and `resume`. `filepigeon <command> --help` describes each.

## Config

One YAML file holds providers, categories, folders and rules. The Config
screen of the web UI edits it with autocomplete and keeps your comments.

```yaml
providers:
  local:
    url: http://localhost:1234/v1
    model: "qwen3-4b"

categories:
  Finance: receipts, invoices, bank and card statements, tax forms
  Documents: letters, notes, manuals and other text documents

folders:
  - path: "{downloads}"
    mode: review                      # or auto
    provider: local                   # without a provider, only rules run
    rename: "{date} {vendor} {doc_type}"
    rules: [installers, screenshots, bank, extensions]

rules:
  installers:
    match: { type: installer, age: ">30d" }
    action: trash
  screenshots:
    match: { screenshot: true }
    action: { move: "{pictures}/Screenshots/{created:yyyy-mm}" }
  bank:
    match: { source: chase.com, type: pdf }
    action: { move: "Finance/Bank/{created:yyyy}", rename: "{date} Chase {doc_type}" }
```

- **Rules** run in the order of the folder's `rules` list, and the first rule
  that matches decides. `extensions` is a built-in rule that sorts by
  extension into the categories you have.
- **Conditions:** `ext`, `type`, `name`, `source` (the download site), `size`,
  `age`, `added` (time in the folder), `screenshot`, `category` (the model's
  answer) and `os`. All conditions of a rule must match.
- **Actions:** `trash`, `move`, `rename`, `category` and `tag` (Finder tags
  on macOS, xattr tags on Linux).
- **Templates** use file fields (`name`, `ext`, `created`, `modified`,
  `taken`, `source`, `category`) and the fields that the model fills, such as
  `date` and `vendor`. Dates take a format: `{created:yyyy-mm}`. A file
  without a value for a field keeps its place or name, unless the field is
  optional: `Medical/{person?}/{date:yyyy?}` puts a file with no person in
  `Medical/2025`.
- **Places:** `{home}`, `{desktop}`, `{documents}`, `{downloads}`, `{music}`,
  `{pictures}`, `{videos}`, `{screenshots}` and `{volumes}`. Put quotes
  around a value that starts with a place, because YAML reads a bare
  `{downloads}` as a map.

The starter config from `config init` describes every option in comments, and
the Config screen shows the full reference.

## Recipes

A recipe is a tested set of rules for one job, such as filing installers or
sorting photos by the date taken. filepigeon has recipes built in:

```bash
filepigeon recipe list
```

```bash
filepigeon recipe add screenshots
```

`recipe add` copies the rules into your config, with a comment that names the
recipe and its version, and puts them before the built-in rules of the folder.
The config never refers to the recipe again, so a later change to a recipe
does not change what runs. `--dry-run` shows the change first, and `--set`
fills a recipe parameter, such as the destination. The Config screen of the
web UI lists the same recipes.

Each recipe has a `test.yaml` with example files and the result each must get.
`filepigeon recipe test <folder>` runs them, and `filepigeon recipe index
<folder>` writes the `index.json` of a recipe repository. `--from` reads
recipes from a folder or from the URL of an `index.json`; filepigeon checks
each download against the checksum in the index.

## Drafts from the model

`suggest` asks the model for rules. With a folder, it shows the model the
names, types and dates of the files in it, and a short part of a few files.
With `--prompt`, it changes the config as you describe:

```bash
filepigeon suggest ~/Desktop
```

```bash
filepigeon suggest --prompt "put invoices by year under Documents"
```

The draft is checked and previewed, and nothing is saved: the YAML goes to
stdout. The Folders screen of the web UI does the same, and can put the
draft in the config editor, where you check it and save it.

## Providers

Any server with an OpenAI-compatible chat API works: LM Studio, Ollama,
llama.cpp, vLLM, OpenRouter and others. The model answers with a JSON schema,
so a small local model is enough for most folders. Answers are cached, and
`metadata_only: true` on a folder sends only names and metadata, never
content.

For a provider that needs a key, put the name of an environment variable in
`api_key_env`. The config never holds the key.

On a Mac with Apple Intelligence, the menu bar app starts `filepigeon-fm`,
which serves Apple's on-device model on `127.0.0.1:11535`.

## Menu bar app

The app runs the server and shows the web UI in a window. You can also:

- drop files on the menu bar icon to organize them now;
- use "Organize with filepigeon" in Finder's Quick Actions menu;
- get a notification when files move, with an Undo button.

## More

- [ARCHITECTURE.md](ARCHITECTURE.md): how the parts fit together, and why.
- [ROADMAP.md](ROADMAP.md): what is done and what comes next.
