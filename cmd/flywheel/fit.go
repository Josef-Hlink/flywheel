package main

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// FIT export: a ride as an activity file that Garmin Connect, Strava and the
// like import. Speed and distance in it come from the road model, like
// everything else flywheel shows.

// fitEpoch is 1989-12-31T00:00:00Z, which FIT counts its seconds from.
const fitEpoch = 631065600

// FIT base types.
const (
	fitEnum   = 0x00
	fitUint8  = 0x02
	fitUint16 = 0x84
	fitUint32 = 0x86
)

// Global message numbers.
const (
	fitFileID   = 0
	fitSession  = 18
	fitLap      = 19
	fitRecord   = 20
	fitEvent    = 21
	fitActivity = 34
)

// fitField is one field of a message and its value. A negative value writes
// the type's invalid marker: the field is there but unknown.
type fitField struct {
	num  byte
	base byte
	v    int64
}

func fe(num byte, v int64) fitField   { return fitField{num, fitEnum, v} }
func fu8(num byte, v int64) fitField  { return fitField{num, fitUint8, v} }
func fu16(num byte, v int64) fitField { return fitField{num, fitUint16, v} }
func fu32(num byte, v int64) fitField { return fitField{num, fitUint32, v} }

func (f fitField) size() int {
	switch f.base {
	case fitUint16:
		return 2
	case fitUint32:
		return 4
	}
	return 1
}

// fitWriter builds the data part of a FIT file. Each kind of message keeps
// one local type, defined the first time it's written, so every message of
// a kind has to carry the same fields.
type fitWriter struct {
	buf   bytes.Buffer
	local map[uint16]byte
}

func (w *fitWriter) msg(global uint16, fields ...fitField) {
	if w.local == nil {
		w.local = map[uint16]byte{}
	}
	local, ok := w.local[global]
	if !ok {
		local = byte(len(w.local))
		w.local[global] = local
		w.buf.Write([]byte{0x40 | local, 0, 0}) // definition, little-endian
		binary.Write(&w.buf, binary.LittleEndian, global)
		w.buf.WriteByte(byte(len(fields)))
		for _, f := range fields {
			w.buf.Write([]byte{f.num, byte(f.size()), f.base})
		}
	}
	w.buf.WriteByte(local)
	for _, f := range fields {
		v := uint64(f.v)
		if f.v < 0 {
			v = math.MaxUint64 // all ones is invalid in every unsigned type
		}
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], v)
		w.buf.Write(b[:f.size()])
	}
}

// file wraps the messages in a header and the trailing checksum.
func (w *fitWriter) file() []byte {
	head := []byte{14, 0x20, 0, 0, 0, 0, 0, 0, '.', 'F', 'I', 'T'}
	binary.LittleEndian.PutUint16(head[2:], 2140) // profile 21.40
	binary.LittleEndian.PutUint32(head[4:], uint32(w.buf.Len()))
	head = binary.LittleEndian.AppendUint16(head, fitCRC(0, head))
	out := append(head, w.buf.Bytes()...)
	return binary.LittleEndian.AppendUint16(out, fitCRC(0, out))
}

func fitCRC(crc uint16, data []byte) uint16 {
	table := [16]uint16{
		0x0000, 0xCC01, 0xD801, 0x1400, 0xF001, 0x3C00, 0x2800, 0xE401,
		0xA001, 0x6C00, 0x7800, 0xB401, 0x5000, 0x9C01, 0x8801, 0x4400,
	}
	for _, b := range data {
		tmp := table[crc&0xF]
		crc = (crc >> 4) & 0x0FFF
		crc ^= tmp ^ table[b&0xF]
		tmp = table[crc&0xF]
		crc = (crc >> 4) & 0x0FFF
		crc ^= tmp ^ table[(b>>4)&0xF]
	}
	return crc
}

// trackPoint is one second of a ride on the road model.
type trackPoint struct {
	unix    int64
	power   int64   // W, -1 if unknown
	cadence int64   // rpm, -1 if unknown
	hr      int64   // bpm, -1 if unknown
	speed   float64 // m/s
	dist    float64 // m
	resumed bool    // the clock was stopped before this point
}

