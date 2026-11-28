package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The car sometimes loses its drive after it slept: the Pi's USB controller
// does not always come back from the car's reset, and only pulling the
// cable helped. usbWatch notices a drive that hangs halfway and reconnects
// it; usbLog keeps what happened across the reboot that pulling the cable
// is, as the system log lives in RAM.

// A drive that sits in another state than these for usbStuck hangs: the
// car got it ("configured") or sleeps ("suspended"). A suspended drive
// cannot be told apart from one the car lost while it slept, so that is
// only logged.
const usbStuck = 20 * time.Second

// usbBackoff is the wait before each next reconnect while it does not
// help, for a board on the bench with no car at all.
var usbBackoff = []time.Duration{0, time.Minute, 5 * time.Minute, 15 * time.Minute}

type usbWatch struct {
	state string
	since time.Time
	tries int
	last  time.Time // of the last reconnect
}

func stuck(state string) bool {
	return state != "" && state != "configured" && state != "suspended"
}

// observe takes the drive's state ("" while unbound) and reports whether it
// changed and whether to reconnect now.
func (w *usbWatch) observe(now time.Time, state string) (changed, reconnect bool) {
	if state != w.state || w.since.IsZero() {
		changed = state != w.state
		w.state, w.since = state, now
	}
	if state == "configured" {
		w.tries = 0
	}
	if !stuck(state) || now.Sub(w.since) < usbStuck {
		return changed, false
	}
	if w.tries > 0 && now.Sub(w.last) < usbBackoff[min(w.tries, len(usbBackoff)-1)] {
		return changed, false
	}
	w.tries++
	w.last = now
	return changed, true
}

// usbLog is a small file in the state directory with the drive's state
// changes, reconnects, starts and low voltage. A line per change keeps the
// writes to the card few; at maxSize it starts over, keeping one old file.
type usbLog struct {
	path    string
	maxSize int64
	mu      sync.Mutex
}

func (l *usbLog) add(now time.Time, format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if fi, err := os.Stat(l.path); err == nil && fi.Size() >= l.maxSize {
		os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return
	}
	fmt.Fprintf(f, "%s %s\n", now.Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
	f.Close()
}

// tail is the last n lines, for the diagnostics report.
func (l *usbLog) tail(n int) []string {
	l.mu.Lock()
	b, _ := os.ReadFile(l.path)
	l.mu.Unlock()
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines[max(0, len(lines)-n):]
}

// underVoltage reads the Raspberry Pi firmware's low voltage alarm. ok is
// false on boards without it.
func underVoltage(sys string) (low, ok bool) {
	names, _ := filepath.Glob(filepath.Join(sys, "class", "hwmon", "*", "name"))
	for _, n := range names {
		if b, _ := os.ReadFile(n); strings.TrimSpace(string(b)) == "rpi_volt" {
			b, err := os.ReadFile(filepath.Join(filepath.Dir(n), "in0_lcrit_alarm"))
			if err != nil {
				return false, false
			}
			return strings.TrimSpace(string(b)) == "1", true
		}
	}
	return false, false
}

// watchUSB follows the drive's state every two seconds.
func (d *daemon) watchUSB(ctx context.Context) {
	var w usbWatch
	low := false
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		now := time.Now()
		state := d.gadget.Status().State
		changed, reconnect := w.observe(now, state)
		if changed {
			d.log.Info("usb", "state", orUnbound(state))
			d.usbLog.add(now, "state %s", orUnbound(state))
		}
		if reconnect && !d.repairing.Load() && d.computer.get().State != "building" {
			d.log.Warn("usb: the drive hangs; reconnecting it", "state", state, "try", w.tries)
			d.usbLog.add(now, "reconnect: %s for %s, try %d", state, usbStuck, w.tries)
			if err := d.gadget.Reconnect(time.Second); err != nil {
				d.log.Error("usb: reconnecting", "err", err)
				d.usbLog.add(time.Now(), "reconnect failed: %v", err)
			}
		}
		if v, ok := underVoltage("/sys"); ok && v != low {
			low = v
			if v {
				d.log.Warn("usb: the power from the car is too low")
				d.usbLog.add(now, "voltage low")
			} else {
				d.usbLog.add(now, "voltage ok")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func orUnbound(state string) string {
	if state == "" {
		return "unbound"
	}
	return state
}
