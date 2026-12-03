package core

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

type File struct {
	Path    string
	Size    int64
	ModTime time.Time
}

func (f File) Name() string { return filepath.Base(f.Path) }

func (f File) Ext() string { return strings.ToLower(filepath.Ext(f.Path)) }

var inProgressDownloadExts = map[string]bool{
	".crdownload": true,
	".download":   true,
	".part":       true,
	".partial":    true,
	".tmp":        true,
}

func Scan(dir string) ([]File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []File
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !e.Type().IsRegular() {
			continue
		}
		if inProgressDownloadExts[strings.ToLower(filepath.Ext(name))] {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		files = append(files, File{
			Path:    filepath.Join(dir, name),
			Size:    info.Size(),
			ModTime: info.ModTime(),
		})
	}
	return files, nil
}
