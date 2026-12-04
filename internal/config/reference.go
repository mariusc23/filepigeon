package config

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/mariusc23/filepigeon/internal/core"
	"github.com/mariusc23/filepigeon/internal/llm"
)

// Field describes one config key. Reference builds the tree from the types
// that Parse loads, so a key that the parser accepts has an entry here.
type Field struct {
	Key string `json:"key"`
	// Kind is object, map, list or a value kind: string, bool, duration,
	// strings (one value or a list), compare (a comparison such as ">7d").
	Kind string `json:"kind"`
	Doc  string `json:"doc"`
	// Entry names what the keys of a map are, such as "provider name".
	Entry    string   `json:"entry,omitempty"`
	Values   []string `json:"values,omitempty"`
	Ref      string   `json:"ref,omitempty"`
	Template bool     `json:"template,omitempty"`
	// Place is true for a path that can start with a place such as
	// {downloads}.
	Place   bool   `json:"place,omitempty"`
	Default string `json:"default,omitempty"`
	Example string `json:"example,omitempty"`
	// Fields are the keys of an object, of each map entry, or of each list
	// item.
	Fields []Field `json:"fields,omitempty"`
}

type Placeholder struct {
	Name string `json:"name"`
	Doc  string `json:"doc"`
	// Model is true for a field that the model fills from the file.
	Model bool `json:"model,omitempty"`
}

// PlaceDir is a place and its folder on this computer.
type PlaceDir struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

type ReferenceDoc struct {
	Fields            []Field       `json:"fields"`
	Placeholders      []Placeholder `json:"placeholders"`
	Places            []PlaceDir    `json:"places"`
	DateTokens        []string      `json:"date_tokens"`
	DefaultCategories []string      `json:"default_categories"`
}

// Refs name lists that come from the config text itself.
const (
	RefRules      = "rules"
	RefProviders  = "providers"
	RefCategories = "categories"
)

