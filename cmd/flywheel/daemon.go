package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"tinygo.org/x/bluetooth"
)

// daemon holds the BLE link to the trainer and serves the unix socket. The
// trainer only follows targets while connected, and reconnecting takes
// seconds, so this outlives the commands that talk to it.
type daemon struct {
	t      *trainer
	idle   time.Duration
	power  valueRange
	resist *valueRange // nil if the trainer doesn't report one
	quit   chan string
	db     *sql.DB
	rec    *recorder
	rider  rider

	click    *click // nil unless asked for
	heart    *heart // nil unless asked for
	clickMax int    // the buttons' ERG ceiling, W

	// ctl serialises control point use. BLE callbacks never take it: they
	// run on the CoreBluetooth delegate, which also delivers the control
	// point responses that a ctl holder waits for.
	ctl      sync.Mutex
	started  bool
	released bool // control handed back via reset

	mu      sync.Mutex // guards the fields below; held only briefly
	mode    string
	target  int
	paused  bool
	last    map[string]int // the latest target of each mode
	bike    bikeData
	watts   float64 // last reported power, held while a notification lacks it
	road    float64 // m/s on the road model
	updated time.Time
	active  time.Time // last pedalling or set
	since   time.Time
}

// serveDaemon is the hidden subcommand connect spawns. It reports success or
// failure on fd 3, then keeps running until disconnect, idle or signal.
func serveDaemon(args []string) error {
	fs := flag.NewFlagSet("_daemon", flag.ExitOnError)
	name := fs.String("n", "", "trainer name")
	scanFor := fs.Duration("t", 10*time.Second, "how long to scan")
	idle := fs.Duration("idle", 5*time.Minute, "disconnect after this long without pedalling")
	useClick := fs.Bool("click", false, "take target changes from a Zwift Click v2 pod")
	clickMax := fs.Int("click-max", defaultClickMax, "the highest ERG target the pod's buttons go to, W")
	useHR := fs.Bool("hr", false, "record heart rate from a Bluetooth strap")
	fs.Parse(args)

	log.SetFlags(log.LstdFlags)
	ready := os.NewFile(3, "ready")
	d := &daemon{idle: *idle, quit: make(chan string, 1), last: map[string]int{}, clickMax: *clickMax}
	ln, err := d.start(*name, *scanFor, *useClick, *useHR)
	if err != nil {
		fmt.Fprintf(ready, "error %v\n", err)
		ready.Close()
		return err
	}
	fmt.Fprintf(ready, "ok %s\n", d.t.name)
	ready.Close()
	return d.run(ln)
}

