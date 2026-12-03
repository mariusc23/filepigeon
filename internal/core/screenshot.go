package core

import (
	"bytes"
	"io"
	"os"
	"strings"
)

var screenshotPrefixes = []string{
	"screenshot", "screen shot", "bildschirmfoto", "capture d’écran", "capture d'écran",
	"captura de pantalla", "captura de ecrã", "schermata", "skärmavbild", "skjermbilde",
	"schermafbeelding", "zrzut ekranu", "snímek obrazovky", "kuvakaappaus",
	"снимок экрана", "スクリーンショット", "截屏", "屏幕截图", "스크린샷",
}

var pngScreenshotMark = []byte("<exif:UserComment>Screenshot</exif:UserComment>")

func isScreenshot(path, name, mime string) bool {
	if !strings.HasPrefix(mime, "image/") {
		return false
	}
	if screenCaptureFlag(path) {
		return true
	}
	lower := strings.ToLower(name)
	for _, p := range screenshotPrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return mime == "image/png" && pngMarkedScreenshot(path)
}

// pngMarkedScreenshot finds the XMP comment that macOS writes into a
// screenshot. It stays in the file after a rename or a copy to a system
// without extended attributes.
func pngMarkedScreenshot(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 64<<10)
	n, _ := io.ReadFull(f, head)
	return bytes.Contains(head[:n], pngScreenshotMark)
}
