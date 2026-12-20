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
		cells := overlayCells(&tt.st)
		for i, c := range cells {
			if c.value != tt.want[i] {
				t.Errorf("%s: cell %d (%s) = %q, want %q", tt.name, i, c.label, c.value, tt.want[i])
			}
		}
	}
}
