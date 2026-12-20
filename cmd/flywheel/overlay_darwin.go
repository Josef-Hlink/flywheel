package main

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#include <stdlib.h>

int overlayScreens(void);
void overlayRun(int cells, int corner, int screen, double scale);
void overlayCount(int cells);
void overlayGraph(int i, const double *values, int n, double span, unsigned colour);
void overlaySet(int i, const char *label, const char *value);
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

	go watchOverlay(o.goal, func(cells []overlayCell, note string) {
		if cells != nil {
			C.overlayCount(C.int(len(cells)))
		}
		for i, c := range cells {
			label, value := C.CString(c.label), C.CString(c.value)
			C.overlaySet(C.int(i), label, value)
			C.free(unsafe.Pointer(label))
			C.free(unsafe.Pointer(value))
			var first *C.double
			if len(c.graph) > 0 {
				first = (*C.double)(unsafe.Pointer(&c.graph[0]))
			}
			C.overlayGraph(C.int(i), first, C.int(len(c.graph)), C.double(c.span), C.uint(c.colour)) // copies them
		}
		n := C.CString(note)
		C.overlayNote(n)
		C.free(unsafe.Pointer(n))
	})
	C.overlayRun(C.int(len(overlayCells(&status{}, 0))), C.int(overlayCorners[o.at]), C.int(o.screen), C.double(o.scale))
	return nil // not reached: the app runs until the process is killed
}
