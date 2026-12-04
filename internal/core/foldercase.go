package core

import (
	"os"
	"path/filepath"
	"strings"
)

// folderNames makes the folders of one plan use one spelling. The model can
// write the same vendor or address in different letter case, and on a
// case-sensitive disk each spelling would become a folder of its own.
type folderNames struct {
	seen    map[string]string
	entries map[string][]string
}

// spell gives dir with each folder in the spelling that the disk or an
// earlier action of the plan already uses.
func (n *folderNames) spell(dir string) string {
	if n.seen == nil {
		n.seen, n.entries = map[string]string{}, map[string][]string{}
	}
	vol := filepath.VolumeName(dir)
	sep := string(filepath.Separator)
	cur := vol + sep
	for _, elem := range strings.Split(strings.Trim(dir[len(vol):], sep), sep) {
		if elem == "" {
			continue
		}
		key := strings.ToLower(filepath.Join(cur, elem))
		if got, ok := n.seen[key]; ok {
			cur = got
			continue
		}
		next := filepath.Join(cur, elem)
		for _, e := range n.list(cur) {
			if e == elem {
				next = filepath.Join(cur, e)
				break
			}
			if strings.EqualFold(e, elem) {
				next = filepath.Join(cur, e)
			}
		}
		n.seen[key] = next
		cur = next
	}
	return cur
}

func (n *folderNames) list(dir string) []string {
	if names, ok := n.entries[dir]; ok {
		return names
	}
	var names []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	n.entries[dir] = names
	return names
}
