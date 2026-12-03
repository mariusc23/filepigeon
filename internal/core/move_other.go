//go:build !darwin && !linux

package core

func renameNoReplace(from, to string) error {
	return renameChecked(from, to)
}
