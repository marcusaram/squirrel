package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUSBWatch(t *testing.T) {
	var w usbWatch
	t0 := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	type step struct {
		s                  int
		state              string
		changed, reconnect bool
	}
	for i, st := range []step{
		{0, "configured", true, false},
		{2, "configured", false, false},
		{10, "suspended", true, false},
		{600, "suspended", false, false}, // the car sleeps: left alone
		{602, "default", true, false},    // it woke and resets the bus
		{621, "default", false, false},
		{622, "default", false, true}, // 20 s halfway: reconnect
		{624, "default", false, false},
		{660, "default", false, false}, // the next only after a minute
		{682, "default", false, true},
		{700, "configured", true, false}, // back: tries start over
		{710, "addressed", true, false},
		{730, "addressed", false, true},
		{740, "", true, false}, // unbound on purpose: never reconnected
		{900, "", false, false},
	} {
		changed, reconnect := w.observe(at(st.s), st.state)
		if changed != st.changed || reconnect != st.reconnect {
			t.Errorf("step %d (%ds %q): changed=%v reconnect=%v, want %v %v", i, st.s, st.state, changed, reconnect, st.changed, st.reconnect)
		}
	}
}

func TestUSBWatchBackoff(t *testing.T) {
	var w usbWatch
	t0 := time.Now()
	var got []time.Duration
	for s := 0; s < 3*3600; s += 2 {
		if _, r := w.observe(t0.Add(time.Duration(s)*time.Second), "not attached"); r {
			got = append(got, time.Duration(s)*time.Second)
		}
	}
	want := []time.Duration{20 * time.Second, 80 * time.Second, 380 * time.Second, 1280 * time.Second}
	for i, d := range want {
		if i >= len(got) || got[i] != d {
			t.Fatalf("reconnects at %v, want them to start with %v", got, want)
		}
	}
	// After that every 15 minutes: about eleven in three hours, not hundreds.
	if len(got) > 15 {
		t.Errorf("%d reconnects in three hours", len(got))
	}
}

func TestUSBLog(t *testing.T) {
	dir := t.TempDir()
	l := &usbLog{path: filepath.Join(dir, "usb.log"), maxSize: 200}
	if l.tail(5) != nil {
		t.Error("tail of a missing log")
	}
	now := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	for i := range 10 {
		l.add(now, "state %d", i)
	}
	// Lines are 28 bytes: eight fill the first file past 200, the rest
	// start the new one.
	tail := l.tail(3)
	if len(tail) != 2 || tail[0] != "2026-11-28 08:00:00 state 8" || tail[1] != "2026-11-28 08:00:00 state 9" {
		t.Errorf("tail = %q", tail)
	}
	// It started over once it reached 200 bytes, keeping the old file.
	old, err := os.ReadFile(l.path + ".1")
	if err != nil || !strings.HasPrefix(string(old), "2026-11-28 08:00:00 state 0\n") {
		t.Errorf("old log = %q, %v", old, err)
	}
	if fi, _ := os.Stat(l.path); fi.Size() >= 200 {
		t.Errorf("log is %d bytes", fi.Size())
	}
}

func TestUnderVoltage(t *testing.T) {
	sys := t.TempDir()
	if _, ok := underVoltage(sys); ok {
		t.Error("found an alarm on a board without one")
	}
	other := filepath.Join(sys, "class", "hwmon", "hwmon0")
	os.MkdirAll(other, 0o755)
	os.WriteFile(filepath.Join(other, "name"), []byte("cpu_thermal\n"), 0o644)
	volt := filepath.Join(sys, "class", "hwmon", "hwmon1")
	os.MkdirAll(volt, 0o755)
	os.WriteFile(filepath.Join(volt, "name"), []byte("rpi_volt\n"), 0o644)
	os.WriteFile(filepath.Join(volt, "in0_lcrit_alarm"), []byte("1\n"), 0o644)
	if low, ok := underVoltage(sys); !ok || !low {
		t.Errorf("low=%v ok=%v, want true true", low, ok)
	}
	os.WriteFile(filepath.Join(volt, "in0_lcrit_alarm"), []byte("0\n"), 0o644)
	if low, ok := underVoltage(sys); !ok || low {
		t.Errorf("low=%v ok=%v, want false true", low, ok)
	}
}
