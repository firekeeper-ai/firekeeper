package cli

import (
	"testing"
	"time"
)

func TestParseAgo(t *testing.T) {
	for value, want := range map[string]time.Duration{"1": time.Hour, "7": 7 * time.Hour, "007": 7 * time.Hour} {
		if got, err := parseAgo(value, time.Hour); err != nil || got != want {
			t.Errorf("%q: %v %v, want %v", value, got, err, want)
		}
	}
	for _, bad := range []string{"", "0", "-7", "+7", "7d", "1.5", " 7", "0x7", "1_0", "99999999"} {
		if _, err := parseAgo(bad, 24*time.Hour); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func FuzzParseAgo(f *testing.F) {
	for _, seed := range []string{"7", "-7", "+7", "", "0", "99999999999999999999"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		for _, unit := range []time.Duration{time.Minute, 24 * time.Hour} {
			d, err := parseAgo(value, unit)
			if err == nil && (d <= 0 || d >= maxAgo || d%unit != 0) {
				t.Fatalf("%q: %v", value, d)
			}
		}
	})
}
