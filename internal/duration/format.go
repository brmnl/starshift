package duration

import (
	"strconv"
	"strings"
	"time"
)

// Format writes a duration as Parse reads it: pairs of a whole number and
// a unit in descending order, such as 30s, 1m30s or 24h, and 0s for zero.
// A part below one millisecond is left out. A duration below zero is none
// that Parse reads; it is written with its sign.
func Format(d time.Duration) string {
	var pairs strings.Builder
	rest := d
	for _, u := range units() {
		// The parts of a duration below zero are taken from the negative
		// value, because the smallest duration has no positive counterpart.
		n := int64(rest / u.length)
		rest %= u.length
		if n == 0 {
			continue
		}
		if n < 0 {
			n = -n
		}
		pairs.WriteString(strconv.FormatInt(n, 10) + u.name)
	}
	switch {
	case pairs.Len() == 0:
		return "0s"
	case d < 0:
		return "-" + pairs.String()
	default:
		return pairs.String()
	}
}
