package trash

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mariusc23/filepigeon/internal/core"
)

func New() (core.Trash, error) {
	switch runtime.GOOS {
	case "darwin":
		return MacOS{Bin: "/usr/bin/trash"}, nil
	case "linux":
		dir := os.Getenv("XDG_DATA_HOME")
		if dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			dir = filepath.Join(home, ".local", "share")
		}
		return Freedesktop{Dir: filepath.Join(dir, "Trash")}, nil
	}
	return nil, fmt.Errorf("trash is not supported on %s", runtime.GOOS)
}

// MacOS uses the system trash tool because it records the data that Finder needs for "Put Back".
type MacOS struct {
	Bin string
}

func (m MacOS) Trash(path string) (string, error) {
	out, err := exec.Command(m.Bin, "-v", "-s", path).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", m.Bin, err, bytes.TrimSpace(out))
	}
	to, ok := parseMoved(string(out))
	if !ok {
		return "", fmt.Errorf("%s: cannot read the trash location from %q", m.Bin, bytes.TrimSpace(out))
	}
	return to, nil
}

func (MacOS) Restore(trashed, original string) error {
	return core.Move(trashed, original)
}

func parseMoved(out string) (string, bool) {
	line := strings.TrimSpace(out)
	if i := strings.LastIndexByte(line, '\n'); i >= 0 {
		line = line[i+1:]
	}
	const sep = `" to "`
	i := strings.LastIndex(line, sep)
	if i < 0 || !strings.HasSuffix(line, `"`) {
		return "", false
	}
	to := line[i+len(sep) : len(line)-1]
	return to, filepath.IsAbs(to)
}

type Freedesktop struct {
	Dir string
}

func (t Freedesktop) Trash(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	files, info := filepath.Join(t.Dir, "files"), filepath.Join(t.Dir, "info")
	for _, d := range []string{files, info} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", err
		}
	}
	ext := filepath.Ext(abs)
	stem := strings.TrimSuffix(filepath.Base(abs), ext)
	for n := 1; ; n++ {
		name := stem + ext
		if n > 1 {
			name = fmt.Sprintf("%s.%d%s", stem, n, ext)
		}
		infoPath := filepath.Join(info, name+".trashinfo")
		f, err := os.OpenFile(infoPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = fmt.Fprintf(f, "[Trash Info]\nPath=%s\nDeletionDate=%s\n",
			(&url.URL{Path: abs}).EscapedPath(), time.Now().Format("2006-01-02T15:04:05"))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		to := filepath.Join(files, name)
		if err == nil {
			err = core.Move(abs, to)
		}
		if errors.Is(err, core.ErrTargetExists) {
			os.Remove(infoPath)
			continue
		}
		if err != nil {
			os.Remove(infoPath)
			return "", err
		}
		return to, nil
	}
}

func (t Freedesktop) Restore(trashed, original string) error {
	if err := core.Move(trashed, original); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(t.Dir, "info", filepath.Base(trashed)+".trashinfo"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
