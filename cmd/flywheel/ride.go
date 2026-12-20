package main

import (
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

// ride is train as a dashboard: one screen that redraws in place, with
// single keys for the target and a goal to ride towards. It fits a small
// window, and on macOS the overlay carries the figures over a video. When
// the ride ends it's written as a FIT file too.

const (
	rideStartWatts = 100 // where the arrows start ERG from nothing
	rideMaxWatts   = 500 // and how far they take it; a typed target isn't held to it
	rideIdle       = 15 * time.Minute
)

func rideCmd(args []string) error {
	fs := flag.NewFlagSet("ride", flag.ExitOnError)
	var o connectOpts
	o.flags(fs)
	fs.Set("idle", rideIdle.String()) // a long ride has room for a real break
	goal := fs.Duration("for", time.Hour, "the ride's length, for the progress bar (0: none)")
	window := fs.Duration("graph", overlayWindow, "how far back the graph goes")
	overlay := fs.Bool("overlay", false, "float the live figures over the screen while you ride (macOS)")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: flywheel ride [flags] [150w | 30%]   (flags first; the target starts once you're connected)")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() > 1 {
		fs.Usage()
		os.Exit(2)
	}
	startMode, startValue := "", 0
	if fs.NArg() == 1 {
		var err error
		if startMode, startValue, err = replTarget(strings.ToLower(fs.Arg(0)), "", 0); err != nil {
			return fmt.Errorf("%q: give a target like 150w or 30%%", fs.Arg(0))
		}
	}

	if *overlay && !overlaySupported {
		return errOverlayUnsupported
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("ride needs a terminal")
	}
	if _, err := call(request{Cmd: "status"}); errors.Is(err, errNotConnected) {
		if err := connect(o); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if startMode != "" {
		if _, err := call(request{Cmd: "set", Mode: startMode, Value: startValue}); err != nil {
			return err
		}
	}

	if *overlay {
		stop, err := startOverlay("-for", goal.String(), "-graph", window.String())
		if err != nil {
			fmt.Printf("no overlay: %v\n", err)
		} else {
			defer stop()
		}
	}

	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	fmt.Print("\033[?1049h\033[?25l") // alternate screen, no cursor
	who, err := loadRider()
	if err != nil {
		return err
	}
	s := &rideScreen{ftp: who.FTP, maxHR: who.MaxHR, window: *window, goal: *goal, opts: o, starts: map[int64]bool{}, kick: make(chan struct{}, 1)}
	end := s.loop(fd)
	fmt.Print("\033[?25h\033[?1049l")
	term.Restore(fd, old)

	if !end {
		fmt.Println("still connected; flywheel ride comes back to it, flywheel disconnect ends it")
		return nil
	}
	err = disconnect()
	if errors.Is(err, errNotConnected) {
		err = nil // the trainer went first; its ride is saved all the same
	}
	return errors.Join(err, s.export())
}

// export writes the rides this screen saw as one FIT file: more than one if
// the trainer dropped off and was reconnected.
func (s *rideScreen) export() error {
	if len(s.starts) == 0 {
		return nil
	}
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	var ids []int64
	for ms := range s.starts {
		var id int64
		err := db.QueryRow(`SELECT id FROM rides WHERE started_at = ? AND ended_at IS NOT NULL`, ms).Scan(&id)
		if err == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil // too short to keep
	}
	path, err := exportFIT(db, ids, "")
	if err != nil {
		return fmt.Errorf("write FIT file: %w", err)
	}
	fmt.Printf("FIT file: %s\n", path)
	return nil
}

// rideScreen is the dashboard's state between frames.
type rideScreen struct {
	goal   time.Duration
	opts   connectOpts
	starts map[int64]bool // start times (unix ms) of the rides seen

	st      *status
	lost    bool
	ftp     int // the rider's, for zones; 0 if unset
	maxHR   int
	window  time.Duration // how far back the graph goes
	hist    []float64     // power at every sample in the window
	times   []time.Time   // when, each as long as hist
	last    time.Time     // the sample hist ends on
	typed   string        // digits of a target being typed
	confirm bool          // asked whether to end the ride
	note    string        // the last error, until the next key
	rang    bool          // the bell for the goal has gone

	// The target the keys ask for. setter sends the latest one, so holding
	// an arrow doesn't queue a write per repeat.
	mu        sync.Mutex
	wantMode  string
	wantValue int
	dirty     bool
	setErr    error
	kick      chan struct{}
}

func (s *rideScreen) loop(fd int) (end bool) {
	keys := make(chan string, 16)
	go readKeys(keys)
	go s.setter()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()

	for {
		s.poll()
		w, h, err := term.GetSize(fd)
		if err != nil {
			w, h = 80, 24
		}
		var b strings.Builder
		b.WriteString("\033[H")
		for i, line := range renderRide(s.view(), w, h) {
			if i > 0 {
				b.WriteString("\r\n")
			}
			b.WriteString(line)
			b.WriteString("\033[K")
		}
		b.WriteString("\033[J")
		if !s.rang && s.goal > 0 && s.st != nil && s.st.Ride != nil && s.st.Ride.Moving >= s.goal {
			s.rang = true
			b.WriteString("\a")
		}
		os.Stdout.WriteString(b.String())

		select {
		case <-tick.C:
		case k, ok := <-keys:
			if !ok {
				return false // stdin closed: leave the trainer be
			}
			if done, end := s.key(k); done {
				return end
			}
		}
	}
}

func (s *rideScreen) poll() {
	if s.lost {
		return
	}
	st, err := call(request{Cmd: "status"})
	if err != nil {
		s.lost = true
		return
	}
	s.st = st
	if st.Ride == nil {
		return
	}
	s.starts[st.Ride.Start.UnixMilli()] = true
	if st.Updated.After(s.last) && st.Power != nil {
		s.last = st.Updated
		s.hist, s.times = append(s.hist, float64(*st.Power)), append(s.times, st.Updated)
		old := 0
		for st.Updated.Sub(s.times[old]) > s.window {
			old++
		}
		s.hist, s.times = s.hist[old:], s.times[old:]
	}
}

// target is what the keys work from: the pending target if there is one,
// else the trainer's.
func (s *rideScreen) target() (mode string, value int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirty {
		return s.wantMode, s.wantValue
	}
	if s.st != nil && s.st.Mode != "" {
		return s.st.Mode, s.st.Target
	}
	return s.wantMode, s.wantValue // what it was before a reconnect, if anything
}

func (s *rideScreen) set(mode string, value int) {
	s.mu.Lock()
	s.wantMode, s.wantValue, s.dirty = mode, value, true
	s.mu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *rideScreen) setter() {
	for range s.kick {
		s.mu.Lock()
		mode, value := s.wantMode, s.wantValue
		s.mu.Unlock()
		_, err := call(request{Cmd: "set", Mode: mode, Value: value})
		s.mu.Lock()
		if s.wantMode == mode && s.wantValue == value {
			s.dirty = false
		}
		s.setErr = err
		s.mu.Unlock()
	}
}

// nudge moves the target by small or big steps: watts in ERG, a fifth of
// that in percent otherwise. From nothing it starts ERG gently.
func (s *rideScreen) nudge(watts int) {
	mode, value := s.target()
	s.set(nudged(mode, value, watts))
}

// nudged is the target a step of that many watts leads to from the given
// one. The steps stop at rideMaxWatts; a target already above it stays.
func nudged(mode string, value, watts int) (string, int) {
	switch mode {
	case "":
		return modeERG, rideStartWatts
	case modeERG:
		next := max(0, value+watts)
		if watts > 0 {
			next = max(value, min(next, rideMaxWatts))
		}
		return mode, next
	}
	return mode, min(100, max(0, value+watts/5))
}

// key handles one key and reports whether to leave, and if so whether that
// ends the ride.
func (s *rideScreen) key(k string) (done, end bool) {
	s.note = ""
	if s.confirm {
		s.confirm = false
		return k == "y" || k == "Y" || k == "\r", true
	}
	switch k {
	case "q", "Q", "\x03":
		s.typed = ""
		if s.st == nil || s.st.Ride == nil || s.lost {
			return true, true // nothing to lose
		}
		s.confirm = true
	case "d", "D":
		return !s.lost, false
	case "r", "R":
		if s.lost {
			s.reconnect()
		}
	case " ", "p", "P":
		if !s.lost {
			if _, err := call(request{Cmd: "pause"}); err != nil {
				s.note = err.Error()
			}
		}
	case "up", "k":
		s.nudge(5)
	case "down", "j":
		s.nudge(-5)
	case "right", "l":
		s.nudge(25)
	case "left", "h":
		s.nudge(-25)
	case "\x7f", "\b":
		if s.typed != "" {
			s.typed = s.typed[:len(s.typed)-1]
		}
	case "esc":
		s.typed = ""
	case "\r", "w", "W", "%":
		if s.typed == "" {
			break
		}
		n, _ := strconv.Atoi(s.typed)
		s.typed = ""
		mode, _ := s.target()
		switch {
		case k == "%":
			mode = modeResistance
		case k != "\r" || mode == "":
			mode = modeERG
		}
		s.set(mode, n)
	default:
		if len(k) == 1 && k[0] >= '0' && k[0] <= '9' && len(s.typed) < 4 {
			s.typed += k
		}
	}
	return false, false
}

// reconnect starts a new background process after the trainer dropped off,
// and puts the target back. The ride so far is already saved; the rest
// becomes a second ride, which export joins to it.
func (s *rideScreen) reconnect() {
	fmt.Print("\033[H\033[J reconnecting…\r\n ")
	if err := connect(s.opts); err != nil {
		s.note = err.Error()
		return
	}
	s.lost = false
	if mode, value := s.target(); mode != "" {
		s.set(mode, value)
	}
}

func (s *rideScreen) view() rideView {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := rideView{ftp: s.ftp, maxHR: s.maxHR, st: s.st, lost: s.lost, goal: s.goal, hist: s.hist, typed: s.typed, confirm: s.confirm, note: s.note, now: time.Now()}
	if s.dirty {
		v.pending, v.wantMode, v.wantValue = true, s.wantMode, s.wantValue
	}
	if v.note == "" && s.setErr != nil {
		v.note = s.setErr.Error()
	}
	return v
}

// readKeys turns stdin into keys: printable ones as themselves, the arrows
// by name. A terminal sends an arrow's escape sequence in one write, so a
// lone escape byte is the key.
func readKeys(out chan<- string) {
	defer close(out)
	buf := make([]byte, 64)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return
		}
		for _, k := range parseKeys(buf[:n]) {
			out <- k
		}
	}
}

