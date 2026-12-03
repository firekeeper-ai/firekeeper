package cli

import (
	"testing"
	"time"
)

func TestParseAgo(t *testing.T) {
	day := 24 * time.Hour
	for value, want := range map[string]time.Duration{
		"7": 7 * day, "7d": 7 * day, "90m": 90 * time.Minute, "12h": 12 * time.Hour, "2w": 14 * day, "007d": 7 * day,
	} {
		if got, err := parseAgo(value); err != nil || got != want {
			t.Errorf("%q: %v %v, want %v", value, got, err, want)
		}
	}
	for _, bad := range []string{"", "0", "0d", "d", "-7", "+7d", "7s", "7D", "1.5d", " 7", "7d ", "1d12h", "0x7", "1_0", "99999999", "99999999w"} {
		if _, err := parseAgo(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func FuzzParseAgo(f *testing.F) {
	for _, seed := range []string{"7", "7d", "90m", "-7", "", "0", "99999999999999999999w"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		d, err := parseAgo(value)
		if err == nil && (d <= 0 || d >= maxAgo || d%time.Minute != 0) {
			t.Fatalf("%q: %v", value, d)
		}
	})
}
