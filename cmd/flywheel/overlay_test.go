package main

import (
	"testing"
	"time"
)

func TestOverlayCells(t *testing.T) {
	power, cadence, speed := int16(201), 92.4, 33.94
	tests := []struct {
		name string
		st   status
		want []string
	}{
		{"nothing yet", status{}, []string{"–", "–", "–", "–", "–", "–"}},
		{
			"riding in ERG",
			status{
				Mode: modeERG, Target: 200, Power: &power, Cadence: &cadence, Speed: &speed, Updated: time.Now(),
				Ride: &rideSummary{Moving: 754 * time.Second, DistanceKM: 7.26},
			},
			[]string{"201", "92", "33.9", "200", "12:34", "7.3"},
		},
		{
			"stale data keeps the target and the ride",
			status{
				Mode: modeResistance, Target: 30, Power: &power, Cadence: &cadence, Speed: &speed,
				Updated: time.Now().Add(-time.Minute),
				Ride:    &rideSummary{Moving: 65 * time.Second, DistanceKM: 0.5},
			},
			[]string{"–", "–", "–", "30%", "1:05", "0.5"},
		},
	}
	for _, tt := range tests {
		cells := overlayCells(&tt.st, 0)
		if len(cells) != len(tt.want) {
			t.Fatalf("%s: %d cells, want %d", tt.name, len(cells), len(tt.want))
		}
		for i, c := range cells {
			if c.value != tt.want[i] {
				t.Errorf("%s: cell %d (%s) = %q, want %q", tt.name, i, c.label, c.value, tt.want[i])
			}
		}
	}
}

func TestOverlayHeartRate(t *testing.T) {
	bpm := 142
	cells := overlayCells(&status{Heart: "connected", HeartRate: &bpm}, 0)
	if len(cells) != 7 || cells[1].label != "BPM" || cells[1].value != "142" {
		t.Errorf("cells with a strap: %v", cells)
	}
	if cells := overlayCells(&status{Heart: "searching"}, 0); cells[1].label != "BPM" || cells[1].value != overlayBlank {
		t.Errorf("cells while looking for the strap: %v", cells)
	}
}

func TestOverlayHistory(t *testing.T) {
	var h overlayHistory
	// Samples dated from now on count as fresh whenever the test runs.
	start := time.Now()
	var cells []overlayCell
	// A sample a second for a minute longer than the window, each seen
	// twice as the overlay polls faster than the trainer reports. The strap
	// joins after ten seconds.
	for i := range int(overlayWindow/time.Second) + 60 {
		power, cadence, bpm := int16(100+i%50), 90.0, 140
		st := status{Power: &power, Cadence: &cadence, Updated: start.Add(time.Duration(i) * time.Second), Heart: "searching"}
		if i >= 10 {
			st.Heart, st.HeartRate = "connected", &bpm
		}
		for range 2 {
			cells = overlayCells(&st, 0)
			h.add(&st, cells)
		}
	}
	want := int(overlayWindow/time.Second) + 1
	for _, c := range cells {
		switch {
		case c.span == 0 && c.graph != nil:
			t.Errorf("%s has a graph", c.label)
		case c.label == "KM/H" && c.graph != nil:
			t.Errorf("a graph of %d speeds without one reading", len(c.graph))
		case c.span > 0 && c.label != "KM/H" && len(c.graph) != want:
			t.Errorf("%s: %d readings, want the window's %d", c.label, len(c.graph), want)
		}
	}

	// A strap that joins late starts its graph level with the others.
	h = overlayHistory{}
	for i := range 20 {
		power, bpm := int16(150), 120+i
		st := status{Power: &power, Updated: start.Add(time.Duration(i) * time.Second), Heart: "searching"}
		if i >= 10 {
			st.HeartRate = &bpm
		}
		cells = overlayCells(&st, 0)
		h.add(&st, cells)
	}
	if g := cells[1].graph; len(g) != 20 || g[0] != 130 || g[19] != 139 {
		t.Errorf("late strap's graph: %v", g)
	}
}

func TestOverlayCountsDown(t *testing.T) {
	st := status{Ride: &rideSummary{Moving: 24*time.Minute + 10*time.Second}}
	for goal, want := range map[time.Duration]string{
		0:                "TIME",
		time.Hour:        "35:50 LEFT",
		20 * time.Minute: "DONE +4:10",
	} {
		if c := overlayCells(&st, goal)[4]; c.label != want || c.value != "24:10" {
			t.Errorf("goal %s: %q over %q, want 24:10 over %q", goal, c.value, c.label, want)
		}
	}
}
