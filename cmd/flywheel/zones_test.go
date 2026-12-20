package main

import "testing"

func TestPowerZone(t *testing.T) {
	tests := []struct{ watts, ftp, want int }{
		{100, 300, 1},
		{165, 300, 1}, // 55%
		{166, 300, 1}, // 55.3% rounds down
		{167, 300, 2},
		{225, 300, 2}, // 75%
		{226, 300, 2}, // 75.3% rounds down
		{228, 300, 3},
		{270, 300, 3},
		{300, 300, 4},
		{330, 300, 5},
		{450, 300, 6},
		{460, 300, 7},
		{1500, 300, 7},
	}
	for _, tt := range tests {
		z, ok := powerZone(tt.watts, tt.ftp)
		if !ok || z.N != tt.want {
			t.Errorf("powerZone(%d, %d) = zone %d, %v; want %d", tt.watts, tt.ftp, z.N, ok, tt.want)
		}
	}
	for _, tt := range [][2]int{{200, 0}, {0, 300}} {
		if _, ok := powerZone(tt[0], tt[1]); ok {
			t.Errorf("powerZone(%d, %d) gave a zone", tt[0], tt[1])
		}
	}
}

func TestHRZone(t *testing.T) {
	for _, tt := range []struct{ bpm, max, want int }{
		{90, 200, 1}, {120, 200, 1}, {121, 200, 2}, {140, 200, 2},
		{150, 200, 3}, {170, 200, 4}, {185, 200, 5}, {205, 200, 5},
	} {
		z, ok := hrZone(tt.bpm, tt.max)
		if !ok || z.N != tt.want {
			t.Errorf("hrZone(%d, %d) = zone %d, %v; want %d", tt.bpm, tt.max, z.N, ok, tt.want)
		}
	}
	if top, _ := hrZone(200, 200); top.R != 250 || top.G != 65 {
		t.Errorf("the top heart rate zone isn't forj's heart rate red: %+v", top)
	}
	if _, ok := hrZone(150, 0); ok {
		t.Error("a zone without a maximum heart rate")
	}
}