// track walks the samples as summarize does, holding each value until the
// next, and keeps the last state of every second: FIT timestamps are whole
// seconds.
func track(ss []sample, riderKG float64) []trackPoint {
	var out []trackPoint
	var power, v, metres float64
	p := trackPoint{power: -1, cadence: -1, hr: -1}
	for i, s := range ss {
		if i > 0 {
			if dt := s.T.Sub(ss[i-1].T); dt > maxGap {
				v, p.resumed = 0, true
			} else {
				next := roadStep(v, power, riderKG, dt)
				metres += (v + next) / 2 * dt.Seconds()
				v = next
			}
		}
		if s.Power != nil {
			power = float64(*s.Power)
			p.power = int64(max(*s.Power, 0))
		}
		if s.Cadence != nil {
			p.cadence = int64(math.Round(*s.Cadence))
		}
		p.hr = -1
		if s.HeartRate != nil {
			p.hr = int64(*s.HeartRate)
		}
		p.unix, p.speed, p.dist = s.T.Unix(), v, metres
		if n := len(out); n > 0 && out[n-1].unix == p.unix {
			p.resumed = p.resumed || out[n-1].resumed
			out[n-1] = p
		} else {
			out = append(out, p)
		}
		p.resumed = false
	}
	return out
}

// normalizedPower is the fourth-power mean of 30 s rolling average power,
// or 0 for a ride too short to have one.
func normalizedPower(pts []trackPoint) float64 {
	if len(pts) == 0 {
		return 0
	}
	// One value per second; a gap in the data counts as not pedalling.
	var watts []float64
	for i, p := range pts {
		if i > 0 {
			for range min(p.unix-pts[i-1].unix-1, 3600) {
				watts = append(watts, 0)
			}
		}
		watts = append(watts, float64(max(p.power, 0)))
	}
	const window = 30
	if len(watts) < window {
		return 0
	}
	var sum, fourth float64
	n := 0
	for i, w := range watts {
		sum += w
		if i >= window {
			sum -= watts[i-window]
		}
		if i >= window-1 {
			fourth += math.Pow(sum/window, 4)
			n++
		}
	}
	return math.Pow(fourth/float64(n), 0.25)
}

// encodeFIT turns a ride's samples into an indoor cycling activity.
func encodeFIT(ss []sample, riderKG float64) ([]byte, error) {
	pts := track(ss, riderKG)
	if len(pts) == 0 {
		return nil, errors.New("the ride has no samples")
	}
	sum := summarize(ss, riderKG)
	ts := func(unix int64) int64 { return unix - fitEpoch }
	start, end := ts(pts[0].unix), ts(pts[len(pts)-1].unix)

	var w fitWriter
	w.msg(fitFileID,
		fe(0, 4),       // type: activity
		fu16(1, 255),   // manufacturer: development
		fu16(2, 0),     // product
		fu32(4, start), // time_created
	)
	w.msg(fitEvent, fu32(253, start), fe(0, 0), fe(1, 0)) // timer start

	var maxSpeed float64
	var maxCadence int64 = -1
	for i, p := range pts {
		if p.resumed && i > 0 {
			// A pause, as a bike computer writes one.
			w.msg(fitEvent, fu32(253, ts(pts[i-1].unix)), fe(0, 0), fe(1, 4))
			w.msg(fitEvent, fu32(253, ts(p.unix)), fe(0, 0), fe(1, 0))
		}
		maxSpeed = max(maxSpeed, p.speed)
		maxCadence = max(maxCadence, p.cadence)
		w.msg(fitRecord,
			fu32(253, ts(p.unix)),
			fu32(5, int64(math.Round(p.dist*100))),   // distance, cm
			fu16(6, int64(math.Round(p.speed*1000))), // speed, mm/s
			fu16(7, p.power),
			fu8(4, p.cadence),
			fu8(3, p.hr),
		)
	}
	w.msg(fitEvent, fu32(253, end), fe(0, 0), fe(1, 4)) // timer stop all

	elapsed := int64(sum.Duration.Milliseconds())
	moving := int64(sum.Moving.Milliseconds())
	dist := int64(math.Round(sum.DistanceKM * 1000 * 100))
	var avgSpeed int64 = -1
	if sum.Moving > 0 {
		avgSpeed = int64(math.Round(sum.DistanceKM * 1000 / sum.Moving.Seconds() * 1000))
	}
	var avgCadence int64 = -1
	if sum.AvgCadence > 0 {
		avgCadence = int64(math.Round(sum.AvgCadence))
	}
	var np int64 = -1
	if v := normalizedPower(pts); v > 0 {
		np = int64(math.Round(v))
	}
	kcal := int64(math.Round(sum.EnergyKJ)) // a rider's ~24% efficiency makes kJ of work ≈ kcal burnt
	joules := int64(math.Round(sum.EnergyKJ * 1000))
	maxSpd := int64(math.Round(maxSpeed * 1000))
	avgPower := int64(math.Round(sum.AvgPower))
	var avgHR, maxHR int64 = -1, -1
	if sum.AvgHR > 0 {
		avgHR, maxHR = int64(math.Round(sum.AvgHR)), int64(sum.MaxHR)
	}

	w.msg(fitLap,
		fu16(254, 0), // message_index
		fu32(253, end),
		fe(0, 9), fe(1, 1), // lap, stop
		fu32(2, start),
		fu32(7, elapsed), fu32(8, moving), fu32(9, dist),
		fu16(11, kcal),
		fu16(13, avgSpeed), fu16(14, maxSpd),
		fu8(17, avgCadence), fu8(18, maxCadence),
		fu8(15, avgHR), fu8(16, maxHR),
		fu16(19, avgPower), fu16(20, int64(sum.MaxPower)),
		fe(25, 2), fe(39, 6), // cycling, indoor
		fu32(41, joules),
	)
	w.msg(fitSession,
		fu16(254, 0),
		fu32(253, end),
		fe(0, 8), fe(1, 1), // session, stop
		fu32(2, start),
		fe(5, 2), fe(6, 6), // cycling, indoor
		fu32(7, elapsed), fu32(8, moving), fu32(9, dist),
		fu16(11, kcal),
		fu16(14, avgSpeed), fu16(15, maxSpd),
		fu8(16, avgHR), fu8(17, maxHR),
		fu8(18, avgCadence), fu8(19, maxCadence),
		fu16(20, avgPower), fu16(21, int64(sum.MaxPower)),
		fu16(25, 0), fu16(26, 1), // first lap, laps
		fu16(34, np),
		fu32(48, joules),
	)
	_, offset := time.Unix(pts[len(pts)-1].unix, 0).Zone()
	w.msg(fitActivity,
		fu32(253, end),
		fu32(0, moving),
		fu16(1, 1),          // sessions
		fe(2, 0),            // manual
		fe(3, 26), fe(4, 1), // activity, stop
		fu32(5, end+int64(offset)), // local time
	)
	return w.file(), nil
}

