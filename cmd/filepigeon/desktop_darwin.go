//go:build desktop && darwin

package main

/*
#cgo LDFLAGS: -framework Cocoa
void fpSetInAppSwitcher(int on);
int fpEnableTrayDrop(void);
void fpRegisterServices(void);
*/
import "C"

import "unsafe"

// showInAppSwitcher puts the app in the Dock and in Cmd-Tab while its window
// is open. Call it on the main thread.
func showInAppSwitcher(on bool) {
	v := 0
	if on {
		v = 1
	}
	C.fpSetInAppSwitcher(C.int(v))
}

// enableTrayDrop lets the menu bar icon take files. It returns false when the
// icon does not exist yet. Call it on the main thread.
func enableTrayDrop() bool {
	return C.fpEnableTrayDrop() > 0
}

// registerServices answers the "Organize with filepigeon" service that
// Info.plist declares. Call it on the main thread.
func registerServices() {
	C.fpRegisterServices()
}

//export fpOrganize
func fpOrganize(list **C.char, n C.int) {
	if onFiles == nil {
		return
	}
	paths := make([]string, 0, int(n))
	for _, p := range unsafe.Slice(list, int(n)) {
		paths = append(paths, C.GoString(p))
	}
	onFiles(paths)
}
