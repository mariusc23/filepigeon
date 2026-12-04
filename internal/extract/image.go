package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var ErrNoImage = errors.New("no image for this file type")

const imageTimeout = 30 * time.Second

// Images makes a JPEG of the first page of a PDF, or of an image, so that a
// vision model can read a scan or a photo of a document. MaxSide is the
// longest side in pixels.
type Images struct {
	MaxSide int
}

func (im Images) SupportsImage(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".gif":
		return true
	case ".pdf":
		_, err := exec.LookPath("pdftoppm")
		return err == nil
	case ".heic", ".heif", ".tif", ".tiff", ".webp":
		return runtime.GOOS == "darwin"
	}
	return false
}

func (im Images) Image(path string) ([]byte, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".gif":
		return im.decoded(path)
	case ".pdf":
		return im.converted(path, func(out string) []string {
			return []string{"pdftoppm", "-f", "1", "-l", "1", "-singlefile", "-jpeg", "-scale-to", strconv.Itoa(im.MaxSide), path, strings.TrimSuffix(out, ".jpg")}
		})
	case ".heic", ".heif", ".tif", ".tiff", ".webp":
		if runtime.GOOS == "darwin" {
			return im.converted(path, func(out string) []string {
				return []string{"/usr/bin/sips", "-s", "format", "jpeg", "-Z", strconv.Itoa(im.MaxSide), path, "--out", out}
			})
		}
	}
	return nil, ErrNoImage
}

func (im Images) converted(path string, command func(out string) []string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "filepigeon-image-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "page.jpg")
	args := command(out)
	ctx, cancel := context.WithTimeout(context.Background(), imageTimeout)
	defer cancel()
	if msg, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", filepath.Base(args[0]), path, err, bytes.TrimSpace(msg))
	}
	return os.ReadFile(out)
}

func (im Images) decoded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, shrink(src, im.MaxSide), &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// shrink makes each new pixel the average of the pixels that it covers,
// which keeps small print readable.
func shrink(src image.Image, maxSide int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	if maxSide <= 0 || max(w, h) <= maxSide {
		return rgba
	}
	nw, nh := max(1, w*maxSide/max(w, h)), max(1, h*maxSide/max(w, h))
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := range nh {
		y0, y1 := y*h/nh, max(y*h/nh+1, (y+1)*h/nh)
		for x := range nw {
			x0, x1 := x*w/nw, max(x*w/nw+1, (x+1)*w/nw)
			var sum [4]int
			for sy := y0; sy < y1; sy++ {
				row := rgba.Pix[sy*rgba.Stride:]
				for sx := x0; sx < x1; sx++ {
					for c := range 4 {
						sum[c] += int(row[sx*4+c])
					}
				}
			}
			n := (y1 - y0) * (x1 - x0)
			o := dst.PixOffset(x, y)
			for c := range 4 {
				dst.Pix[o+c] = uint8(sum[c] / n)
			}
		}
	}
	return dst
}
