package main

import (
	"fmt"
	"strconv"
	"strings"
)

// zone is a training zone and the colour it's drawn in.
type zone struct {
	N       int // 1 is the easiest
	Name    string
	R, G, B uint8
}

// ansi is the escape code that sets the zone's colour as the foreground.
func (z zone) ansi() string {
	return fmt.Sprintf("\033[38;2;%d;%d;%dm", z.R, z.G, z.B)
}

// The colours are forj's zone ramp (--viz-zone1..7), so a zone looks the
// same here as in the ride's analysis afterwards.
var zoneColours = [...][3]uint8{
	{47, 151, 189},  // #2f97bd
	{76, 141, 255},  // #4c8dff, speed's blue
	{20, 171, 125},  // #14ab7d
	{181, 135, 42},  // #b5872a
	{250, 65, 96},   // #fa4160, heart rate's red
	{192, 90, 192},  // #c05ac0
	{169, 112, 255}, // #a970ff, power's purple
}

// powerZones are Coggan's seven, each up to a percentage of FTP.
var powerZones = []struct {
	upTo int // % of FTP, inclusive
	name string
}{
	{55, "recovery"},
	{75, "endurance"},
	{90, "tempo"},
	{105, "threshold"},
	{120, "VO2max"},
	{150, "anaerobic"},
	{0, "neuromuscular"}, // no upper end
}

// hrZones are the usual five, each up to a percentage of maximum heart
// rate.
var hrZones = []struct {
	upTo int
	name string
}{
	{60, "recovery"},
	{70, "endurance"},
	{80, "tempo"},
	{90, "threshold"},
	{0, "maximum"},
}

// zoneBand is a zone as a stretch of a graph's scale: from its floor up to
// the next band's.
type zoneBand struct {
	from   float64
	colour uint32 // 0xRRGGBB
}

func (z zone) rgb() uint32 {
	return uint32(z.R)<<16 | uint32(z.G)<<8 | uint32(z.B)
}

// powerBands are the power zones' floors in watts for that FTP, lowest
// first, or nil without one.
func powerBands(ftp int) []zoneBand {
	if ftp <= 0 {
		return nil
	}
	bands := []zoneBand{{0, zone{R: zoneColours[0][0], G: zoneColours[0][1], B: zoneColours[0][2]}.rgb()}}
	for i, pz := range powerZones[:len(powerZones)-1] {
		c := zoneColours[i+1]
		// Half a percent up: where powerZone's rounding tips over.
		bands = append(bands, zoneBand{(float64(pz.upTo) + 0.5) / 100 * float64(ftp), zone{R: c[0], G: c[1], B: c[2]}.rgb()})
	}
	return bands
}

// hrBands are the heart rate zones' floors in bpm for that maximum.
func hrBands(maxHR int) []zoneBand {
	if maxHR <= 0 {
		return nil
	}
	bands := []zoneBand{{0, zone{R: zoneColours[0][0], G: zoneColours[0][1], B: zoneColours[0][2]}.rgb()}}
	for i, hz := range hrZones[:len(hrZones)-1] {
		c := zoneColours[i+1]
		bands = append(bands, zoneBand{(float64(hz.upTo) + 0.5) / 100 * float64(maxHR), zone{R: c[0], G: c[1], B: c[2]}.rgb()})
	}
	return bands
}

// powerZone is the zone watts falls in for a rider with that FTP. ok is
// false without an FTP, or while not pedalling.
func powerZone(watts, ftp int) (z zone, ok bool) {
	if ftp <= 0 || watts <= 0 {
		return zone{}, false
	}
	for i, pz := range powerZones {
		// Whole percents, rounded, so 75.4% of FTP is still endurance.
		if pz.upTo == 0 || (watts*200+ftp)/(2*ftp) <= pz.upTo {
			c := zoneColours[i]
			return zone{i + 1, pz.name, c[0], c[1], c[2]}, true
		}
	}
	panic("unreachable")
}

// hrZone is the zone bpm falls in for a rider with that maximum heart rate.
func hrZone(bpm, maxHR int) (z zone, ok bool) {
	if maxHR <= 0 || bpm <= 0 {
		return zone{}, false
	}
	for i, hz := range hrZones {
		if hz.upTo == 0 || (bpm*200+maxHR)/(2*maxHR) <= hz.upTo {
			c := zoneColours[i] // the ramp's first five, as forj does
			return zone{i + 1, hz.name, c[0], c[1], c[2]}, true
		}
	}
	panic("unreachable")
}

// riderNumberCmd shows or sets one whole number of the rider's settings.
func riderNumberCmd(args []string, name, unit, example string, lo, hi int, field func(*rider) *int) error {
	r, err := loadRider()
	if err != nil {
		return err
	}
	switch len(args) {
	case 0:
		if v := *field(&r); v > 0 {
			fmt.Printf("%d %s\n", v, unit)
		} else {
			fmt.Printf("not set (flywheel %s %s sets it); zones need it\n", name, example)
		}
		return nil
	case 1:
	default:
		return fmt.Errorf("usage: flywheel %s [%s]", name, unit)
	}
	num := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(args[0])), strings.ToLower(unit))
	v, err := strconv.Atoi(strings.TrimSpace(num))
	if err != nil || v < lo || v > hi {
		return fmt.Errorf("%q: give a whole number of %s, like %s", args[0], unit, example)
	}
	*field(&r) = v
	if err := saveRider(r); err != nil {
		return err
	}
	fmt.Printf("%d %s, for rides from your next connect on\n", v, unit)
	return nil
}

// ftpCmd shows or sets the rider's functional threshold power.
func ftpCmd(args []string) error {
	return riderNumberCmd(args, "ftp", "W", "250", 50, 600, func(r *rider) *int { return &r.FTP })
}

// maxHRCmd shows or sets the rider's maximum heart rate.
func maxHRCmd(args []string) error {
	return riderNumberCmd(args, "maxhr", "bpm", "185", 100, 240, func(r *rider) *int { return &r.MaxHR })
}
