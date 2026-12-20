package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"
)

// overlayCell is one figure on the overlay: a value over a small label.
type overlayCell struct {
	label, value string
}

const overlayBlank = "–"

// overlayCells is what the overlay shows for st: power, cadence, the
// target, moving time and distance. A figure without recent data is blank.
// With a goal, the time's label counts down to it.
func overlayCells(st *status, goal time.Duration) []overlayCell {
	cells := []overlayCell{
		{"W", overlayBlank},
		{"RPM", overlayBlank},
		{"TARGET", overlayBlank},
		{"TIME", overlayBlank},
		{"KM", overlayBlank},
	}
	if fresh(st) {
		if st.Power != nil {
			cells[0].value = strconv.Itoa(int(*st.Power))
		}
		if st.Cadence != nil {
			cells[1].value = fmt.Sprintf("%.0f", *st.Cadence)
		}
	}
	switch st.Mode {
	case modeERG:
		cells[2] = overlayCell{"ERG W", strconv.Itoa(st.Target)}
	case modeResistance:
		cells[2] = overlayCell{"RESISTANCE", fmt.Sprintf("%d%%", st.Target)}
	}
	if st.Ride != nil {
		cells[3].value = clock(st.Ride.Moving)
		switch left := goal - st.Ride.Moving; {
		case goal <= 0:
		case left > 0:
			cells[3].label = clock(left) + " LEFT"
		default:
			cells[3].label = "DONE +" + clock(-left)
		}
		cells[4].value = fmt.Sprintf("%.1f", st.Ride.DistanceKM)
	}
	return cells
}

// overlayOpts are the flags of overlay.
type overlayOpts struct {
	at     string
	scale  float64
	screen int
	goal   time.Duration
}

var overlayCorners = map[string]int{"top-left": 0, "top-right": 1, "bottom-left": 2, "bottom-right": 3}

func parseOverlayOpts(args []string) (overlayOpts, error) {
	fs := flag.NewFlagSet("overlay", flag.ExitOnError)
	var o overlayOpts
	fs.StringVar(&o.at, "at", "top-right", "corner: top-left, top-right, bottom-left or bottom-right")
	fs.Float64Var(&o.scale, "scale", 1, "size, as a factor")
	fs.IntVar(&o.screen, "screen", 0, "which screen, counting from 1 (default: the one your terminal is on)")
	fs.DurationVar(&o.goal, "for", 0, "the ride's length: the time counts down to it")
	fs.Parse(args)
	if _, ok := overlayCorners[o.at]; !ok {
		return o, fmt.Errorf("-at %s: not a corner; try top-left, top-right, bottom-left or bottom-right", o.at)
	}
	if o.scale < 0.5 || o.scale > 4 {
		return o, errors.New("-scale: between 0.5 and 4")
	}
	return o, nil
}

// watchOverlay feeds the overlay from the background process until the
// program ends. It keeps going while there's no connection, so the overlay
// can be up before connect and stay up between rides.
func watchOverlay(goal time.Duration, set func(cells []overlayCell, note string)) {
	for {
		st, err := call(request{Cmd: "status"})
		if err != nil {
			set(nil, "flywheel: not connected")
		} else {
			set(overlayCells(st, goal), "")
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// startOverlay runs flywheel overlay as a child, for train and ride. The
// returned function closes it.
func startOverlay(args ...string) (stop func(), err error) {
	if !overlaySupported {
		return nil, errOverlayUnsupported
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, append([]string{"overlay"}, args...)...)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() {
		cmd.Process.Kill()
		cmd.Wait()
	}, nil
}

var errOverlayUnsupported = errors.New("the overlay is only available on macOS")
