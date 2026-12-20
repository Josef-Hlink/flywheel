package main

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework Carbon -framework QuartzCore
#include <stdlib.h>

int overlayScreens(void);
void overlayRun(int cells, int corner, int screen, double scale, int keys);
void overlayCount(int cells);
void overlayGraph(int i, const double *values, int n, double span, unsigned colour);
void overlayBands(int i, const double *floors, const unsigned *colours, int n);
void overlaySet(int i, const char *label, const char *value, unsigned tint);
void overlayNote(const char *note);
*/
import "C"

import (
	"fmt"
	"runtime"
	"unsafe"
)

const overlaySupported = true

// AppKit only runs on the process's first thread, which is the one main
// starts on as long as it's locked before main begins.
func init() {
	runtime.LockOSThread()
}

// overlayHotKey is called by the window for one of the overlay's global
// keys, on the main thread, which has to get back to its run loop.
//
//export overlayHotKey
func overlayHotKey(key C.int) {
	go overlayKey(int(key))
}

// overlayCmd floats the live figures over whatever else is on screen, a
// full-screen video included. Clicks pass through it; ctrl-c closes it.
func overlayCmd(args []string) error {
	o, err := parseOverlayOpts(args)
	if err != nil {
		return err
	}
	if n := int(C.overlayScreens()); o.screen < 0 || o.screen > n {
		return fmt.Errorf("-screen %d: there are %d", o.screen, n)
	}

	go watchOverlay(o, func(cells []overlayCell, note string) {
		if cells != nil {
			C.overlayCount(C.int(len(cells)))
		}
		for i, c := range cells {
			label, value := C.CString(c.label), C.CString(c.value)
			C.overlaySet(C.int(i), label, value, C.uint(c.tint))
			C.free(unsafe.Pointer(label))
			C.free(unsafe.Pointer(value))

			// Both calls below copy what they're given.
			floors := make([]C.double, len(c.bands))
			colours := make([]C.uint, len(c.bands))
			for k, b := range c.bands {
				floors[k], colours[k] = C.double(b.from), C.uint(b.colour)
			}
			var firstFloor *C.double
			var firstColour *C.uint
			if len(c.bands) > 0 {
				firstFloor, firstColour = &floors[0], &colours[0]
			}
			C.overlayBands(C.int(i), firstFloor, firstColour, C.int(len(c.bands)))

			var first *C.double
			if len(c.graph) > 0 {
				first = (*C.double)(unsafe.Pointer(&c.graph[0]))
			}
			C.overlayGraph(C.int(i), first, C.int(len(c.graph)), C.double(c.span), C.uint(c.colour))
		}
		n := C.CString(note)
		C.overlayNote(n)
		C.free(unsafe.Pointer(n))
	})
	keys := 0
	if o.keys {
		keys = 1
	}
	C.overlayRun(C.int(len(overlayCells(&status{}, 0))), C.int(overlayCorners[o.at]), C.int(o.screen), C.double(o.scale), C.int(keys))
	return nil // not reached: the app runs until the process is killed
}
