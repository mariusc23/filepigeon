package core

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

var ErrTargetExists = errors.New("target exists")

func Move(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	err := renameNoReplace(from, to)
	if errors.Is(err, syscall.EXDEV) {
		return copyThenRemove(from, to)
	}
	return err
}

func renameChecked(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s: %w", to, ErrTargetExists)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(from, to)
}

func copyThenRemove(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("move %s to another volume: only regular files are supported", from)
	}
	if err := copyFile(from, to, info); err != nil {
		return err
	}
	return os.Remove(from)
}

func Copy(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if info.IsDir() {
		return copyTree(from, to)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("copy %s: not a regular file or folder", from)
	}
	return copyFile(from, to, info)
}

func copyTree(from, to string) error {
	if err := os.Mkdir(to, 0o755); errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s: %w", to, ErrTargetExists)
	} else if err != nil {
		return err
	}
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == from {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.Mkdir(target, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case info.Mode().IsRegular():
			return copyFile(path, target, info)
		}
		return nil
	})
	if err != nil {
		os.RemoveAll(to)
	}
	return err
}

func copyFile(from, to string, info fs.FileInfo) (err error) {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s: %w", to, ErrTargetExists)
	}
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(to)
		}
	}()
	n, err := io.Copy(dst, src)
	if err == nil {
		err = dst.Sync()
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != info.Size() {
		return fmt.Errorf("copy %s: wrote %d of %d bytes", from, n, info.Size())
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}
