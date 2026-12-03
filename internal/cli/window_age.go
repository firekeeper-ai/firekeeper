package cli

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// maxAge bounds an --mtime or --mmin value so it cannot overflow a
// time.Duration; a range is limited far below this anyway.
const maxAge = 100 * 365 * 24 * time.Hour

// ageBound is one --mtime or --mmin value as bounds on event time. A zero
// bound is open.
type ageBound struct {
	after, before time.Time
}

// parseAge reads an age the way find's -mtime and -mmin do, in whole units
// back from now: "-N" is within the last N units, "+N" is more than N units
// ago, and "N" is between N and N+1 units ago. Unlike find, ages are exact
// durations, not rounded down to whole units.
func parseAge(value string, unit time.Duration, now time.Time) (ageBound, error) {
	digits, sign := value, byte(0)
	if digits != "" && (digits[0] == '+' || digits[0] == '-') {
		digits, sign = digits[1:], digits[0]
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil {
		return ageBound{}, fmt.Errorf("invalid age %q (want N, -N or +N)", value)
	}
	if n >= uint64(maxAge/unit) {
		return ageBound{}, fmt.Errorf("age %q is too large", value)
	}
	ago := func(k uint64) time.Time { return now.Add(-time.Duration(k) * unit) }
	switch sign {
	case '-':
		return ageBound{after: ago(n)}, nil
	case '+':
		return ageBound{before: ago(n)}, nil
	default:
		return ageBound{after: ago(n + 1), before: ago(n)}, nil
	}
}

var errOpenRange = errors.New("a range needs a start: add --mtime -N, --mmin -N or --from")

// narrowRange intersects start and end (zero when not given; end defaults
// to now) with every age bound, as find ANDs repeated -mtime tests.
func narrowRange(start, end, now time.Time, ages []ageBound) (time.Time, time.Time, error) {
	if end.IsZero() {
		end = now
	}
	for _, a := range ages {
		if !a.after.IsZero() && (start.IsZero() || a.after.After(start)) {
			start = a.after
		}
		if !a.before.IsZero() && a.before.Before(end) {
			end = a.before
		}
	}
	if start.IsZero() {
		return time.Time{}, time.Time{}, errOpenRange
	}
	if !start.Before(end) {
		return time.Time{}, time.Time{}, errors.New("the range is empty")
	}
	return start, end, nil
}