func parseKeys(b []byte) []string {
	var keys []string
	for i := 0; i < len(b); i++ {
		if b[i] != 0x1b {
			keys = append(keys, string(b[i]))
			continue
		}
		if i+2 < len(b) && (b[i+1] == '[' || b[i+1] == 'O') {
			j := i + 2
			for j < len(b)-1 && (b[j] < 0x40 || b[j] > 0x7e) {
				j++ // parameters, as in a shifted arrow's ESC [ 1 ; 2 A
			}
			if name, ok := map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left"}[b[j]]; ok {
				keys = append(keys, name)
			}
			i = j
			continue
		}
		keys = append(keys, "esc")
	}
	return keys
}

// rideView is everything one frame shows.
type rideView struct {
	st      *status
	lost    bool
	goal    time.Duration
	hist    []float64
	typed   string
	confirm bool
	note    string
	now     time.Time
	ftp     int // W, 0 if unknown
	maxHR   int // bpm, likewise

	pending   bool // a target is on its way to the trainer
	wantMode  string
	wantValue int
}

// The palette is forj's Anvil theme: cold steel for structure, forge heat
// only for what's live or asks for action, and the data colours forj plots
// the same figures in.
const (
	cReset  = "\033[0m"
	cBold   = "\033[1m"
	cText   = "\033[38;2;228;236;241m" // --text
	cDim    = "\033[38;2;129;149;164m" // --muted
	cSteel  = "\033[38;2;154;187;211m" // --steel-5
	cTrack  = "\033[38;2;46;75;96m"    // --steel-3
	cHeat   = "\033[38;2;254;146;0m"   // --accent, molten
	cPower  = "\033[38;2;169;112;255m" // --viz-power
	cGreen  = "\033[38;2;20;171;125m"  // --viz-hrv, the sync indicator's good
	cYellow = "\033[38;2;232;193;74m"  // --viz-risk-warn
	cRed    = "\033[38;2;224;52;79m"   // --viz-risk-bad
)

