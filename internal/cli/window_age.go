package cli

import (
	"errors"
	"strconv"
	"time"
)

// maxAgo bounds an --mtime or --mmin value so it cannot overflow a
// time.Duration; a range is limited far below this anyway.
const maxAgo = 100 * 365 * 24 * time.Hour

// parseAgo reads an --mtime or --mmin value: a positive whole number of
// units, the length of the range that ends now. Signs are rejected; a range
// that does not end now is --from and --to.
func parseAgo(value string, unit time.Duration) (time.Duration, error) {
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil || n == 0 {
		return 0, errors.New("want a positive whole number")
	}
	if n >= uint64(maxAgo/unit) {
		return 0, errors.New("too large")
	}
	return time.Duration(n) * unit, nil
}
