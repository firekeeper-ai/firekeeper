package cli

import (
	"errors"
	"strconv"
	"time"
)

// maxAgo bounds an --mtime value so it cannot overflow a time.Duration; a
// range is limited far below this anyway.
const maxAgo = 100 * 365 * 24 * time.Hour

// agoUnits are the suffixes --mtime accepts. A bare number is days, as in
// find's -mtime.
var agoUnits = map[byte]time.Duration{
	'm': time.Minute,
	'h': time.Hour,
	'd': 24 * time.Hour,
	'w': 7 * 24 * time.Hour,
}

var errAgo = errors.New("want a positive whole number with an optional m, h, d or w (such as 90m or 7d)")

// parseAgo reads an --mtime value, the length of the range that ends now:
// a positive whole number with an optional unit ("7", "7d", "90m", "2w").
// Signs are rejected; a range that does not end now is --from and --to.
func parseAgo(value string) (time.Duration, error) {
	digits, unit := value, 24*time.Hour
	if n := len(value); n > 0 {
		if u, ok := agoUnits[value[n-1]]; ok {
			digits, unit = value[:n-1], u
		}
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil || n == 0 {
		return 0, errAgo
	}
	if n >= uint64(maxAgo/unit) {
		return 0, errors.New("too large")
	}
	return time.Duration(n) * unit, nil
}
