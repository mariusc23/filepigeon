package extract

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type Func func(path string, limit int) (string, error)

type Registry map[string]Func

var ErrNoPdftotext = errors.New("pdftotext not found: install poppler (brew install poppler, or apt install poppler-utils)")

func Default() Registry {
	r := Registry{
		".docx": OOXML("word/document.xml"),
		".pptx": OOXML("ppt/slides/slide*.xml"),
		".xlsx": OOXML("xl/sharedStrings.xml"),
	}
	for _, ext := range []string{".csv", ".html", ".json", ".log", ".md", ".txt", ".xml", ".yaml", ".yml"} {
		r[ext] = PlainText
	}
	if CheckPDF() == nil {
		r[".pdf"] = PDF
	}
	return r
}

func CheckPDF() error {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		return ErrNoPdftotext
	}
	return nil
}

func (r Registry) Supports(path string) bool {
	_, ok := r[strings.ToLower(filepath.Ext(path))]
	return ok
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
	return readLimited(f, limit)
}

func readLimited(r io.Reader, limit int) (string, error) {
	buf := make([]byte, limit)
	n, err := io.ReadFull(r, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", err
	}
	return strings.ToValidUTF8(string(buf[:n]), ""), nil
}

const pdfPages = "5"

const pdftotextTimeout = 20 * time.Second

func PDF(path string, limit int) (string, error) {
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		return "", ErrNoPdftotext
	}
	ctx, cancel := context.WithTimeout(context.Background(), pdftotextTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-l", pdfPages, "-enc", "UTF-8", "-q", path, "-").Output()
	if err != nil {
		return "", fmt.Errorf("pdftotext %s: %w", path, err)
	}
	return readLimited(strings.NewReader(strings.Join(strings.Fields(string(out)), " ")), limit)
}

func OOXML(memberPattern string) Func {
	return func(p string, limit int) (string, error) {
		zr, err := zip.OpenReader(p)
		if err != nil {
			return "", err
		}
		defer zr.Close()
		var members []*zip.File
		for _, f := range zr.File {
			if ok, _ := path.Match(memberPattern, f.Name); ok {
				members = append(members, f)
			}
		}
		slices.SortFunc(members, func(a, b *zip.File) int {
			return shorterFirst(a.Name, b.Name)
		})
		var b strings.Builder
		for _, m := range members {
			if b.Len() >= limit {
				break
			}
			if err := xmlText(m, &b, limit); err != nil {
				return "", fmt.Errorf("read %s in %s: %w", m.Name, p, err)
			}
		}
		return readLimited(strings.NewReader(b.String()), limit)
	}
}

func xmlText(m *zip.File, b *strings.Builder, limit int) error {
	r, err := m.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	dec := xml.NewDecoder(r)
	inText := false
	for b.Len() < limit {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			inText = t.Name.Local == "t"
		case xml.EndElement:
			inText = false
			if t.Name.Local == "p" || t.Name.Local == "si" {
				b.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				b.Write(t)
			}
		}
	}
	return nil
}

func shorterFirst(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}
