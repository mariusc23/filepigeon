package photo

import (
	"strings"
	"time"

	"github.com/mariusc23/pho/extract"
)

// Taken returns the date a photo or video was taken, from an XMP sidecar,
// embedded metadata or the file name, in that order. It never falls back to
// the modification time: a wrong date is worse than no date.
func Taken(path, mime string) (time.Time, bool) {
	kind := extract.KindOther
	switch {
	case strings.HasPrefix(mime, "image/"):
		kind = extract.KindImage
	case strings.HasPrefix(mime, "video/"):
		kind = extract.KindVideo
	}
	var chain extract.Chain
	r, ok := chain.Extract(path, kind)
	return r.Time, ok
}
