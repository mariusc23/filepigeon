package core

import (
	"errors"
	"strings"

	"golang.org/x/sys/unix"
)

// xdgTagsAttr is the attribute that KDE Dolphin and other file managers read.
const xdgTagsAttr = "user.xdg.tags"

func readTags(path string) ([]string, error) {
	data := getxattr(path, xdgTagsAttr)
	if len(data) == 0 {
		return nil, nil
	}
	return strings.Split(string(data), ","), nil
}

func writeTags(path string, tags []string) error {
	if len(tags) == 0 {
		err := unix.Removexattr(path, xdgTagsAttr)
		if errors.Is(err, unix.ENODATA) {
			return nil
		}
		return err
	}
	return unix.Setxattr(path, xdgTagsAttr, []byte(strings.Join(tags, ",")), 0)
}
