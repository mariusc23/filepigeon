package config

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v4"
)

// Places are the folders that each platform keeps in its own location. A path
// can start with one of them in braces, such as "{downloads}/Invoices".
var Places = []string{"home", "desktop", "documents", "downloads", "music", "pictures", "videos", "screenshots", "volumes"}

var placeCache sync.Map

// Place returns the folder of a place on this computer.
func Place(name string) (string, bool) {
	if v, ok := placeCache.Load(name); ok {
		return v.(string), v.(string) != ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	dir := ""
	if name == "home" {
		dir = home
	} else if isPlace(name) {
		dir = placeDir(name, home)
	}
	// The folder for volumes can appear after the first mount, so look again
	// each time.
	if name != "volumes" {
		placeCache.Store(name, dir)
	}
	return dir, dir != ""
}

func isPlace(name string) bool { return slices.Contains(Places, name) }

// ExpandPath replaces a leading "~" or "{place}" with its folder. It keeps a
// path with an unknown place, so that Validate can name the place.
func ExpandPath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
		return p
	}
	name, rest, ok := splitPlace(p)
	if !ok {
		return p
	}
	dir, ok := Place(name)
	if !ok {
		return p
	}
	return filepath.Join(dir, rest)
}

func splitPlace(p string) (name, rest string, ok bool) {
	if !strings.HasPrefix(p, "{") {
		return "", "", false
	}
	end := strings.IndexByte(p, '}')
	if end < 0 {
		return "", "", false
	}
	name, rest = p[1:end], p[end+1:]
	if rest != "" && rest[0] != '/' && rest[0] != filepath.Separator {
		return "", "", false
	}
	return name, rest, name != "" && !strings.ContainsAny(name, ": ")
}

// badPlace returns the place name that p starts with when this computer does
// not have that place.
func badPlace(p string) string {
	name, _, ok := splitPlace(p)
	if _, known := Place(name); !ok || known {
		return ""
	}
	return name
}

// fixFlowPlaces turns a value that YAML reads as a one-key flow mapping, such
// as `path: {downloads}`, back into the place that the user wrote.
func fixFlowPlaces(n *yaml.Node) {
	for i, c := range n.Content {
		if c.Kind == yaml.MappingNode && c.Style&yaml.FlowStyle != 0 && len(c.Content) == 2 &&
			isPlace(c.Content[0].Value) && c.Content[1].Tag == "!!null" && c.Content[1].Value == "" {
			n.Content[i] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "{" + c.Content[0].Value + "}", Line: c.Line, Column: c.Column}
			continue
		}
		fixFlowPlaces(c)
	}
}

var placeSyntax = regexp.MustCompile(`:\s*\{(` + strings.Join(Places, "|") + `)\}[^\s,}]`)

// placeHint explains the YAML error that an unquoted path with a place gives.
func placeHint(data []byte) string {
	if !placeSyntax.Match(data) {
		return ""
	}
	return ` (put quotes around a value that starts with a place: path: "{downloads}/Invoices")`
}

// userDirs reads the XDG user-dirs.dirs file of Linux desktops. The keys are
// place names.
func userDirs(data []byte, home string) map[string]string {
	keys := map[string]string{
		"XDG_DESKTOP_DIR": "desktop", "XDG_DOCUMENTS_DIR": "documents", "XDG_DOWNLOAD_DIR": "downloads",
		"XDG_MUSIC_DIR": "music", "XDG_PICTURES_DIR": "pictures", "XDG_VIDEOS_DIR": "videos",
	}
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		key, val, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") || keys[key] == "" {
			continue
		}
		val = strings.Trim(val, `"`)
		switch {
		case val == "$HOME":
			val = home
		case strings.HasPrefix(val, "$HOME/"):
			val = filepath.Join(home, val[len("$HOME/"):])
		case !filepath.IsAbs(val):
			continue
		}
		out[keys[key]] = val
	}
	return out
}

func homeDir(name, home string) string {
	switch name {
	case "desktop", "documents", "downloads", "music", "pictures":
		return filepath.Join(home, strings.ToUpper(name[:1])+name[1:])
	case "videos":
		return filepath.Join(home, "Videos")
	}
	return ""
}
