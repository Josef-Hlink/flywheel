package main

import (
	"fmt"
	"log"
	"sync"
	"time"

	"tinygo.org/x/bluetooth"
)

// Companions are the devices next to the trainer that come and go during a
// ride: the Click pod, which sleeps when left alone, and a heart rate strap.
// Losing one never ends the session.

// seeker runs the adapter's one scan for every companion being looked for.
type seeker struct {
	adapter *bluetooth.Adapter

	mu       sync.Mutex
	cond     *sync.Cond
	wants    map[*want]struct{}
	linking  int  // finds that matched and are still connecting
	scanning bool // the scan is running
}

type want struct {
	match func(bluetooth.ScanResult) bool
	found chan bluetooth.Address
}

func newSeeker(adapter *bluetooth.Adapter) *seeker {
	s := &seeker{adapter: adapter, wants: map[*want]struct{}{}}
	s.cond = sync.NewCond(&s.mu)
	go s.loop()
	return s
}

// find blocks until a device that match accepts advertises, however long
// that takes. The scan then stays off until the caller calls done, so that
// connecting doesn't compete with it.
func (s *seeker) find(match func(bluetooth.ScanResult) bool) (addr bluetooth.Address, done func()) {
	w := &want{match: match, found: make(chan bluetooth.Address, 1)}
	s.mu.Lock()
	s.wants[w] = struct{}{}
	restart := s.scanning
	s.cond.Broadcast()
	s.mu.Unlock()
	if restart {
		// A scan reports a device once, and it may have reported this one
		// before anyone wanted it: start over.
		s.adapter.StopScan()
	}

	addr = <-w.found
	return addr, sync.OnceFunc(func() {
		s.mu.Lock()
		s.linking--
		s.cond.Broadcast()
		s.mu.Unlock()
	})
}

func (s *seeker) loop() {
	for {
		s.mu.Lock()
		for len(s.wants) == 0 || s.linking > 0 {
			s.cond.Wait()
		}
		s.scanning = true
		s.mu.Unlock()

		err := s.adapter.Scan(func(a *bluetooth.Adapter, r bluetooth.ScanResult) {
			s.mu.Lock()
			hit := false
			for w := range s.wants {
				if w.match(r) {
					delete(s.wants, w)
					s.linking++
					w.found <- r.Address
					hit = true
				}
			}
			s.mu.Unlock()
			if hit {
				a.StopScan()
			}
		})

		s.mu.Lock()
		s.scanning = false
		s.mu.Unlock()
		if err != nil {
			log.Printf("scan: %v", err)
			time.Sleep(5 * time.Second)
		}
	}
}

// companion keeps looking for one device and holds the link to it while
// it's there.
type companion struct {
	name  string // for the log
	seek  *seeker
	match func(bluetooth.ScanResult) bool
	setup func(bluetooth.Device) error // subscribes, once connected
	gone  chan struct{}                // the device disconnected

	mu    sync.Mutex
	addr  string // of the device being connected or connected, else ""
	dev   *bluetooth.Device
	state string // searching or connected
	quit  bool
}

func newCompanion(name string, seek *seeker, match func(bluetooth.ScanResult) bool, setup func(bluetooth.Device) error) *companion {
	return &companion{name: name, seek: seek, match: match, setup: setup, gone: make(chan struct{}, 1), state: "searching"}
}

func (c *companion) status() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// disconnected is for the adapter's connection handler: it reports whether
// addr was this device, and if so wakes run to look for it again.
func (c *companion) disconnected(addr string) bool {
	c.mu.Lock()
	ours := c.addr != "" && c.addr == addr
	c.mu.Unlock()
	if ours {
		select {
		case c.gone <- struct{}{}:
		default:
		}
	}
	return ours
}

// run finds the device, connects and waits for it to drop off again, for as
// long as the process lives.
func (c *companion) run() {
	for {
		addr, done := c.seek.find(c.match)
		c.mu.Lock()
		if c.quit {
			c.mu.Unlock()
			done()
			return
		}
		c.addr = addr.String()
		c.mu.Unlock()
		for len(c.gone) > 0 {
			<-c.gone
		}

		dev, err := c.connect(addr)
		done()
		if err != nil {
			log.Printf("%s: %v", c.name, err)
			c.mu.Lock()
			c.addr = ""
			c.mu.Unlock()
			time.Sleep(2 * time.Second)
			continue
		}
		c.mu.Lock()
		c.dev, c.state = dev, "connected"
		quit := c.quit
		c.mu.Unlock()
		if quit {
			dev.Disconnect()
			return
		}
		log.Printf("%s: connected at %s", c.name, addr.String())

		<-c.gone
		c.mu.Lock()
		c.addr, c.dev, c.state = "", nil, "searching"
		quit = c.quit
		c.mu.Unlock()
		if quit {
			return
		}
		log.Printf("%s: disconnected; looking for it again", c.name)
	}
}

func (c *companion) connect(addr bluetooth.Address) (*bluetooth.Device, error) {
	dev, err := c.seek.adapter.Connect(addr, bluetooth.ConnectionParams{})
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if err := c.setup(dev); err != nil {
		dev.Disconnect()
		return nil, err
	}
	return &dev, nil
}

// close drops the link for good. BlueZ would otherwise keep it up after the
// process has gone.
func (c *companion) close() {
	c.mu.Lock()
	c.quit = true
	dev := c.dev
	c.mu.Unlock()
	if dev != nil {
		dev.Disconnect()
	}
}
