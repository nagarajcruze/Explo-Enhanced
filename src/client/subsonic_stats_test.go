package client

import (
	"testing"
	"time"
)

func TestScanDone(t *testing.T) {
	started := time.Date(2026, 12, 10, 4, 30, 0, 0, time.UTC)
	before, after := started.Add(-time.Hour), started.Add(time.Second)
	for _, tc := range []struct {
		name                  string
		scanning, seenRunning bool
		lastScan              time.Time
		want                  bool
	}{
		{"still scanning", true, true, after, false},
		{"seen running, now idle", false, true, before, true},
		{"never seen, but ended after we started", false, false, after, true},
		{"never seen, last scan is an old one", false, false, before, false},
		{"Navidrome's clock 1 s behind", false, false, started.Add(-time.Second), true},
	} {
		if got := scanDone(tc.scanning, tc.seenRunning, tc.lastScan, started); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
