package core

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func platformSignals(path string, _ os.FileInfo) (time.Time, string) {
	var added time.Time
	var stx unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BTIME, &stx); err == nil && stx.Mask&unix.STATX_BTIME != 0 {
		added = time.Unix(stx.Btime.Sec, int64(stx.Btime.Nsec))
	}
	return added, downloadSource(path)
}
