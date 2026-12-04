// Package suggest asks a model for a config draft: rules for a folder, or a
// change to the config that the user describes. The draft is checked with the
// config parser and is never saved here.
package suggest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mariusc23/filepigeon/internal/config"
	"github.com/mariusc23/filepigeon/internal/core"
)

// Chat is a model that answers with JSON that matches a schema.
// llm.Client is one.
type Chat interface {
	ChatJSON(ctx context.Context, system, user, schemaName string, schema, out any) error
}

// ErrInvalid means that the model gave no usable draft, also after it got
// the error and a second try.
var ErrInvalid = errors.New("the model did not give a valid config draft")

type Request struct {
	// ConfigPath and Config are the config that the draft changes. Config
	// can be text that is not saved, such as the editor's.
	ConfigPath string
	Config     []byte
	// Folder is the folder to organize, as an absolute path. Survey
	// describes it. Both are empty when Prompt changes the config only.
	Folder string
	Survey *Survey
	Prompt string
	// Provider is the name of the configured provider that answers. A new
	// folder that needs a model gets it.
	Provider string
	// Display shows a path to the model, for example with ~ for the home
	// folder.
	Display func(string) string
}

type Result struct {
	Summary string
	// Draft is the change as Merge wrote it.
	Draft config.Draft
	// YAML is the whole config with the draft in it.
	YAML   []byte
	Config *config.Config
}

const attempts = 2

func Suggest(ctx context.Context, chat Chat, req Request) (Result, error) {
	if req.Folder == "" && strings.TrimSpace(req.Prompt) == "" {
		return Result{}, errors.New("give a folder, a request, or both")
	}
	if req.Display == nil {
		req.Display = func(s string) string { return s }
	}
	base, err := config.Parse(req.ConfigPath, req.Config)
	if err != nil {
		return Result{}, fmt.Errorf("the current config does not parse, so it cannot take a draft: %w", err)
	}
	user := prompt(req, base)
	var rejected error
	for range attempts {
		text := user
		if rejected != nil {
			text += "\nYour last answer was rejected:\n" + rejected.Error() + "\nAnswer again, and correct this.\n"
		}
		var raw json.RawMessage
		err := chat.ChatJSON(ctx, systemPrompt, text, "config_draft", schema(), &raw)
		var syntax *json.SyntaxError
		switch {
		case errors.As(err, &syntax):
			rejected = fmt.Errorf("the answer is not JSON: %w", err)
			continue
		case err != nil:
			return Result{}, err
		}
		res, err := build(raw, req, base)
		if err == nil {
			return res, nil
		}
		rejected = err
	}
	return Result{}, fmt.Errorf("%w: %w", ErrInvalid, rejected)
}

