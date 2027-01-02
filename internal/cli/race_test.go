//go:build race

package cli

// raceSlowdown is the factor by which the race detector slows the work of
// a test that measures a time: about fourteen for the candidates of a
// large configuration, on the machine on which it was measured.
const raceSlowdown = 20