// bigDigits are 3 by 5 pixels; a pixel is drawn two columns wide.
var bigDigits = [10][5]string{
	{"###", "# #", "# #", "# #", "###"},
	{" # ", "## ", " # ", " # ", "###"},
	{"###", "  #", "###", "#  ", "###"},
	{"###", "  #", "###", "  #", "###"},
	{"# #", "# #", "###", "  #", "  #"},
	{"###", "#  ", "###", "  #", "###"},
	{"###", "#  ", "###", "# #", "###"},
	{"###", "  #", "  #", "  #", "  #"},
	{"###", "# #", "###", "# #", "###"},
	{"###", "# #", "###", "  #", "###"},
}

// big draws n in large digits: five rows of equal width.
func big(n int) [5]string {
	var rows [5]string
	for i, d := range strconv.Itoa(max(n, 0)) {
		for r := range rows {
			if i > 0 {
				rows[r] += "  "
			}
			for _, px := range bigDigits[d-'0'][r] {
				if px == '#' {
					rows[r] += "██"
				} else {
					rows[r] += "  "
				}
			}
		}
	}
	return rows
}

// visible is how many columns s takes, colour codes aside.
func visible(s string) int {
	n, esc := 0, false
	for _, r := range s {
		switch {
		case esc:
			esc = r != 'm'
		case r == 0x1b:
			esc = true
		default:
			n++
		}
	}
	return n
}

