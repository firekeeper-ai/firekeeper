package cli

import (
	"testing"
	"time"
)

func TestParseAge(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		value         string
		after, before time.Time
	}{
		{"-7", now.Add(-7 * time.Hour), time.Time{}},
		{"+7", time.Time{}, now.Add(-7 * time.Hour)},
		{"7", now.Add(-8 * time.Hour), now.Add(-7 * time.Hour)},
		{"0", now.Add(-time.Hour), now},
	} {
		got, err := parseAge(test.value, time.Hour, now)
		if err != nil || !got.after.Equal(test.after) || !got.before.Equal(test.before) {
			t.Errorf("%q: %+v %v", test.value, got, err)
		}
	}
	for _, bad := range []string{"", "-", "+", "+-7", "--7", "7d", "1.5", " 7", "0x7", "1_0", "99999999"} {
		if _, err := parseAge(bad, 24*time.Hour, now); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func FuzzParseAge(f *testing.F) {
	for _, seed := range []string{"-7", "+7", "7", "", "+-1", "99999999999999999999"} {
		f.Add(seed)
	}
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, value string) {
		for _, unit := range []time.Duration{time.Minute, 24 * time.Hour} {
			b, err := parseAge(value, unit, now)
			if err != nil {
				continue
			}
			if b.after.IsZero() && b.before.IsZero() {
				t.Fatalf("%q: no bound", value)
			}
			if b.after.After(now) || b.before.After(now) || (!b.after.IsZero() && !b.before.IsZero() && !b.after.Before(b.before)) {
				t.Fatalf("%q: bad bounds %+v", value, b)
			}
		}
	})
}

func TestNarrowRange(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	if _, _, err := narrowRange(time.Time{}, time.Time{}, now, []ageBound{{before: now.Add(-time.Hour)}}); err != errOpenRange {
		t.Fatalf("open range: %v", err)
	}
	start, end, err := narrowRange(time.Time{}, time.Time{}, now, []ageBound{{after: now.Add(-3 * time.Hour)}, {after: now.Add(-5 * time.Hour), before: now.Add(-time.Hour)}})
	if err != nil || !start.Equal(now.Add(-3*time.Hour)) || !end.Equal(now.Add(-time.Hour)) {
		t.Fatalf("narrowed %v to %v: %v", start, end, err)
	}
}
