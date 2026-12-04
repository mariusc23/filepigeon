package recipe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
)

// IndexFile is the name of the index in a recipe repository.
const IndexFile = "index.json"

// Index lists the recipes of a repository with the checksum of each file, so
// that a client can find a recipe and check what it downloads.
type Index struct {
	Recipes []IndexEntry `json:"recipes"`
}

type IndexEntry struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Version     int      `json:"version"`
	Platforms   []string `json:"platforms,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	NeedsModel  bool     `json:"needs_model,omitempty"`
	// Path is the recipe file, relative to the index.
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// BuildIndex lists the recipes in the folders of fsys. Each recipe needs its
// fixtures file.
func BuildIndex(fsys fs.FS) (Index, error) {
	rs, err := LoadDir(fsys, "")
	if err != nil {
		return Index{}, err
	}
	idx := Index{Recipes: []IndexEntry{}}
	for _, r := range rs {
		if _, err := fs.Stat(fsys, path.Join(r.Name, Test)); err != nil {
			return Index{}, fmt.Errorf("recipe %s needs %s", r.Name, Test)
		}
		idx.Recipes = append(idx.Recipes, IndexEntry{
			Name: r.Name, Description: r.Description, Version: r.Version, Platforms: r.Platforms,
			Tags: r.Tags, NeedsModel: r.NeedsModel, Path: path.Join(r.Name, File), SHA256: r.Sum,
		})
	}
	return idx, nil
}

const maxDownload = 1 << 20

var client = &http.Client{
	Timeout: 30 * time.Second,
	// The checksums in the index protect a recipe only when the index and
	// the recipe come from the host that the user named.
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		first := via[0].URL
		if req.URL.Host != first.Host || first.Scheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("redirect to %s: only redirects on %s are followed", req.URL.Redacted(), first.Host)
		}
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	},
}

func get(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err == nil && len(data) > maxDownload {
		err = fmt.Errorf("%s: larger than %d bytes", u, maxDownload)
	}
	return data, err
}

func FetchIndex(ctx context.Context, indexURL string) (Index, error) {
	u, err := url.Parse(indexURL)
	if err != nil {
		return Index{}, err
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback())) {
		return Index{}, fmt.Errorf("%s: use https, so that the checksums in the index can be trusted", u.Redacted())
	}
	data, err := get(ctx, indexURL)
	if err != nil {
		return Index{}, err
	}
	var idx Index
	if err := json.Unmarshal(data, &idx); err != nil {
		return Index{}, fmt.Errorf("%s: %w", indexURL, err)
	}
	return idx, nil
}

// Fetch downloads the recipe name from the index at indexURL and checks it
// against the checksum in the index.
func Fetch(ctx context.Context, indexURL string, idx Index, name string) (Recipe, error) {
	var entry *IndexEntry
	for i := range idx.Recipes {
		if idx.Recipes[i].Name == name {
			entry = &idx.Recipes[i]
		}
	}
	if entry == nil {
		return Recipe{}, fmt.Errorf("%s has no recipe %q", indexURL, name)
	}
	base, err := url.Parse(indexURL)
	if err != nil {
		return Recipe{}, err
	}
	ref, err := url.Parse(entry.Path)
	if err != nil || ref.IsAbs() || ref.Host != "" || path.IsAbs(ref.Path) || slices.Contains(strings.Split(ref.Path, "/"), "..") {
		return Recipe{}, fmt.Errorf("recipe %s: the index path must be relative, inside the folder of the index", name)
	}
	fileURL := base.ResolveReference(ref).String()
	data, err := get(ctx, fileURL)
	if err != nil {
		return Recipe{}, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != entry.SHA256 {
		return Recipe{}, errors.New("recipe " + name + ": the file does not match the checksum in the index")
	}
	public := base.ResolveReference(ref)
	public.User = nil
	r, err := Parse(data, public.String())
	if err == nil && r.Name != name {
		err = fmt.Errorf("the index has recipe %s at %s, but the file is recipe %s", name, entry.Path, r.Name)
	}
	return r, err
}
