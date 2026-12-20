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
// for the live figures a small graph of the last minutes underneath.
type overlayCell struct {
	label, value string
	tint         uint32 // of the value, 0xRRGGBB; 0: the plain text colour

	span    float64    // the least the graph's height stands for; 0: no graph
	colour  uint32     // of the graph and the label, 0xRRGGBB
	bands   []zoneBand // zones to shade the graph with, lowest first
	reading *float64   // what the graph gets now, nil while the figure is blank
	graph   []float64  // filled in by overlayHistory
}

const overlayBlank = "–"

// The overlay wears forj's Anvil theme: its data colours for the figures it
// shares with forj's charts, molten orange for what's live.
const (
	overlayPower   = 0xa970ff // --viz-power
	overlayHR      = 0xfa4160 // --viz-hr
	overlayCadence = 0xff7a3d // --viz-cadence
	overlaySpeed   = 0x4c8dff // --viz-speed
	overlayHeat    = 0xfe9200 // --accent
)

// overlayCells is what the overlay shows for st: power, cadence and speed,
// the target, moving and elapsed time and distance, and the heart rate
// after the power if a strap was asked for. A figure without recent data is
// blank. With a goal, the moving time's label counts down to it.
func overlayCells(st *status, goal time.Duration) []overlayCell {
	power := overlayCell{label: "W", value: overlayBlank, span: 100, colour: overlayPower}
	bpm := overlayCell{label: "BPM", value: overlayBlank, span: 20, colour: overlayHR}
	cadence := overlayCell{label: "RPM", value: overlayBlank, span: 20, colour: overlayCadence}
	speed := overlayCell{label: "KM/H", value: overlayBlank, span: 10, colour: overlaySpeed}
	target := overlayCell{label: "TARGET", value: overlayBlank}
	moving := overlayCell{label: "MOVING", value: overlayBlank}
	elapsed := overlayCell{label: "ELAPSED", value: overlayBlank}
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
		// Elapsed is the wall clock since the first pedal stroke: it runs
		// on through stops and pauses, which the moving time leaves out.
		elapsed.value = clock(st.Ride.Duration)
		if !st.Ride.Start.IsZero() {
			elapsed.value = clock(time.Since(st.Ride.Start))
		}
		dist.value = fmt.Sprintf("%.1f", st.Ride.DistanceKM)
	}
	if st.Paused {
		moving.label, moving.tint = "PAUSED", overlayHeat
	}

	cells := []overlayCell{power}
	if st.Heart != "" {
		cells = append(cells, bpm)
	}
	return append(cells, cadence, speed, target, moving, elapsed, dist)
}

// overlayZones colours the power and the heart rate by the rider's zones:
// the figure in its zone's colour, the zone in its label, and the graph
// shaded with the zones it passes through. Without an FTP or a maximum
// heart rate that figure stays plain.
func overlayZones(cells []overlayCell, r rider) {
	for i := range cells {
		c := &cells[i]
		if c.reading == nil && c.label != "W" && c.label != "BPM" {
			continue
		}
		var z zone
		var ok bool
		switch c.label {
		case "W":
			c.bands = powerBands(r.FTP)
			if c.reading != nil {
				z, ok = powerZone(int(*c.reading), r.FTP)
			}
		case "BPM":
			c.bands = hrBands(r.MaxHR)
			if c.reading != nil {
				z, ok = hrZone(int(*c.reading), r.MaxHR)
			}
		}
		if ok {
			c.tint = z.rgb()
			c.label = fmt.Sprintf("%s · Z%d", c.label, z.N)
		}
	}
}

// overlayWindow is how far back the overlay's graphs go unless told
// otherwise: long enough to see an effort, short enough to see it move.
const overlayWindow = 2 * time.Minute

