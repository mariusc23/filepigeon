package extract

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type Func func(path string, limit int) (string, error)

type Registry map[string]Func

func Default() Registry {
	r := Registry{}
	for _, ext := range []string{".csv", ".html", ".json", ".log", ".md", ".txt", ".xml", ".yaml", ".yml"} {
		r[ext] = PlainText
	}
	return r
}

func (r Registry) Text(path string, limit int) (string, error) {
	fn, ok := r[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return "", nil
	}
	return fn(path, limit)
}

func PlainText(path string, limit int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, limit)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", err
	}
	return strings.ToValidUTF8(string(buf[:n]), ""), nil
}
