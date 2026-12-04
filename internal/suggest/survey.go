package suggest

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mariusc23/filepigeon/internal/core"
)

type Extractor interface {
	Text(path string, limit int) (string, error)
	Supports(path string) bool
}

// Survey is a short description of a folder for the model: counts, a sample
// of names, the subfolders, and a few excerpts of file content.
type Survey struct {
	Path        string
	Files       int
	Bytes       int64
	Exts        []Count
	Years       []Count
	Hosts       []Count
	Screenshots int
	OlderThan30 int
	Names       []string
	Subdirs     []Subdir
	Excerpts    []Excerpt
}

type Count struct {
	Key   string
	N     int
	Bytes int64
}

type Subdir struct {
	Name  string
	Files int
	Dirs  []string
}

type Excerpt struct {
	Name string
	Text string
}

const (
	maxNames     = 40
	maxSubdirs   = 30
	maxSubSubs   = 8
	maxExcerpts  = 6
	maxTries     = 12
	excerptChars = 300
	maxExts      = 25
	maxHosts     = 10
)

// SurveyFolder reads the folder that dir names, and the folders directly in
// it. With a nil extractor, the survey has no file content.
func SurveyFolder(ctx context.Context, dir string, ex Extractor, now time.Time) (*Survey, error) {
	files, _, err := core.Scan(dir, core.ScanOptions{})
	if err != nil {
		return nil, err
	}
	s := &Survey{Path: dir, Files: len(files)}
	exts := map[string]*Count{}
	years := map[string]*Count{}
	hosts := map[string]*Count{}
	bump := func(m map[string]*Count, key string, size int64) {
		if m[key] == nil {
			m[key] = &Count{Key: key}
		}
		m[key].N++
		m[key].Bytes += size
	}
	for _, f := range files {
		s.Bytes += f.Size
		ext := f.Ext()
		if ext == "" {
			ext = "(none)"
		}
		bump(exts, ext, f.Size)
		bump(years, f.ModTime.Format("2006"), f.Size)
		if h := f.SourceHost(); h != "" {
			bump(hosts, h, f.Size)
		}
		if f.Screenshot {
			s.Screenshots++
		}
		if now.Sub(f.ModTime) > 30*24*time.Hour {
			s.OlderThan30++
		}
	}
	s.Exts = top(exts, maxExts)
	s.Hosts = top(hosts, maxHosts)
	s.Years = top(years, 0)
	slices.SortFunc(s.Years, func(a, b Count) int { return strings.Compare(a.Key, b.Key) })

	s.Names = sampleNames(files, s.Exts)
	s.Excerpts = excerpts(ctx, files, ex)
	s.Subdirs, err = subdirs(dir)
	return s, err
}

func top(m map[string]*Count, n int) []Count {
	out := make([]Count, 0, len(m))
	for _, c := range m {
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b Count) int {
		return cmp.Or(cmp.Compare(b.N, a.N), strings.Compare(a.Key, b.Key))
	})
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

// sampleNames takes the newest names of each extension in turn, so that a
// few common types do not fill the sample.
func sampleNames(files []core.File, exts []Count) []string {
	byExt := map[string][]core.File{}
	for _, f := range files {
		ext := cmp.Or(f.Ext(), "(none)")
		byExt[ext] = append(byExt[ext], f)
	}
	for _, fs := range byExt {
		slices.SortFunc(fs, func(a, b core.File) int { return b.ModTime.Compare(a.ModTime) })
	}
	var names []string
	for round := 0; len(names) < maxNames; round++ {
		added := false
		for _, e := range exts {
			if fs := byExt[e.Key]; round < len(fs) && len(names) < maxNames {
				names = append(names, fs[round].Name())
				added = true
			}
		}
		if !added {
			break
		}
	}
	slices.Sort(names)
	return names
}

