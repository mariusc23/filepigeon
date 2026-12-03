package core

import (
	"os"
	"syscall"
	"time"
)

func platformSignals(path string, info os.FileInfo) (time.Time, string) {
	var added time.Time
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		added = time.Unix(st.Birthtimespec.Unix())
	}
	return added, downloadSource(path)
}