// spread puts left and right at the two ends of a line w wide.
func spread(left, right string, w int) string {
	return left + strings.Repeat(" ", max(1, w-visible(left)-visible(right))) + right
}

// bar is a progress bar w wide, frac full.
func bar(frac float64, w int, colour string) string {
	full := int(math.Round(min(max(frac, 0), 1) * float64(w)))
	return colour + strings.Repeat("━", full) + cTrack + strings.Repeat("━", w-full) + cReset
}

// graph draws values as columns of blocks, w wide and rows tall, from floor
// at the bottom to top. More values than columns are averaged into them.
func graph(values []float64, w, rows int, floor, top float64, colour string) []string {
	cols := make([]float64, min(w, len(values)))
	for i := range cols {
		lo, hi := i*len(values)/len(cols), (i+1)*len(values)/len(cols)
		var sum float64
		for _, v := range values[lo:hi] {
			sum += v
		}
		cols[i] = sum / float64(hi-lo)
	}
	const blocks = " ▁▂▃▄▅▆▇█"
	out := make([]string, rows)
	for r := range out {
		var b strings.Builder
		b.WriteString(colour)
		for _, v := range cols {
			// Eighths of a row filled in this row, counting from the bottom.
			eighths := int(math.Round((v-floor)/(top-floor)*float64(rows*8))) - (rows-1-r)*8
			b.WriteString(string([]rune(blocks)[min(max(eighths, 0), 8)]))
		}
		b.WriteString(cReset)
		out[r] = b.String()
	}
	return out
}

