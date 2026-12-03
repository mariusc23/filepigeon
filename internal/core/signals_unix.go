//go:build darwin || linux

package core

import (
	"strings"

	"golang.org/x/sys/unix"
	"howett.net/plist"
)

func getxattr(path, attr string) []byte {
	size, err := unix.Getxattr(path, attr, nil)
	if err != nil || size <= 0 {
		return nil
	}
	buf := make([]byte, size)
	n, err := unix.Getxattr(path, attr, buf)
	if err != nil {
		return nil
	}
	return buf[:n]
}

func downloadSource(path string) string {
	if data := getxattr(path, "com.apple.metadata:kMDItemWhereFroms"); data != nil {
		var urls []string
		if _, err := plist.Unmarshal(data, &urls); err == nil {
			for _, u := range urls {
				if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
					return u
				}
			}
		}
	}
	if data := getxattr(path, "user.xdg.origin.url"); data != nil {
		return string(data)
	}
	return ""
}

func screenCaptureFlag(path string) bool {
	data := getxattr(path, "com.apple.metadata:kMDItemIsScreenCapture")
	if data == nil {
		return false
	}
	var v bool
	_, err := plist.Unmarshal(data, &v)
	return err == nil && v
}
