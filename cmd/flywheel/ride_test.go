package main

import (
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func testRideView() rideView {
	power, cadence, speed := int16(152), 88.0, 31.2
	now := time.Now()
	var hist []float64
	for i := range 1500 {
		hist = append(hist, 150+20*math.Sin(float64(i)/90))
	}
	return rideView{
		st: &status{
			Trainer: "KICKR CORE 7146", Mode: modeERG, Target: 150, Click: "connected",
			Power: &power, Cadence: &cadence, Speed: &speed, Updated: now,
			Ride: &rideSummary{Start: now, Moving: 24*time.Minute + 10*time.Second, AvgPower: 148, EnergyKJ: 213, DistanceKM: 12.41},
		},
		goal: time.Hour, hist: hist, now: now, ftp: 300,
	}
}

// Every size has to fit its terminal: a line too long would wrap and push
// the rest of the frame off the screen.
func TestRenderRideFits(t *testing.T) {
	views := map[string]rideView{"riding": testRideView(), "waiting": {}}
	v := testRideView()
	v.st.Ride, v.st.Mode, v.hist = nil, "", nil
	views["before the first stroke"] = v
	v = testRideView()
	v.confirm, v.lost = true, true
	v.st.Ride.Moving = 2 * time.Hour
	views["over the goal"] = v

	for name, v := range views {
		for _, size := range [][2]int{{1, 1}, {20, 2}, {37, 4}, {38, 11}, {38, 12}, {40, 13}, {60, 16}, {210, 52}} {
			w, h := size[0], size[1]
			lines := renderRide(v, w, h)
			if len(lines) > h {
				t.Errorf("%s at %dx%d: %d lines", name, w, h, len(lines))
			}
			for _, l := range lines {
				if visible(l) > w {
					t.Errorf("%s at %dx%d: %d columns in %q", name, w, h, visible(l), l)
				}
			}
		}
	}
	if os.Getenv("FLYWHEEL_PREVIEW") != "" {
		for _, size := range [][2]int{{58, 16}, {44, 13}, {44, 4}} {
			os.Stdout.WriteString(strings.Join(renderRide(testRideView(), size[0], size[1]), "\n") + "\n\n")
		}
	}
}

func TestRenderRideShowsThePendingTarget(t *testing.T) {
	v := testRideView()
	v.pending, v.wantMode, v.wantValue = true, modeERG, 175
	if got := strings.Join(renderRide(v, 60, 15), "\n"); !strings.Contains(got, "ERG 175 W") {
		t.Errorf("no pending target in:\n%s", got)
	}
}

func TestRenderRideTellsTheClocksApart(t *testing.T) {
	v := testRideView()
	v.st.Ride.Start = v.now.Add(-30 * time.Minute)
	got := strings.Join(renderRide(v, 60, 16), "\n")
	for _, want := range []string{"24:10", "30:00", "5:50", "Z1"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in:\n%s", want, got)
		}
	}
	zero, coast := int16(0), 20.0
	v.st.Power, v.st.Speed = &zero, &coast
	if got := strings.Join(renderRide(v, 60, 16), "\n"); !strings.Contains(got, "coasting") {
		t.Errorf("not coasting at 20 km/h without power:\n%s", got)
	}
	v.st.Paused = true
	if got := strings.Join(renderRide(v, 60, 16), "\n"); !strings.Contains(got, "paused") {
		t.Errorf("not paused:\n%s", got)
	}
}

func TestParseKeys(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"q", []string{"q"}},
		{"\x1b[A", []string{"up"}},
		{"\x1bOB", []string{"down"}},
		{"\x1b[1;2C", []string{"right"}},
		{"\x1b[A\x1b[A1", []string{"up", "up", "1"}},
		{"\x1b", []string{"esc"}},
		{"\x1b[3~", nil}, // delete: not ours, and not three stray keys either
	}
	for _, tt := range tests {
		if got := parseKeys([]byte(tt.in)); !slices.Equal(got, tt.want) {
			t.Errorf("parseKeys(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestRideKeys(t *testing.T) {
	s := &rideScreen{kick: make(chan struct{}, 1), st: &status{}}
	want := func(step, mode string, value int) {
		t.Helper()
		if m, v := s.target(); m != mode || v != value {
			t.Errorf("after %s: %s %d, want %s %d", step, m, v, mode, value)
		}
	}
	s.key("up")
	want("the first arrow", modeERG, rideStartWatts)
	s.key("right")
	s.key("up")
	s.key("down")
	want("nudges", modeERG, rideStartWatts+25)
	for _, k := range []string{"1", "8", "0", "\r"} {
		s.key(k)
	}
	want("typing 180", modeERG, 180)
	for range 20 {
		s.key("right")
	}
	want("holding the arrow", modeERG, rideMaxWatts)
	for _, k := range []string{"3", "0", "%"} {
		s.key(k)
	}
	s.key("up")
	want("30% and a nudge", modeResistance, 31)

	s.st.Ride = &rideSummary{}
	if done, _ := s.key("q"); done || !s.confirm {
		t.Error("q ended a ride without asking")
	}
	if done, _ := s.key("n"); done {
		t.Error("n ended the ride")
	}
	s.key("q")
	if done, end := s.key("y"); !done || !end {
		t.Error("q y didn't end the ride")
	}
}
