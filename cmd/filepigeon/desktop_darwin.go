//go:build desktop && darwin

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

static void setInAppSwitcher(int on) {
	[NSApp setActivationPolicy:on ? NSApplicationActivationPolicyRegular : NSApplicationActivationPolicyAccessory];
}
*/
import "C"

// showInAppSwitcher puts the app in the Dock and in Cmd-Tab while its window
// is open. Call it on the main thread.
func showInAppSwitcher(on bool) {
	v := 0
	if on {
		v = 1
	}
	C.setInAppSwitcher(C.int(v))
}
