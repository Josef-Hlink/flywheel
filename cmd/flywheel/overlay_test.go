package main

import (
	"testing"
	"time"
)

func TestOverlayCells(t *testing.T) {
	power, cadence := int16(201), 92.4
	tests := []struct {
		name string
		st   status
		want []string
	}{
		{"nothing yet", status{}, []string{"–", "–", "–", "–", "–"}},
		{
			"riding in ERG",
			status{
				Mode: modeERG, Target: 200, Power: &power, Cadence: &cadence, Updated: time.Now(),
				Ride: &rideSummary{Moving: 754 * time.Second, DistanceKM: 7.26},
			},
			[]string{"201", "92", "200", "12:34", "7.3"},
		},
		{
			"stale data keeps the target and the ride",
			status{
				Mode: modeResistance, Target: 30, Power: &power, Cadence: &cadence,
				Updated: time.Now().Add(-time.Minute),
				Ride:    &rideSummary{Moving: 65 * time.Second, DistanceKM: 0.5},
			},
			[]string{"–", "–", "30%", "1:05", "0.5"},
		},
	}
	for _, tt := range tests {
		cells := overlayCells(&tt.st, 0)
		for i, c := range cells {
			if c.value != tt.want[i] {
				t.Errorf("%s: cell %d (%s) = %q, want %q", tt.name, i, c.label, c.value, tt.want[i])
			}
		}
	}
}

func TestOverlayCountsDown(t *testing.T) {
	st := status{Ride: &rideSummary{Moving: 24*time.Minute + 10*time.Second}}
	for goal, want := range map[time.Duration]string{
		0:                "TIME",
		time.Hour:        "35:50 LEFT",
		20 * time.Minute: "DONE +4:10",
	} {
		if c := overlayCells(&st, goal)[3]; c.label != want || c.value != "24:10" {
			t.Errorf("goal %s: %q over %q, want 24:10 over %q", goal, c.value, c.label, want)
		}
	}
}
