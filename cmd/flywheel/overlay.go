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

// overlayCell is one figure on the overlay: a value over a small label, and
// for the live figures a small graph of the last few minutes underneath.
type overlayCell struct {
	label, value string

	span    float64   // the least the graph's height stands for; 0: no graph
	colour  uint32    // of the graph and the label, 0xRRGGBB
	reading *float64  // what the graph gets now, nil while the figure is blank
	graph   []float64 // filled in by overlayHistory
}

const overlayBlank = "–"

// overlayCells is what the overlay shows for st: power, cadence and speed,
// the target, moving time and distance, and the heart rate after the power
// if a strap was asked for. A figure without recent data is blank. With a
// goal, the time's label counts down to it.
func overlayCells(st *status, goal time.Duration) []overlayCell {
	// The colours are the ride dashboard's, Tokyo Night's.
	power := overlayCell{label: "W", value: overlayBlank, span: 100, colour: 0xffc777}
	bpm := overlayCell{label: "BPM", value: overlayBlank, span: 20, colour: 0xff757f}
	cadence := overlayCell{label: "RPM", value: overlayBlank, span: 20, colour: 0x82aaff}
	speed := overlayCell{label: "KM/H", value: overlayBlank, span: 10, colour: 0xc3e88d}
	target := overlayCell{label: "TARGET", value: overlayBlank}
	moving := overlayCell{label: "TIME", value: overlayBlank}
	dist := overlayCell{label: "KM", value: overlayBlank}

	if fresh(st) {
		if st.Power != nil {
			v := float64(*st.Power)
			power.value, power.reading = strconv.Itoa(int(*st.Power)), &v
		}
		if st.Cadence != nil {
			cadence.value, cadence.reading = fmt.Sprintf("%.0f", *st.Cadence), st.Cadence
		}
		if st.Speed != nil {
			speed.value, speed.reading = fmt.Sprintf("%.1f", *st.Speed), st.Speed
		}
	}
	if st.HeartRate != nil {
		v := float64(*st.HeartRate)
		bpm.value, bpm.reading = strconv.Itoa(*st.HeartRate), &v
	}
	switch st.Mode {
	case modeERG:
		target.label, target.value = "ERG W", strconv.Itoa(st.Target)
	case modeResistance:
		target.label, target.value = "RESISTANCE", fmt.Sprintf("%d%%", st.Target)
	}
	if st.Ride != nil {
		moving.value = clock(st.Ride.Moving)
		switch left := goal - st.Ride.Moving; {
		case goal <= 0:
		case left > 0:
			moving.label = clock(left) + " LEFT"
		default:
			moving.label = "DONE +" + clock(-left)
		}
		dist.value = fmt.Sprintf("%.1f", st.Ride.DistanceKM)
	}

	cells := []overlayCell{power}
	if st.Heart != "" {
		cells = append(cells, bpm)
	}
	return append(cells, cadence, speed, target, moving, dist)
}

// overlayWindow is how far back the overlay's graphs go.
const overlayWindow = 10 * time.Minute

// overlayHistory keeps what the graphs show: a reading per figure for every
// sample the trainer sent in the last overlayWindow.
type overlayHistory struct {
	last   time.Time // the sample the history ends on
	times  []time.Time
	values map[string][]float64 // by label, each as long as times
}

// add takes the cells of st into the history, if st is a new sample, and
// gives each cell with a graph its readings. A blank figure repeats its
// last reading, or starts at its first, so the graphs stay in step.
func (h *overlayHistory) add(st *status, cells []overlayCell) {
	if h.values == nil {
		h.values = map[string][]float64{}
	}
	if fresh(st) && st.Updated.After(h.last) {
		h.last = st.Updated
		h.times = append(h.times, st.Updated)
		for _, c := range cells {
			if c.span == 0 {
				continue
			}
			vs := h.values[c.label]
			switch {
			case c.reading != nil:
				for len(vs) < len(h.times)-1 {
					vs = append(vs, *c.reading)
				}
				vs = append(vs, *c.reading)
			case len(vs) > 0:
				vs = append(vs, vs[len(vs)-1])
			}
			h.values[c.label] = vs
		}
		old := 0
		for old < len(h.times) && st.Updated.Sub(h.times[old]) > overlayWindow {
			old++
		}
		if old > 0 {
			h.times = h.times[old:]
			for k, vs := range h.values {
				h.values[k] = vs[min(old, len(vs)):]
			}
		}
	}
	for i, c := range cells {
		if c.span > 0 {
			cells[i].graph = h.values[c.label]
		}
	}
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
	var hist overlayHistory
	for {
		st, err := call(request{Cmd: "status"})
		if err != nil {
			set(nil, "flywheel: not connected")
		} else {
			cells := overlayCells(st, goal)
			hist.add(st, cells)
			set(cells, "")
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
