//go:build !darwin && !linux

package core

import (
	"os"
	"time"
)

func platformSignals(string, os.FileInfo) (time.Time, string) {
	return time.Time{}, ""
}

func screenCaptureFlag(string) bool { return false }
