package defs

import "testing"

func TestCron(t *testing.T) {
	for _, tc := range []struct {
		day, hour, minute int
		want              string
		bad               bool
	}{
		{-1, 4, 0, "0 4 * * *", false},   // every day
		{0, 3, 30, "30 3 * * 0", false},  // Sunday
		{6, 23, 59, "59 23 * * 6", false}, // Saturday
		{100, 4, 0, "0 4 1 * *", false},  // monthly, the 1st
		{-2, 4, 0, "", false},            // never
		{7, 4, 0, "", true},
		{-1, 24, 0, "", true},
		{-1, 4, 60, "", true},
		{-1, -1, 0, "", true},
	} {
		got, err := Cron(tc.day, tc.hour, tc.minute)
		if (err != nil) != tc.bad || got != tc.want {
			t.Errorf("Cron(%d, %d, %d) = %q, %v; want %q, error %v", tc.day, tc.hour, tc.minute, got, err, tc.want, tc.bad)
		}
	}
}