// overlayHistory keeps what the graphs show: a reading per figure for every
// sample the trainer sent in the last overlayWindow.
type overlayHistory struct {
	window time.Duration // how far back it goes; 0: overlayWindow
	last   time.Time     // the sample the history ends on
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
	window := h.window
	if window <= 0 {
		window = overlayWindow
	}
	if fresh(st) && st.Updated.After(h.last) {
		h.last = st.Updated
		h.times = append(h.times, st.Updated)
		for _, c := range cells {
			if c.span == 0 {
				continue
			}
			vs := h.values[c.key()]
			switch {
			case c.reading != nil:
				for len(vs) < len(h.times)-1 {
					vs = append(vs, *c.reading)
				}
				vs = append(vs, *c.reading)
			case len(vs) > 0:
				vs = append(vs, vs[len(vs)-1])
			}
			h.values[c.key()] = vs
		}
		old := 0
		for old < len(h.times) && st.Updated.Sub(h.times[old]) > window {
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
			cells[i].graph = h.values[c.key()]
		}
	}
}

// key names a cell's figure whatever its label says at the moment.
func (c overlayCell) key() string {
	return fmt.Sprintf("%06x", c.colour)
}

// overlayOpts are the flags of overlay.
type overlayOpts struct {
	at     string
	scale  float64
	screen int
	goal   time.Duration
	window time.Duration
	keys   bool
}

var overlayCorners = map[string]int{"top-left": 0, "top-right": 1, "bottom-left": 2, "bottom-right": 3}

func parseOverlayOpts(args []string) (overlayOpts, error) {
	fs := flag.NewFlagSet("overlay", flag.ExitOnError)
	var o overlayOpts
	fs.StringVar(&o.at, "at", "top-right", "corner: top-left, top-right, bottom-left or bottom-right")
	fs.Float64Var(&o.scale, "scale", 1, "size, as a factor")
	fs.IntVar(&o.screen, "screen", 0, "which screen, counting from 1 (default: the one your terminal is on)")
	fs.DurationVar(&o.goal, "for", 0, "the ride's length: the time counts down to it")
	fs.DurationVar(&o.window, "graph", overlayWindow, "how far back the graphs go")
	fs.BoolVar(&o.keys, "keys", true, "take ctrl-option-arrows and ctrl-option-space as controls, whatever app has the keyboard")
	fs.Parse(args)
	if o.window < 10*time.Second || o.window > time.Hour {
		return o, errors.New("-graph: between 10s and 1h")
	}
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
func watchOverlay(o overlayOpts, set func(cells []overlayCell, note string)) {
	hist := overlayHistory{window: o.window}
	who, err := loadRider()
	if err != nil {
		fmt.Fprintf(os.Stderr, "flywheel: no zones: %v\n", err)
	}
	for {
		st, err := call(request{Cmd: "status"})
		if err != nil {
			set(nil, "flywheel: not connected")
		} else {
			cells := overlayCells(st, o.goal)
			overlayZones(cells, who)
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

// Overlay keys, as the window's side numbers them.
const (
	overlayKeyUp = iota + 1
	overlayKeyDown
	overlayKeyRight
	overlayKeyLeft
	overlayKeyPause
)

// overlayKey acts on one of the overlay's global keys: the arrows step the
// target as they do in ride, space pauses. Errors have nowhere to go but
// the terminal the overlay was started from.
func overlayKey(key int) {
	st, err := call(request{Cmd: "status"})
	if err != nil {
		return
	}
	req := request{Cmd: "set"}
	switch key {
	case overlayKeyUp:
		req.Mode, req.Value = nudged(st.Mode, st.Target, 5)
	case overlayKeyDown:
		req.Mode, req.Value = nudged(st.Mode, st.Target, -5)
	case overlayKeyRight:
		req.Mode, req.Value = nudged(st.Mode, st.Target, 25)
	case overlayKeyLeft:
		req.Mode, req.Value = nudged(st.Mode, st.Target, -25)
	case overlayKeyPause:
		req = request{Cmd: "pause"}
	default:
		return
	}
	if _, err := call(req); err != nil {
		fmt.Fprintf(os.Stderr, "flywheel: %v\n", err)
	}
}

var errOverlayUnsupported = errors.New("the overlay is only available on macOS")
