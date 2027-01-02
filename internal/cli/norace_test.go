//go:build !race

package cli

// raceSlowdown is the factor by which the race detector slows the work of
// a test that measures a time. Without it the factor is one.
const raceSlowdown = 1
