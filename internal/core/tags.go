package core

import (
	"slices"
	"strings"
)

// tagName removes the Finder color suffix: Finder stores a tag as its name, a
// line break and a color number.
func tagName(t string) string {
	name, _, _ := strings.Cut(t, "\n")
	return name
}

// AddTags adds the tags that the file does not have yet. It returns the tags
// that it added.
func AddTags(path string, tags []string) ([]string, error) {
	have, err := readTags(path)
	if err != nil {
		return nil, err
	}
	var added []string
	for _, t := range tags {
		if !slices.ContainsFunc(have, func(h string) bool { return strings.EqualFold(tagName(h), t) }) {
			have = append(have, t)
			added = append(added, t)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	return added, writeTags(path, have)
}

func RemoveTags(path string, tags []string) error {
	if len(tags) == 0 {
		return nil
	}
	have, err := readTags(path)
	if err != nil {
		return err
	}
	keep := slices.DeleteFunc(have, func(h string) bool {
		return slices.ContainsFunc(tags, func(t string) bool { return strings.EqualFold(tagName(h), t) })
	})
	return writeTags(path, keep)
}

func Tags(path string) []string {
	tags, _ := readTags(path)
	out := make([]string, len(tags))
	for i, t := range tags {
		out[i] = tagName(t)
	}
	return out
}
