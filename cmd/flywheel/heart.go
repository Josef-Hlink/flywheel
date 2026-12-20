package main

import (
	"fmt"
	"sync"
	"time"

	"tinygo.org/x/bluetooth"
)

// Heart rate from a Bluetooth strap: the standard Heart Rate service, which
// about every strap and many watches speak.

// heart holds the link to the strap and its latest reading.
type heart struct {
	*companion

	mu  sync.Mutex
	bpm int
	at  time.Time
}

func newHeart(seek *seeker) *heart {
	h := &heart{}
	h.companion = newCompanion("heart", seek,
		func(r bluetooth.ScanResult) bool { return r.HasServiceUUID(bluetooth.ServiceUUIDHeartRate) },
		h.subscribe)
	return h
}

func (h *heart) subscribe(dev bluetooth.Device) error {
	svcs, err := dev.DiscoverServices([]bluetooth.UUID{bluetooth.ServiceUUIDHeartRate})
	if err != nil {
		return fmt.Errorf("discover service: %w", err)
	}
	chars, err := svcs[0].DiscoverCharacteristics([]bluetooth.UUID{bluetooth.CharacteristicUUIDHeartRateMeasurement})
	if err != nil {
		return fmt.Errorf("discover characteristic: %w", err)
	}
	err = chars[0].EnableNotifications(func(b []byte) {
		bpm, ok := parseHeartRate(b)
		if !ok {
			return
		}
		h.mu.Lock()
		h.bpm, h.at = bpm, time.Now()
		h.mu.Unlock()
	})
	if err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	return nil
}

// latest is the heart rate now, or nil without a recent reading. A strap
// reports about once a second, and 0 while it has no skin contact.
func (h *heart) latest() *int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.bpm == 0 || time.Since(h.at) > 5*time.Second {
		return nil
	}
	bpm := h.bpm
	return &bpm
}

// parseHeartRate reads a Heart Rate Measurement: a flags byte, then the
// rate in one byte or, with the first flag set, two.
func parseHeartRate(b []byte) (bpm int, ok bool) {
	switch {
	case len(b) >= 3 && b[0]&1 == 1:
		return int(b[1]) | int(b[2])<<8, true
	case len(b) >= 2 && b[0]&1 == 0:
		return int(b[1]), true
	}
	return 0, false
}