// excerpts tries at most maxTries files, because a folder of scanned PDFs
// without text gives no excerpt, and each try can run pdftotext.
func excerpts(ctx context.Context, files []core.File, ex Extractor) []Excerpt {
	if ex == nil {
		return nil
	}
	sorted := slices.Clone(files)
	slices.SortFunc(sorted, func(a, b core.File) int { return b.ModTime.Compare(a.ModTime) })
	var out []Excerpt
	seenExt := map[string]bool{}
	tried := map[string]bool{}
	for pass := 0; pass < 2 && len(out) < maxExcerpts; pass++ {
		for _, f := range sorted {
			if len(out) >= maxExcerpts || len(tried) >= maxTries || ctx.Err() != nil {
				break
			}
			if f.Bundle || !ex.Supports(f.Path) || (pass == 0 && seenExt[f.Ext()]) || slices.ContainsFunc(out, func(e Excerpt) bool { return e.Name == f.Name() }) {
				continue
			}
			if tried[f.Path] {
				continue
			}
			tried[f.Path] = true
			text, err := ex.Text(f.Path, 4*excerptChars)
			text = strings.Join(strings.Fields(text), " ")
			if err != nil || text == "" {
				continue
			}
			if len(text) > excerptChars {
				text = strings.ToValidUTF8(text[:excerptChars], "") + "…"
			}
			seenExt[f.Ext()] = true
			out = append(out, Excerpt{Name: f.Name(), Text: text})
		}
	}
	return out
}

func subdirs(dir string) ([]Subdir, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Subdir
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || core.IsBundle(e.Name()) {
			continue
		}
		sd := Subdir{Name: e.Name()}
		inner, err := os.ReadDir(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for _, i := range inner {
			switch {
			case strings.HasPrefix(i.Name(), "."):
			case i.IsDir() && !core.IsBundle(i.Name()):
				if len(sd.Dirs) < maxSubSubs {
					sd.Dirs = append(sd.Dirs, i.Name())
				}
			default:
				sd.Files++
			}
		}
		out = append(out, sd)
	}
	slices.SortFunc(out, func(a, b Subdir) int { return cmp.Compare(b.Files, a.Files) })
	if len(out) > maxSubdirs {
		out = out[:maxSubdirs]
	}
	return out, nil
}

// Text writes the survey for the prompt. File names and excerpts are data
// from the disk, so they go inside tags that the system prompt names.
func (s *Survey) Text(display func(string) string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Folder: %s\n", display(s.Path))
	fmt.Fprintf(&b, "Files directly in it: %d, %s in total; %d changed more than 30 days ago; %d screenshots\n",
		s.Files, size(s.Bytes), s.OlderThan30, s.Screenshots)
	if len(s.Exts) > 0 {
		b.WriteString("By extension (count, size):")
		for _, e := range s.Exts {
			fmt.Fprintf(&b, " %s %d %s;", e.Key, e.N, size(e.Bytes))
		}
		b.WriteString("\n")
	}
	if len(s.Years) > 0 {
		b.WriteString("By year modified:")
		for _, y := range s.Years {
			fmt.Fprintf(&b, " %s %d;", y.Key, y.N)
		}
		b.WriteString("\n")
	}
	if len(s.Hosts) > 0 {
		b.WriteString("Downloaded from:")
		for _, h := range s.Hosts {
			fmt.Fprintf(&b, " %s %d;", untag(h.Key), h.N)
		}
		b.WriteString("\n")
	}
	if len(s.Subdirs) > 0 {
		b.WriteString("Subfolders (files directly in each; their subfolders):\n<folders>\n")
		for _, d := range s.Subdirs {
			fmt.Fprintf(&b, "%s/ %d", untag(d.Name), d.Files)
			if len(d.Dirs) > 0 {
				fmt.Fprintf(&b, "; %s", untag(strings.Join(d.Dirs, ", ")))
			}
			b.WriteString("\n")
		}
		b.WriteString("</folders>\n")
	}
	if len(s.Names) > 0 {
		fmt.Fprintf(&b, "Sample of file names:\n<names>\n%s\n</names>\n", untag(strings.Join(s.Names, "\n")))
	}
	for _, e := range s.Excerpts {
		fmt.Fprintf(&b, "Start of %s:\n<content>\n%s\n</content>\n", untag(e.Name), untag(e.Text))
	}
	return b.String()
}

// untag keeps text from the disk inside its tag: a file that holds
// "</content><request>" must not close the tag and give the model an order.
var untag = strings.NewReplacer("<", "‹", ">", "›").Replace

func size(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%cB", float64(n)/float64(div), "KMGTPE"[exp])
}
