package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gabriel-vasile/mimetype"
)

type File struct {
	Path    string
	Size    int64
	ModTime time.Time
	Added   time.Time
	Bundle  bool
	Type    string
	Source  string
	// Screenshot is true for an image that a screenshot tool made: it has
	// the macOS screen capture flag, a screenshot name, or the screenshot
	// comment that macOS writes into PNG files.
	Screenshot bool
}

func (f File) Name() string { return filepath.Base(f.Path) }

func (f File) Ext() string { return strings.ToLower(filepath.Ext(f.Path)) }

func (f File) Stem() string { return strings.TrimSuffix(f.Name(), filepath.Ext(f.Path)) }

func (f File) SourceHost() string {
	u, err := url.Parse(f.Source)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func (f File) AddedOrModified() time.Time {
	if f.Added.IsZero() {
		return f.ModTime
	}
	return f.Added
}

var inProgressDownloadExts = map[string]bool{
	".crdownload": true,
	".download":   true,
	".part":       true,
	".partial":    true,
	".tmp":        true,
}

var bundleExts = map[string]bool{
	".app": true, ".bundle": true, ".framework": true, ".plugin": true, ".kext": true,
	".pages": true, ".numbers": true, ".key": true, ".rtfd": true,
	".photoslibrary": true, ".musiclibrary": true, ".imovielibrary": true, ".fcpbundle": true,
	".band": true, ".logicx": true, ".xcodeproj": true, ".xcworkspace": true, ".playground": true,
}

func IsBundle(path string) bool {
	return bundleExts[strings.ToLower(filepath.Ext(path))]
}

type ScanOptions struct {
	Settle    time.Duration
	Ignore    []string
	Recursive bool
}

func Scan(dir string, opts ScanOptions) (files []File, retry time.Duration, err error) {
	var paths []string
	err = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			return nil
		}
		if path == dir {
			return nil
		}
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		switch {
		case strings.HasPrefix(name, "."),
			inProgressDownloadExts[ext],
			slices.Contains(opts.Ignore, name):
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		case e.IsDir() && IsBundle(name):
			paths = append(paths, path)
			return fs.SkipDir
		case e.IsDir() && opts.Recursive:
			return nil
		case e.IsDir():
			return fs.SkipDir
		case e.Type().IsRegular():
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	for _, path := range paths {
		f, err := Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		if wait := opts.Settle - time.Since(f.ModTime); wait > 0 {
			retry = max(retry, wait)
			continue
		}
		files = append(files, f)
	}
	return files, retry, nil
}

func Stat(path string) (File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return File{}, err
	}
	f := File{
		Path:    path,
		Size:    info.Size(),
		ModTime: info.ModTime(),
		Bundle:  info.IsDir(),
	}
	f.Added, f.Source = platformSignals(path, info)
	if info.Mode().IsRegular() {
		if m, err := mimetype.DetectFile(path); err == nil {
			f.Type = m.String()
		}
		f.Screenshot = isScreenshot(path, f.Name(), f.Type)
	}
	return f, nil
}

const quickHashChunk = 1 << 20

func QuickHash(f File) (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00", f.Size)
	if f.Bundle {
		fmt.Fprintf(h, "bundle\x00%s", f.Path)
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	r, err := os.Open(f.Path)
	if err != nil {
		return "", err
	}
	defer r.Close()
	if _, err := io.CopyN(h, r, quickHashChunk); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if f.Size > 2*quickHashChunk {
		if _, err := r.Seek(-quickHashChunk, io.SeekEnd); err != nil {
			return "", err
		}
		if _, err := io.Copy(h, r); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