func (d *daemon) start(name string, scanFor time.Duration, useClick, useHR bool) (_ net.Listener, err error) {
	// Before scanning, so a broken database fails connect, not the ride.
	if d.db, err = openDB(); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			d.db.Close()
		}
	}()
	if d.rider, err = loadRider(); err != nil {
		log.Printf("ignoring rider settings: %v", err)
	}
	if err := resummarize(d.db, d.rider.weight(), true); err != nil {
		log.Printf("recover rides: %v", err)
	}

	addr := ""
	if name == "" {
		saved, err := loadTrainer()
		if err != nil {
			log.Printf("ignoring saved trainer: %v", err)
		}
		name, addr = saved.Name, saved.Address
	}

	adapter := bluetooth.DefaultAdapter
	if err := adapter.Enable(); err != nil {
		return nil, fmt.Errorf("enable bluetooth: %w", err)
	}
	if useClick || useHR {
		seek := newSeeker(adapter)
		if useClick {
			d.click = newClick(seek)
		}
		if useHR {
			d.heart = newHeart(seek)
		}
	}
	adapter.SetConnectionStateHandler(func(dev bluetooth.Device, s bluetooth.ConnectionState) {
		if s.Connected {
			return
		}
		// The pod sleeps and wakes as it likes, and a strap may drop off;
		// only the trainer going ends the session.
		if d.click != nil && d.click.disconnected(dev.Address.String()) {
			return
		}
		if d.heart != nil && d.heart.disconnected(dev.Address.String()) {
			return
		}
		d.stop(fmt.Sprintf("trainer disconnected (%v)", s.Err))
	})

	c, err := findTrainer(adapter, name, addr, scanFor)
	if err != nil {
		return nil, err
	}
	log.Printf("connecting to %s", c)
	t, err := connectTrainer(adapter, c)
	if err != nil {
		return nil, err
	}
	d.t = t
	d.rec = newRecorder(d.db, c.name, d.rider.weight())
	defer func() {
		if err != nil {
			t.close()
		}
	}()

	if b, err := t.read(bluetooth.CharacteristicUUIDSupportedPowerRange); err == nil {
		d.power, err = parseRange(b)
		if err != nil {
			return nil, err
		}
	} else {
		d.power = valueRange{Min: 0, Max: 2000, Step: 1}
		log.Printf("assuming power range 0-2000 W: %v", err)
	}
	if b, err := t.read(bluetooth.CharacteristicUUIDSupportedResistanceLevelRange); err == nil {
		r, err := parseRange(b)
		if err != nil {
			return nil, err
		}
		d.resist = &r
	}

	if _, err := t.control(opRequestControl); err != nil {
		return nil, err
	}

	if err := t.subscribe(bluetooth.CharacteristicUUIDIndoorBikeData, d.onBikeData); err != nil {
		return nil, err
	}
	if t.has(bluetooth.CharacteristicUUIDFitnessMachineStatus) {
		err := t.subscribe(bluetooth.CharacteristicUUIDFitnessMachineStatus, func(b []byte) {
			log.Printf("status: %s [% x]", parseStatus(b), b)
			if len(b) > 0 && b[0] == 0xFF {
				d.stop("another app took control of the trainer")
			}
		})
		if err != nil {
			log.Print(err)
		}
	}

	if err := saveTrainer(savedTrainer{Name: c.name, Address: c.addr.String()}); err != nil {
		log.Printf("remember trainer: %v", err)
	}

	sock := socketPath()
	os.Remove(sock) // connect already checked nobody answers on it
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}

	now := time.Now()
	d.since, d.active = now, now
	log.Printf("connected to %s, power %d-%d W, idle timeout %s, rider %g kg", c.name, d.power.Min, d.power.Max, d.idle, d.rider.weight())
	// Only now: the adapter runs one scan at a time, and the trainer's came
	// first.
	if d.click != nil {
		go d.click.run()
		go d.followClick()
		log.Printf("click: looking for the pod, buttons go up to %d W", d.clickMax)
	}
	if d.heart != nil {
		go d.heart.run()
		log.Print("heart: looking for a strap")
	}
	return ln, nil
}

// pauseWatts is what ERG holds while paused, if the target is above it.
const pauseWatts = 50

// stop asks run to shut down. Safe from BLE callbacks: it never blocks.
func (d *daemon) stop(reason string) {
	select {
	case d.quit <- reason:
	default:
	}
}

// followClick turns the pod's button presses into targets.
func (d *daemon) followClick() {
	for btn := range d.click.presses {
		d.mu.Lock()
		mode, value, ok := clickTarget(btn, d.mode, d.target, d.last, min(d.clickMax, int(d.power.Max)))
		d.mu.Unlock()
		if !ok {
			log.Printf("click: %s changes nothing", btn)
			continue
		}
		if _, err := d.handle(request{Cmd: "set", Mode: mode, Value: value}); err != nil {
			log.Printf("click: %s: %v", btn, err)
			continue
		}
		log.Printf("click: %s", btn)
	}
}

func (d *daemon) onBikeData(b []byte) {
	bd, err := parseBikeData(b)
	if err != nil {
		log.Print(err)
		return
	}
	s := sample{T: time.Now(), Power: bd.Power, Cadence: bd.Cadence, Speed: bd.Speed}
	if d.heart != nil {
		s.HeartRate = d.heart.latest()
	}
	d.mu.Lock()
	if !d.updated.IsZero() {
		d.road = roadStep(d.road, d.watts, d.rider.weight(), min(s.T.Sub(d.updated), maxGap))
	}
	if d.paused {
		d.road = 0 // the bike stands still for as long as the clock does
	}
	s.rolling = d.road > coastStop
	if bd.Power != nil {
		d.watts = float64(*bd.Power)
	}
	d.bike, d.updated = bd, s.T
	if s.pedalling() {
		d.active = s.T
	}
	s.Mode, s.Target = d.mode, d.target
	d.mu.Unlock()
	d.rec.add(s)
}

func (d *daemon) run(ln net.Listener) error {
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go d.serve(conn)
		}
	}()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()

	var reason string
	for reason == "" {
		select {
		case reason = <-d.quit:
		case s := <-sigs:
			reason = "got " + s.String()
		case <-tick.C:
			if err := d.rec.flush(); err != nil {
				log.Printf("save ride: %v", err)
			}
			d.mu.Lock()
			quiet := time.Since(d.active)
			d.mu.Unlock()
			if quiet > d.idle {
				reason = fmt.Sprintf("no pedalling for %s", d.idle)
			}
		}
	}

	log.Printf("shutting down: %s", reason)
	ln.Close()
	os.Remove(socketPath())
	// A no-op if disconnect already saved it, and a retry if it failed.
	if _, err := d.rec.finish(); err != nil {
		log.Print(err)
	}
	defer d.db.Close()
	if d.click != nil {
		d.click.close()
	}
	if d.heart != nil {
		d.heart.close()
	}
	d.ctl.Lock()
	if !d.released {
		if ok, _ := d.t.dev.Connected(); ok {
			if _, err := d.t.control(opReset); err != nil {
				log.Printf("reset: %v", err)
			}
		}
	}
	d.t.close()
	return nil
}

