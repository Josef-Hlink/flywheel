package main

import (
	"testing"
	"time"
)

func TestParseHeartRate(t *testing.T) {
	tests := []struct {
		in   []byte
		bpm  int
		fine bool
	}{
		{[]byte{0x00, 142}, 142, true},
		{[]byte{0x10, 142, 0x20, 0x03}, 142, true}, // with an RR interval, as a Polar sends
		{[]byte{0x01, 0x2c, 0x01}, 300, true},      // 16-bit
		{[]byte{0x01, 0x2c}, 0, false},
		{[]byte{0x00}, 0, false},
		{nil, 0, false},
	}
	for _, tt := range tests {
		if bpm, ok := parseHeartRate(tt.in); bpm != tt.bpm || ok != tt.fine {
			t.Errorf("parseHeartRate(% x) = %d, %t; want %d, %t", tt.in, bpm, ok, tt.bpm, tt.fine)
		}
	}
}

func TestHeartLatest(t *testing.T) {
	h := &heart{}
	if h.latest() != nil {
		t.Error("a reading before any came in")
	}
	h.bpm, h.at = 150, time.Now()
	if got := h.latest(); got == nil || *got != 150 {
		t.Errorf("latest = %v, want 150", got)
	}
	h.at = time.Now().Add(-time.Minute)
	if h.latest() != nil {
		t.Error("a stale reading counts")
	}
	h.bpm, h.at = 0, time.Now()
	if h.latest() != nil {
		t.Error("0 bpm, which a strap sends off the skin, counts")
	}
}

// A strap that joins halfway is averaged over its own time only, and the
// ride goes through the database and into the FIT file with it.
func TestHeartRateInRides(t *testing.T) {
	ss := ride(time.Unix(1_800_000_000, 0), steady(60, 200, 90)...)
	for i := range ss {
		if i >= 30 {
			bpm := 140
			if i >= 45 {
				bpm = 160
			}
			ss[i].HeartRate = &bpm
		}
	}
	sum := summarize(ss, 75)
	if sum.MaxHR != 160 || sum.AvgHR < 149 || sum.AvgHR > 151 {
		t.Errorf("avg %.1f, max %d bpm; want about 150 and 160", sum.AvgHR, sum.MaxHR)
	}
	if none := summarize(ride(time.Unix(0, 0), steady(20, 200, 90)...), 75); none.AvgHR != 0 || none.MaxHR != 0 {
		t.Errorf("heart rate without a strap: %+v", none)
	}

	db := testDB(t)
	r := newRecorder(db, "test", 75)
	for _, s := range ss {
		r.add(s)
	}
	saved, err := r.finish()
	if err != nil {
		t.Fatal(err)
	}
	back, err := loadSamples(db, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if back[0].HeartRate != nil || back[len(back)-1].HeartRate == nil || *back[len(back)-1].HeartRate != 160 {
		t.Errorf("samples came back with heart rates %v and %v", back[0].HeartRate, back[len(back)-1].HeartRate)
	}
	rides, err := listRides(db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if rides[0].MaxHR != 160 {
		t.Errorf("listed max %d bpm", rides[0].MaxHR)
	}

	pts := track(back, 75)
	if pts[0].hr != -1 || pts[len(pts)-1].hr != 160 {
		t.Errorf("track has %d and %d bpm", pts[0].hr, pts[len(pts)-1].hr)
	}
	if _, err := encodeFIT(back, 75); err != nil {
		t.Error(err)
	}
}