// exportFIT writes the given rides as one activity: several if a ride was
// split by a reconnect. With no path it goes into the data directory, named
// after its start. It returns where the file went.
func exportFIT(db *sql.DB, ids []int64, path string) (string, error) {
	var all []sample
	var kg float64
	for _, id := range ids {
		var w sql.NullFloat64
		if err := db.QueryRow(`SELECT weight_kg FROM rides WHERE id = ?`, id).Scan(&w); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", fmt.Errorf("no ride %d; flywheel rides lists them", id)
			}
			return "", err
		}
		ss, err := loadSamples(db, id)
		if err != nil {
			return "", err
		}
		all = append(all, ss...)
		kg = w.Float64
	}
	slices.SortStableFunc(all, func(a, b sample) int { return a.T.Compare(b.T) })
	if kg == 0 {
		kg = defaultWeightKG
	}
	b, err := encodeFIT(all, kg)
	if err != nil {
		return "", err
	}
	if path == "" {
		dir, err := dataDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(dir, "flywheel-"+all[0].T.Format("2006-01-02-1504")+".fit")
	}
	return path, os.WriteFile(path, b, 0o644)
}

func fitCmd(args []string) error {
	fs := flag.NewFlagSet("fit", flag.ExitOnError)
	out := fs.String("o", "", "where to write it (default: next to the rides database, named after the ride's start)")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: flywheel fit [-o ride.fit] [ride ...]   (default: your latest ride; several are joined into one)")
		fs.PrintDefaults()
	}
	fs.Parse(args)

	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()

	var ids []int64
	for _, a := range fs.Args() {
		id, err := strconv.ParseInt(a, 10, 64)
		if err != nil {
			return fmt.Errorf("%q: not a ride number; flywheel rides lists them", a)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		var id int64
		err := db.QueryRow(`SELECT id FROM rides WHERE ended_at IS NOT NULL ORDER BY started_at DESC LIMIT 1`).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("no rides yet")
		}
		if err != nil {
			return err
		}
		ids = []int64{id}
	}
	path, err := exportFIT(db, ids, *out)
	if err != nil {
		return err
	}
	fmt.Println(path)
	return nil
}