func (d *daemon) serve(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	var req request
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return
	}
	st, err := d.handle(req)
	resp := response{Status: st}
	if err != nil {
		resp.Error = err.Error()
	}
	json.NewEncoder(conn).Encode(resp)
	if req.Cmd == "disconnect" {
		d.stop("disconnect requested")
	}
}

func (d *daemon) handle(req request) (*status, error) {
	switch req.Cmd {
	case "status":
		return d.status(), nil

	case "set":
		var frame []byte
		switch req.Mode {
		case modeERG:
			if req.Value < int(d.power.Min) || req.Value > int(d.power.Max) {
				return nil, fmt.Errorf("%d W is outside the trainer's %d-%d W", req.Value, d.power.Min, d.power.Max)
			}
			frame = encodePower(int16(req.Value))
		case modeResistance:
			if d.resist == nil {
				return nil, errors.New("this trainer doesn't report a resistance range")
			}
			if req.Value < 0 || req.Value > 100 {
				return nil, fmt.Errorf("%d%% is outside 0-100%%", req.Value)
			}
			frame = encodeResistance(d.resist.fromPercent(req.Value))
		default:
			return nil, fmt.Errorf("unknown mode %q", req.Mode)
		}

		d.ctl.Lock()
		defer d.ctl.Unlock()
		if d.released {
			return nil, errors.New("disconnecting")
		}
		if !d.started {
			if _, err := d.t.control(opStartResume); err != nil {
				return nil, err
			}
			d.started = true
		}
		if _, err := d.t.control(frame...); err != nil {
			return nil, err
		}
		log.Printf("set %s %d", req.Mode, req.Value)
		d.mu.Lock()
		d.mode, d.target, d.active = req.Mode, req.Value, time.Now()
		d.last[req.Mode] = req.Value
		d.paused = false // the target just sent is the real one again
		d.mu.Unlock()
		d.rec.pause(false)
		return d.status(), nil

	case "pause":
		d.ctl.Lock()
		defer d.ctl.Unlock()
		if d.released {
			return nil, errors.New("disconnecting")
		}
		d.mu.Lock()
		on, mode, target := !d.paused, d.mode, d.target
		d.mu.Unlock()
		// ERG would hold its watts against the first strokes after a stop;
		// a pause eases it, and the way back restores it.
		if mode == modeERG && d.started {
			watts := target
			if on {
				watts = max(min(target, pauseWatts), int(d.power.Min))
			}
			if _, err := d.t.control(encodePower(int16(watts))...); err != nil {
				return nil, err
			}
		}
		log.Printf("paused: %t", on)
		d.mu.Lock()
		d.paused, d.active = on, time.Now()
		if on {
			d.road = 0
		}
		d.mu.Unlock()
		d.rec.pause(on)
		return d.status(), nil

	case "disconnect":
		d.ctl.Lock()
		defer d.ctl.Unlock()
		if !d.released {
			if _, err := d.t.control(opReset); err != nil {
				log.Printf("reset: %v", err)
			}
			d.released = true
		}
		st := d.status()
		var err error
		if st.Ride, err = d.rec.finish(); err != nil {
			log.Print(err)
		}
		return st, err
	}
	return nil, fmt.Errorf("unknown command %q", req.Cmd)
}

func (d *daemon) status() *status {
	ride := d.rec.live()
	d.mu.Lock()
	defer d.mu.Unlock()
	speed := d.road * 3.6
	pod := ""
	if d.click != nil {
		pod = d.click.status()
	}
	st := &status{
		Paused:  d.paused,
		Click:   pod,
		Ride:    ride,
		Trainer: d.t.name,
		Since:   d.since,
		Mode:    d.mode,
		Target:  d.target,
		Power:   d.bike.Power,
		Cadence: d.bike.Cadence,
		Speed:   &speed,
		Updated: d.updated,
		Idle:    d.idle,
	}
	if d.heart != nil {
		st.Heart, st.HeartRate = d.heart.status(), d.heart.latest()
	}
	return st
}
