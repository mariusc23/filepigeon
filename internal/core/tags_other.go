//go:build !darwin && !linux

package core

import "errors"

var errNoTags = errors.New("tags are supported on macOS and Linux only")

func readTags(string) ([]string, error) { return nil, errNoTags }

func writeTags(string, []string) error { return errNoTags }
