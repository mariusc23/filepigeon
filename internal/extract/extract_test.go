package extract

import (
	"archive/zip"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlainTextTruncatesAtLimitWithoutSplittingRunes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("abcé"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := Default().Text(path, 4)
	if err != nil || got != "abc" {
		t.Fatalf("got %q, %v; want \"abc\"", got, err)
	}
}

func TestUnknownExtensionReturnsNoText(t *testing.T) {
	got, err := Default().Text("/does/not/exist.bin", 100)
	if err != nil || got != "" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func writeZip(t *testing.T, path string, members map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range members {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestOOXMLReadsDocxParagraphsAndSlidesInOrder(t *testing.T) {
	dir := t.TempDir()
	docx := filepath.Join(dir, "a.docx")
	writeZip(t, docx, map[string]string{
		"word/document.xml": `<w:document xmlns:w="w"><w:body><w:p><w:r><w:t>Invoice</w:t></w:r><w:r><w:t> 42</w:t></w:r></w:p><w:p><w:r><w:t>Comcast</w:t></w:r></w:p></w:body></w:document>`,
	})
	pptx := filepath.Join(dir, "b.pptx")
	writeZip(t, pptx, map[string]string{
		"ppt/slides/slide10.xml": `<p:sld xmlns:a="a" xmlns:p="p"><a:p><a:t>ten</a:t></a:p></p:sld>`,
		"ppt/slides/slide2.xml":  `<p:sld xmlns:a="a" xmlns:p="p"><a:p><a:t>two</a:t></a:p></p:sld>`,
	})

	if got, err := Default().Text(docx, 100); err != nil || got != "Invoice 42\nComcast\n" {
		t.Fatalf("docx: %q, %v", got, err)
	}
	if got, err := Default().Text(pptx, 100); err != nil || got != "two\nten\n" {
		t.Fatalf("pptx: %q, %v", got, err)
	}
}

func TestPDFIsUnsupportedWithoutPdftotext(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err == nil {
		t.Skip("pdftotext is installed")
	}
	if Default().Supports("/x/scan.PDF") || !Default().Supports("/x/notes.TXT") {
		t.Fatal("Supports does not follow the registry")
	}
	if _, err := PDF("/does/not/matter.pdf", 100); !errors.Is(err, ErrNoPdftotext) {
		t.Fatalf("got %v, want ErrNoPdftotext", err)
	}
}

func minimalPDF(text string) []byte {
	stream := "BT /F1 12 Tf 72 720 Td (" + text + ") Tj ET"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return []byte(b.String())
}

func TestPDFTextIsOneLineAndLimited(t *testing.T) {
	if CheckPDF() != nil {
		t.Skip("pdftotext is not installed")
	}
	path := filepath.Join(t.TempDir(), "invoice.pdf")
	if err := os.WriteFile(path, minimalPDF("COMCAST   Invoice total 42"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := Default().Text(path, 100); err != nil || got != "COMCAST Invoice total 42" {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, _ := Default().Text(path, 7); got != "COMCAST" {
		t.Fatalf("limit: got %q", got)
	}
}
