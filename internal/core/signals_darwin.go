package core

import (
	"encoding/binary"
	"os"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func platformSignals(path string, info os.FileInfo) (time.Time, string) {
	added, ok := addedTime(path)
	if st, isStat := info.Sys().(*syscall.Stat_t); !ok && isStat {
		added = time.Unix(st.Birthtimespec.Unix())
	}
	return added, downloadSource(path)
}

// addedTime returns the time when the file came into its folder, which
// Finder shows as Date Added. The birth time stays the same when a file
// moves, so an old file that you drop on the Desktop today looks stale by
// birth time. x/sys/unix has no getattrlist, so the call is made directly.
func addedTime(path string) (time.Time, bool) {
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return time.Time{}, false
	}
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_ADDEDTIME}
	var buf [4 + 16]byte
	_, _, errno := syscall.Syscall6(syscall.SYS_GETATTRLIST,
		uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), unix.FSOPT_NOFOLLOW, 0)
	if errno != 0 || binary.LittleEndian.Uint32(buf[:4]) < uint32(len(buf)) {
		return time.Time{}, false
	}
	sec := int64(binary.LittleEndian.Uint64(buf[4:12]))
	nsec := int64(binary.LittleEndian.Uint64(buf[12:20]))
	if sec == 0 {
		return time.Time{}, false
	}
	return time.Unix(sec, nsec), true
}