type answer struct {
	Summary    string `json:"summary"`
	Categories []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"categories"`
	Rules []struct {
		Name  string `json:"name"`
		Why   string `json:"why"`
		Match struct {
			Ext        []string `json:"ext"`
			Type       []string `json:"type"`
			Name       []string `json:"name"`
			Source     []string `json:"source"`
			Category   []string `json:"category"`
			Size       string   `json:"size"`
			Age        string   `json:"age"`
			Added      string   `json:"added"`
			Screenshot string   `json:"screenshot"`
		} `json:"match"`
		Action struct {
			Trash    bool     `json:"trash"`
			Move     string   `json:"move"`
			Rename   string   `json:"rename"`
			Category string   `json:"category"`
			Tag      []string `json:"tag"`
		} `json:"action"`
	} `json:"rules"`
	Folders []struct {
		Path     string   `json:"path"`
		Dest     string   `json:"dest"`
		Provider string   `json:"provider"`
		Rename   string   `json:"rename"`
		Rules    []string `json:"rules"`
	} `json:"folders"`
}

func build(raw []byte, req Request, base *config.Config) (Result, error) {
	var a answer
	if err := json.Unmarshal(raw, &a); err != nil {
		return Result{}, fmt.Errorf("the answer does not match the schema: %w", err)
	}
	d, err := toDraft(a)
	if err != nil {
		return Result{}, err
	}
	if d.Empty() {
		return Result{}, errors.New("the answer has no categories, rules or folders")
	}
	if req.Folder != "" && !slices.ContainsFunc(d.Folders, func(f config.DraftFolder) bool { return samePath(f.Path, req.Folder) }) {
		return Result{}, fmt.Errorf("folders must have an entry with path %s", req.Display(req.Folder))
	}
	// The survey puts text from the files into the prompt, and that text can
	// try to steer the model. Thus a draft for a folder changes only that
	// folder and replaces no rule that other folders use.
	if i := slices.IndexFunc(d.Folders, func(f config.DraftFolder) bool { return !samePath(f.Path, req.Folder) }); req.Folder != "" && i >= 0 {
		return Result{}, fmt.Errorf("folders may only have the entry with path %s, not %s", req.Display(req.Folder), d.Folders[i].Path)
	}
	fillProvider(&d, base, req.Provider)

	replace := strings.TrimSpace(req.Prompt) != "" && req.Folder == ""
	merged, d, err := config.Merge(req.Config, d, config.MergeOptions{Replace: replace})
	if err != nil {
		return Result{}, err
	}
	cfg, err := config.Parse(req.ConfigPath, merged)
	if err != nil {
		return Result{}, fmt.Errorf("the config with the draft does not parse: %w", err)
	}
	if err := newProblems(base.Validate(), cfg.Validate()); err != nil {
		return Result{}, fmt.Errorf("the config check found problems in the draft:\n%w", err)
	}
	return Result{Summary: strings.TrimSpace(a.Summary), Draft: d, YAML: merged, Config: cfg}, nil
}

func samePath(a, b string) bool {
	return strings.TrimSuffix(config.ExpandPath(a), "/") == strings.TrimSuffix(config.ExpandPath(b), "/")
}

func toDraft(a answer) (config.Draft, error) {
	var d config.Draft
	for _, c := range a.Categories {
		name := strings.TrimSpace(c.Name)
		if name == "" || strings.ContainsAny(name, "/\\:\n") {
			return d, fmt.Errorf("category %q: a name must not be empty or hold / \\ : or a line break", c.Name)
		}
		d.Categories = append(d.Categories, core.Category{Name: name, Description: strings.TrimSpace(c.Description)})
	}
	for _, r := range a.Rules {
		m, act := r.Match, r.Action
		rule := config.Rule{
			Match: config.Match{
				Ext:      clean(m.Ext, "."),
				Type:     clean(m.Type, ""),
				Name:     clean(m.Name, ""),
				Source:   clean(m.Source, ""),
				Category: clean(m.Category, ""),
				Size:     strings.TrimSpace(m.Size),
				Age:      strings.TrimSpace(m.Age),
				Added:    strings.TrimSpace(m.Added),
			},
			Action: config.RuleAction{
				Trash:    act.Trash,
				Move:     strings.TrimSpace(act.Move),
				Rename:   strings.TrimSpace(act.Rename),
				Category: strings.TrimSpace(act.Category),
				Tag:      clean(act.Tag, ""),
			},
		}
		switch strings.TrimSpace(m.Screenshot) {
		case "":
		case "true", "false":
			v := m.Screenshot == "true"
			rule.Match.Screenshot = &v
		default:
			return d, fmt.Errorf("rule %s: screenshot must be \"true\", \"false\" or empty", r.Name)
		}
		name := strings.TrimSpace(r.Name)
		if _, err := rule.Compile(name); err != nil {
			return d, err
		}
		d.Rules = append(d.Rules, config.DraftRule{Name: name, Why: r.Why, Rule: rule})
	}
	for _, f := range a.Folders {
		d.Folders = append(d.Folders, config.DraftFolder{
			Path:     strings.TrimSpace(f.Path),
			Dest:     strings.TrimSpace(f.Dest),
			Provider: strings.TrimSpace(f.Provider),
			Rename:   strings.TrimSpace(f.Rename),
			Rules:    clean(f.Rules, ""),
		})
	}
	return d, nil
}

func clean(vals []string, trimPrefix string) config.StringList {
	var out config.StringList
	for _, v := range vals {
		v = strings.TrimPrefix(strings.TrimSpace(v), trimPrefix)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// fillProvider gives the answering provider to a new folder without one that
// has a rule on the model's category or a rename template, because such a
// folder needs a model.
func fillProvider(d *config.Draft, base *config.Config, provider string) {
	if provider == "" {
		return
	}
	needsModel := func(name string) bool {
		if i := slices.IndexFunc(d.Rules, func(r config.DraftRule) bool { return r.Name == name }); i >= 0 {
			return len(d.Rules[i].Rule.Match.Category) > 0
		}
		return len(base.Rules[name].Match.Category) > 0
	}
	for i, f := range d.Folders {
		if _, configured := base.Folder(config.ExpandPath(f.Path)); configured || f.Provider != "" {
			continue
		}
		if f.Rename != "" || slices.ContainsFunc(f.Rules, needsModel) {
			d.Folders[i].Provider = provider
		}
	}
}

// newProblems returns the problems in after that are not in before, so that
// a draft is not blamed for a problem that the config had already, such as a
// folder that is missing on this computer.
func newProblems(before, after error) error {
	if after == nil {
		return nil
	}
	old := map[string]bool{}
	if before != nil {
		for _, l := range strings.Split(before.Error(), "\n") {
			old[l] = true
		}
	}
	var lines []string
	for _, l := range strings.Split(after.Error(), "\n") {
		if !old[l] {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return errors.New(strings.Join(lines, "\n"))
}