// renderRide lays the dashboard out for a terminal of w by h: the full one
// if it fits, else two lines of the essentials.
func renderRide(v rideView, w, h int) []string {
	if v.st == nil {
		return []string{truncate(" "+cDim+"waiting for the trainer…"+cReset, w)}
	}
	st := v.st
	live := fresh(st) && !v.lost
	power, cadence, speed := 0, 0.0, 0.0
	if live {
		if st.Power != nil {
			power = int(*st.Power)
		}
		if st.Cadence != nil {
			cadence = *st.Cadence
		}
		if st.Speed != nil {
			speed = *st.Speed
		}
	}
	var ride rideSummary
	if st.Ride != nil {
		ride = *st.Ride
	}

	mode, target := st.Mode, st.Target
	if v.pending {
		mode, target = v.wantMode, v.wantValue
	}
	unit := "W"
	if mode == modeResistance {
		unit = "%"
	}

	// The power wears its zone's colour, or forj's power purple without an
	// FTP to tell zones by.
	pc, zoneNote := cPower, ""
	if z, ok := powerZone(power, v.ftp); ok {
		pc = z.ansi()
		zoneNote = pc + fmt.Sprintf(" Z%d ", z.N) + cDim + z.Name + cReset
	}
	if power == 0 {
		pc = cDim
	}

	chip := cDim + "no target: ↑ starts ERG" + cReset
	switch mode {
	case modeERG:
		chip = cBold + cSteel + fmt.Sprintf("ERG %d W", target) + cReset
	case modeResistance:
		chip = cBold + cSteel + fmt.Sprintf("resistance %d%%", target) + cReset
	}
	if v.pending {
		chip += cHeat + " …" + cReset
	}

	state := cGreen + "● " + cDim + st.Trainer + cReset
	switch {
	case v.lost:
		state = cRed + "● lost the trainer" + cReset
	case !live:
		state = cRed + "● no data" + cReset
	case st.Ride == nil:
		state = cDim + "pedal to start" + cReset
	case st.Paused:
		state = cHeat + "‖ paused" + cDim + "  space rides on" + cReset
	case power == 0 && speed > coastStop*3.6:
		state = cDim + "coasting" + cReset
	case power == 0:
		state = cYellow + "■ stopped" + cReset
	}
	if st.Click == "connected" {
		state = cSteel + "◆ " + cReset + state
	}
	// With a strap asked for, the heart rate: blank while there's no reading.
	bpm := ""
	if st.Heart != "" {
		bpm = cDim + " -- bpm" + cReset
		if st.HeartRate != nil {
			hc := "\033[38;2;250;65;96m" // --viz-hr, until there's a zone to say more
			zn := ""
			if z, ok := hrZone(*st.HeartRate, v.maxHR); ok {
				hc, zn = z.ansi(), fmt.Sprintf(" Z%d", z.N)
			}
			bpm = hc + fmt.Sprintf("%3d", *st.HeartRate) + cDim + " bpm" + hc + zn + cReset
		}
	}

	clockLine := func(width int) string {
		if v.goal <= 0 {
			return cBold + cText + clock(ride.Moving) + cReset
		}
		left := cBold + cText + clock(ride.Moving) + cReset
		right := cDim + clock(v.goal-ride.Moving) + " to go" + cReset
		colour := cHeat // the one live thing on the screen
		if ride.Moving >= v.goal {
			colour = cGreen
			right = cGreen + "done, +" + clock(ride.Moving-v.goal) + cReset
		}
		return left + " " + bar(float64(ride.Moving)/float64(v.goal), max(4, width-visible(left)-visible(right)-2), colour) + " " + right
	}

	foot := cDim + "↑↓ 5 " + unit + "  ←→ 25  150⏎  space pause  q end  d detach" + cReset
	switch {
	case v.confirm:
		foot = cYellow + "end the ride and save it?  y / n" + cReset
	case v.lost:
		foot = cYellow + "r reconnect   q finish with what's saved" + cReset
	case v.typed != "":
		foot = cText + "set " + cBold + v.typed + cReset + cDim + "▏ ⏎ in this mode, w watts, % resistance, esc" + cReset
	case v.note != "":
		foot = cRed + v.note + cReset
	}

	inner := min(w-2, 56)
	var lines []string
	// Both clocks, and what the difference went to.
	times := cDim + "no ride yet" + cReset
	if st.Ride != nil {
		elapsed := ride.Duration
		if !ride.Start.IsZero() {
			elapsed = v.now.Sub(ride.Start)
		}
		times = cDim + "moving " + cText + clock(ride.Moving) + cDim + "  elapsed " + cText + clock(elapsed) + cReset
		if off := elapsed - ride.Moving; off >= time.Second {
			times += cDim + "  stopped " + clock(off) + cReset
		}
	}

	if w < 38 || h < 12 {
		// Compact: what you'd glance at, in as many lines as there are.
		right := cText + fmt.Sprintf("%.0f rpm  %.1f km/h", cadence, speed) + cReset
		if bpm != "" {
			right = bpm + "  " + cText + fmt.Sprintf("%.0f rpm", cadence) + cReset
		}
		lines = append(lines, spread(pc+cBold+fmt.Sprintf("%d W", power)+cReset+"  "+chip, right, inner))
		if h >= 2 {
			lines = append(lines, clockLine(inner))
		}
		if h >= 3 {
			lines = append(lines, spread(cText+fmt.Sprintf("%.1f km  avg %.0f W  %.0f kJ", ride.DistanceKM, ride.AvgPower, ride.EnergyKJ)+cReset, state, inner))
		}
		if h >= 4 {
			lines = append(lines, foot)
		}
	} else {
		lines = append(lines, spread(chip, state, inner), "")
		side := [5]string{
			cText + fmt.Sprintf("%3.0f", cadence) + cDim + " rpm" + cReset,
			cText + fmt.Sprintf("%4.1f", speed) + cDim + " km/h" + cReset,
			cText + fmt.Sprintf("%.2f", ride.DistanceKM) + cDim + " km" + cReset,
			cText + fmt.Sprintf("%.0f", ride.AvgPower) + cDim + " W avg" + cReset,
			cText + fmt.Sprintf("%.0f", ride.EnergyKJ) + cDim + " kJ" + cReset,
		}
		if bpm != "" {
			// Five rows next to the digits: the heart rate takes the work's.
			side = [5]string{bpm, side[0], side[1], side[2], side[3]}
		}
		for r, row := range big(power) {
			left := pc + row + cReset
			if r == 4 {
				left += cDim + " W" + cReset + zoneNote
			}
			lines = append(lines, spread(left, side[r], inner))
		}
		lines = append(lines, "")
		if rows := min(h-12, 4); rows > 0 && len(v.hist) > 0 {
			// Half the average is the floor, so a steady effort's small
			// moves show; a stop still drops to nothing.
			var sum, top float64
			for _, p := range v.hist {
				sum += p
				top = max(top, p)
			}
			floor := sum / float64(len(v.hist)) / 2
			lines = append(lines, graph(v.hist, inner, rows, floor, max(top, floor+50), cPower)...)
		}
		lines = append(lines, clockLine(inner), times, foot)
	}

	pad := strings.Repeat(" ", max(0, (w-inner)/2))
	for i, l := range lines {
		lines[i] = pad + truncate(l, w-len(pad))
	}
	return lines[:min(len(lines), h)]
}

// truncate cuts s to w columns, leaving colour codes whole.
func truncate(s string, w int) string {
	if visible(s) <= w {
		return s
	}
	var b strings.Builder
	n, esc := 0, false
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case esc:
			esc = r != 'm'
		case r == 0x1b:
			esc = true
		case n == w:
			return b.String() + cReset
		default:
			n++
		}
		b.WriteString(s[:size])
		s = s[size:]
	}
	return b.String()
}
