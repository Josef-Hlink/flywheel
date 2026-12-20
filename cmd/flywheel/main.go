// Command flywheel controls a Bluetooth smart trainer (FTMS) from the terminal.
package main

import (
	"fmt"
	"os"
	"runtime/debug"
)

// version is set at release time with -ldflags.
var version = "dev"

// versionString falls back on the module version that go install records.
func versionString() string {
	if version == "dev" {
		if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			return bi.Main.Version
		}
	}
	return version
}

const usage = `usage: flywheel <command> [flags]

commands:
  scan          list nearby trainers that speak FTMS
  connect       connect in the background and take control of the trainer
  status [-w]   show the connection, mode and live power/cadence (-w: keep watching)
  set 250W      ERG mode: hold 250 W whatever your cadence or gear
  set 30%       resistance mode: fixed resistance, shift to change effort
  pause         stop the clock and ease ERG to 50 W; again to ride on
  disconnect    release the trainer and stop the background process
  train         ride at a prompt: type 250w, 30% or +10 while your data scrolls by
                (connects first if need be, and then disconnects when you leave)
                -click: a Zwift Click v2's A/B/Y/Z pod nudges the target too
                -overlay: with the overlay below, for as long as you ride
                -hr: with your heart rate, from a Bluetooth strap
  ride [150w]   train as a dashboard: big numbers, a progress bar for the hour
                (-for 90m), arrow keys for the target, and a FIT file at the end
                -click, -overlay and -hr as for train
  overlay       float your live figures over the screen, full-screen video
                included (macOS; -at top-left, -scale 1.5, -screen 2,
                -for 1h to count down)
  rides [-n 20] list your latest rides
  fit [ride]    write a ride (default: your latest) as a FIT file, for Garmin
                Connect, Strava and the like
  weight [kg]   show or set your weight, for road speed (default 75 kg)
  ftp [W]       show or set your FTP, for power zones
  maxhr [bpm]   show or set your maximum heart rate, for heart rate zones
  version       print flywheel's version

Every ride with over 10 seconds of pedalling is saved to
~/.local/share/flywheel/rides.db (under $XDG_DATA_HOME if that's set): one
ride per connection, from your first pedal stroke to your last.

Speed and distance come from your power on a flat road, as in riding apps;
the trainer's own speed only follows your cadence.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "scan":
		err = scan(os.Args[2:])
	case "connect":
		err = connectCmd(os.Args[2:])
	case "status":
		err = statusCmd(os.Args[2:])
	case "set":
		err = setCmd(os.Args[2:])
	case "pause":
		err = pauseCmd(os.Args[2:])
	case "disconnect":
		err = disconnectCmd(os.Args[2:])
	case "train":
		err = trainCmd(os.Args[2:])
	case "overlay":
		err = overlayCmd(os.Args[2:])
	case "ride":
		err = rideCmd(os.Args[2:])
	case "fit":
		err = fitCmd(os.Args[2:])
	case "rides":
		err = ridesCmd(os.Args[2:])
	case "weight":
		err = weightCmd(os.Args[2:])
	case "ftp":
		err = ftpCmd(os.Args[2:])
	case "maxhr":
		err = maxHRCmd(os.Args[2:])
	case "probe": // hidden diagnostic, not in usage
		err = probe(os.Args[2:])
	case "_daemon": // spawned by connect
		err = serveDaemon(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Println("flywheel", versionString())
		return
	case "help", "-h", "--help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "flywheel: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "flywheel: %v\n", err)
		os.Exit(1)
	}
}
