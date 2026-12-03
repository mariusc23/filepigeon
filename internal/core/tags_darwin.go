package core

import (
	"errors"

	"golang.org/x/sys/unix"
	"howett.net/plist"
)

const finderTagsAttr = "com.apple.metadata:_kMDItemUserTags"

func readTags(path string) ([]string, error) {
	data := getxattr(path, finderTagsAttr)
	if data == nil {
		return nil, nil
	}
	var tags []string
	if _, err := plist.Unmarshal(data, &tags); err != nil {
		return nil, err
	}
	return tags, nil
}

func writeTags(path string, tags []string) error {
	if len(tags) == 0 {
		err := unix.Removexattr(path, finderTagsAttr)
		if errors.Is(err, unix.ENOATTR) {
			return nil
		}
		return err
	}
	data, err := plist.Marshal(tags, plist.BinaryFormat)
	if err != nil {
		return err
	}
	return unix.Setxattr(path, finderTagsAttr, data, 0)
}