type doc struct {
	text     string
	kind     string
	entry    string
	values   []string
	ref      string
	template bool
	place    bool
	def      string
	example  string
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

func names(cats []core.Category) []string {
	out := make([]string, len(cats))
	for i, c := range cats {
		out[i] = c.Name
	}
	return out
}

func durationText() string {
	return "a number and a unit: " + strings.Join(sortedKeys(durationUnits), ", ")
}

func sizeText() string {
	var units []string
	for _, u := range sortedKeys(sizeUnits) {
		if u != "" {
			units = append(units, strings.ToUpper(u))
		}
	}
	return strings.Join(units, ", ")
}

const compareText = "Start with >, >=, <, <= or =. Without an operator, it means >=."

// docs is keyed by the YAML path with list items and map entries left out,
// such as folders.mode or rules.match.ext.
var docs = map[string]doc{
	"providers": {
		text:  "OpenAI-compatible model servers, by name. A folder with a provider asks the model for a category and for the fields its templates use.",
		entry: "provider name",
		ref:   RefProviders,
	},
	"providers.url": {
		text:    "The base URL of the API. filepigeon adds /chat/completions and /models to it.",
		example: "http://localhost:11434/v1",
	},
	"providers.model": {
		text:    "The model id, as /models lists it.",
		example: `"qwen3:8b"`,
	},
	"providers.vision": {
		text:    "The model can read images. Then a photo, or a PDF with almost no text such as a scan, goes to the model as an image of its first page. A PDF needs pdftoppm, which comes with pdftotext.",
		example: "true",
	},
	"providers.api_key_env": {
		text:    "The environment variable that holds the API key. Leave it out for a local server.",
		example: "OPENROUTER_API_KEY",
	},
	"categories": {
		text:    "The only category names the model may answer with, as a list or as a mapping of name to description. The descriptions go into the prompt. Without this key, filepigeon uses " + strings.Join(names(core.DefaultCategories), ", ") + ".",
		entry:   "category name",
		ref:     RefCategories,
		example: "Finance: receipts, invoices and statements",
	},
	"folders": {
		text: "The folders that filepigeon watches. Each item is one folder.",
	},
	"folders.path": {
		text:    "The folder to watch. It is absolute, or starts with ~/ or a place. Put quotes around a path that starts with a place.",
		place:   true,
		example: `"{downloads}"`,
	},
	"folders.mode": {
		text:   "review: serve queues the actions for review. auto: it applies them.",
		values: []string{ModeReview, ModeAuto},
		def:    ModeReview,
	},
	"folders.dest": {
		text:  "Relative move folders and category folders go inside this folder. It is absolute, or starts with ~/ or a place.",
		place: true,
		def:   "the folder path",
	},
	"folders.provider": {
		text: "The provider that categorizes and names files in this folder. Without one, only rules that do not need the model apply.",
		ref:  RefProviders,
	},
	"folders.rules": {
		text:    "The rules to try, in order. The first rule that matches a file decides what happens to it.",
		values:  BuiltinRuleNames,
		ref:     RefRules,
		example: "[installers, screenshots, extensions]",
	},
	"folders.rename": {
		text:     "The name template for files that no rule renames, such as files that only extensions matched. The extension stays.",
		template: true,
		example:  `"{date} {vendor} {doc_type}"`,
	},
	"folders.auto_rename": {
		text: "false: in auto mode, renames wait for review while moves still apply. true: renames apply too.",
		def:  "false",
	},
	"folders.metadata_only": {
		text: "true: the model sees names and metadata, never the content of a file.",
		def:  "false",
	},
	"folders.copy": {
		text: "Copy files to dest and leave the originals. filepigeon skips content it copied before. Needs a dest outside the folder.",
		def:  "false",
	},
	"folders.recursive": {
		text: "Include subfolders. Needs a dest outside the folder.",
		def:  "false",
	},
	"folders.settle": {
		text:    "Skip files changed more recently than this. Write " + durationText() + ".",
		def:     "the --settle flag of serve",
		example: "5s",
	},
	"folders.schedule": {
		text:    "Run on a schedule instead of on change. Use cron syntax or @every with a duration.",
		example: `"@every 1h"`,
	},
	"folders.os": {
		text:    "Use the folder only on these systems. On other systems filepigeon leaves it out, so one config can list folders that exist on one computer only.",
		values:  OSNames,
		example: "[darwin]",
	},
	"rules": {
		text:  "Rules by name. A rule matches when all of its conditions match. Within one condition, any value can match.",
		entry: "rule name",
		ref:   RefRules,
	},
	"rules.match": {
		text: "The conditions. A rule needs at least one.",
	},
	"rules.match.ext": {
		text:    "File extensions, with or without the dot.",
		example: "[pdf, docx]",
	},
	"rules.match.type": {
		text:    "Content types: a short name, a MIME type such as image/png, or a MIME prefix such as video/*. installer matches the installers of every system: dmg, pkg, deb, rpm, AppImage, Flatpak, Snap, exe, msi and more.",
		values:  sortedKeys(typeAliases),
		example: "[image, video]",
	},
	"rules.match.name": {
		text:    "Name patterns, without case. * matches any text and ? matches one character.",
		example: `"Screenshot *"`,
	},
	"rules.match.source": {
		text:    "The site the file was downloaded from. A host also matches its subdomains.",
		example: "chase.com",
	},
	"rules.match.category": {
		text: "The category the model chose. The folder needs a provider.",
		ref:  RefCategories,
	},
	"rules.match.size": {
		kind:    "compare",
		text:    "The file size. " + compareText + " Units: " + sizeText() + ".",
		example: `">10MB"`,
	},
	"rules.match.age": {
		kind:    "compare",
		text:    "The time since the file changed. " + compareText + " Write " + durationText() + ".",
		example: `">7d"`,
	},
	"rules.match.added": {
		kind:    "compare",
		text:    "The time since the file came into the folder (Finder's Date Added on macOS). " + compareText + " Write " + durationText() + ".",
		example: `">14d"`,
	},
	"rules.match.screenshot": {
		text: "true matches files that a screenshot tool made (macOS flag, name or PNG comment). false matches all other files.",
	},
	"rules.match.os": {
		text:    "Match only on these systems. Use it for a rule that has a meaning on one system only.",
		values:  OSNames,
		example: "[linux]",
	},
	"rules.action": {
		text:   "What to do with a matching file: trash, keep, or a mapping with move, rename, category or tag. keep leaves the file where it is, with its name, and no later rule applies.",
		values: []string{"trash", "keep"},
	},
	"rules.action.move": {
		text:     "The folder template to move the file to. A relative folder is inside the folder's dest. It can start with ~/ or a place: \"{documents}/Finance\".",
		template: true,
		place:    true,
		example:  `"Screenshots/{created:yyyy-mm}"`,
	},
	"rules.action.rename": {
		text:     "The name template. The extension stays.",
		template: true,
		example:  `"{date} Chase {doc_type}"`,
	},
	"rules.action.category": {
		text: "Move the file to the folder of this category inside dest. Use move or category, not both.",
		ref:  RefCategories,
	},
	"rules.action.tag": {
		text:    "Tags to add: Finder tags on macOS, xattr tags on Linux. Use it with another action or alone.",
		example: "[Receipts]",
	},
	"web": {
		text: "Settings for the web UI.",
	},
	"web.access": {
		text:   "What the web UI may change. full: everything. review: the queue, undo, run and pause, but not this file. read: nothing. serve --web-access overrides it; the CLI is not limited.",
		values: AccessLevels,
		def:    AccessFull,
	},
}

var placeholderDocs = map[string]string{
	"name":     "the file name without the extension",
	"ext":      "the extension without the dot",
	"category": "the category of the rule, or the one the model chose",
	"created":  "the date the file came into the folder, or the date it changed",
	"modified": "the date the file changed",
	"now":      "the date of the run",
	"source":   "the host the file was downloaded from",
	"taken":    "the date a photo or video was taken (XMP sidecar, EXIF, QuickTime or the file name). A file without one stays where it is",
}

var (
	typeRuleAction = reflect.TypeFor[RuleAction]()
	typeStringList = reflect.TypeFor[StringList]()
	typeDuration   = reflect.TypeFor[Duration]()
	typeCategories = reflect.TypeFor[Categories]()
)

func Reference() ReferenceDoc {
	fields, _ := describe(reflect.TypeFor[Config](), "")
	var ph []Placeholder
	for _, n := range core.BuiltinFields {
		ph = append(ph, Placeholder{Name: n, Doc: placeholderDocs[n]})
	}
	for _, n := range sortedKeys(llm.FieldHints) {
		ph = append(ph, Placeholder{Name: n, Doc: llm.FieldHints[n], Model: true})
	}
	var places []PlaceDir
	for _, n := range Places {
		if dir, ok := Place(n); ok {
			places = append(places, PlaceDir{Name: n, Dir: dir})
		}
	}
	return ReferenceDoc{Fields: fields, Placeholders: ph, Places: places, DateTokens: core.DateTokens(), DefaultCategories: names(core.DefaultCategories)}
}

// describe walks the YAML fields of t. It returns the dotted paths that have
// no entry in docs, so that a test can find them.
func describe(t reflect.Type, prefix string) ([]Field, []string) {
	if t == typeRuleAction {
		t = reflect.TypeFor[actionFields]()
	}
	var out []Field
	var missing []string
	for sf := range t.Fields() {
		key, _, _ := strings.Cut(sf.Tag.Get("yaml"), ",")
		if key == "" || key == "-" || !sf.IsExported() {
			continue
		}
		path := strings.TrimPrefix(prefix+"."+key, ".")
		d, ok := docs[path]
		if !ok || d.text == "" {
			missing = append(missing, path)
		}
		f := Field{
			Key: key, Doc: d.text, Entry: d.entry, Values: d.values, Ref: d.ref,
			Template: d.template, Place: d.place, Default: d.def, Example: d.example,
		}
		var sub reflect.Type
		f.Kind, sub = kind(sf.Type)
		if d.kind != "" {
			f.Kind = d.kind
		}
		if sub != nil {
			var m []string
			f.Fields, m = describe(sub, path)
			missing = append(missing, m...)
		}
		out = append(out, f)
	}
	return out, missing
}

func kind(t reflect.Type) (string, reflect.Type) {
	switch t {
	case typeStringList:
		return "strings", nil
	case typeDuration:
		return "duration", nil
	case typeCategories:
		return "map", nil
	case typeRuleAction:
		return "object", t
	}
	switch t.Kind() {
	case reflect.Pointer:
		return kind(t.Elem())
	case reflect.Bool:
		return "bool", nil
	case reflect.Struct:
		return "object", t
	case reflect.Map:
		if t.Elem().Kind() == reflect.Struct {
			return "map", t.Elem()
		}
		return "map", nil
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Struct {
			return "list", t.Elem()
		}
		return "list", nil
	}
	return "string", nil
}
