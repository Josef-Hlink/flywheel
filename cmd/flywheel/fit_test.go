package main

import (
	"encoding/binary"
	"testing"
	"time"
)

func TestFITCRC(t *testing.T) {
	// The check value of CRC-16/ARC, which FIT uses.
	if got := fitCRC(0, []byte("123456789")); got != 0xBB3D {
		t.Errorf("fitCRC = %#x, want 0xbb3d", got)
	}
}

func TestEncodeFIT(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	var ss []sample
	for i := range 4 * 120 { // two minutes at 4 Hz
		p, c := int16(200), 90.0
		ss = append(ss, sample{T: start.Add(time.Duration(i) * 250 * time.Millisecond), Power: &p, Cadence: &c})
	}
	b, err := encodeFIT(ss, 75)
	if err != nil {
		t.Fatal(err)
	}
	if string(b[8:12]) != ".FIT" || int(b[0]) != 14 {
		t.Fatalf("header % x", b[:14])
	}
	if size := binary.LittleEndian.Uint32(b[4:]); int(size) != len(b)-14-2 {
		t.Errorf("data size %d in a file of %d", size, len(b))
	}
	if fitCRC(0, b[:14]) != 0 || fitCRC(0, b) != 0 {
		t.Error("checksums don't hold")
	}

	pts := track(ss, 75)
	if len(pts) != 120 {
		t.Fatalf("%d points, want one per second", len(pts))
	}
	last := pts[len(pts)-1]
	// 200 W settles at about 34 km/h for 75 kg.
	if kmh := last.speed * 3.6; kmh < 32 || kmh > 36 {
		t.Errorf("speed after two minutes: %.1f km/h", kmh)
	}
	if sum := summarize(ss, 75); last.dist < sum.DistanceKM*1000-1 || last.dist > sum.DistanceKM*1000+1 {
		t.Errorf("track ends at %.0f m, the summary at %.0f m", last.dist, sum.DistanceKM*1000)
	}
	if np := normalizedPower(pts); np < 199 || np > 201 {
		t.Errorf("normalized power %.1f W at a steady 200 W", np)
	}
	if _, err := encodeFIT(nil, 75); err == nil {
		t.Error("an empty ride encoded")
	}
}
