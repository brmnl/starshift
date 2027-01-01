package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// startTimeout bounds one start of the binary.
const startTimeout = 10 * time.Second

// runStartTime measures the start of "starshift version" as DST-001 states
// it: one start that is not counted, then runs counted starts, whose median
// must not exceed limit.
func runStartTime(ctx context.Context, out io.Writer, binary string, runs int, limit time.Duration) error {
	if binary == "" || runs < 1 || limit <= 0 {
		return errors.New("-binary, a positive -runs and a positive -limit are needed")
	}
	home, err := os.MkdirTemp("", "starttime-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(home) }()
	times := make([]time.Duration, 0, runs)
	for i := 0; i <= runs; i++ {
		took, err := start(ctx, binary, home)
		if err != nil {
			return err
		}
		if i > 0 {
			times = append(times, took)
		}
	}
	m := median(times)
	var parts []string
	for _, t := range times {
		parts = append(parts, fmt.Sprintf("%.1f", float64(t.Microseconds())/1000))
	}
	if _, err := fmt.Fprintf(out, "%d starts of %s version, in ms: %s\nmedian: %.1f ms, limit: %s\n",
		runs, binary, strings.Join(parts, " "), float64(m.Microseconds())/1000, limit); err != nil {
		return err
	}
	if m > limit {
		return fmt.Errorf("the median start time %s exceeds the limit %s of DST-001", m, limit)
	}
	return nil
}

// start runs "starshift version" once with an environment of its own and
// returns the time from the start of the process to its end.
func start(ctx context.Context, binary, home string) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "version") //nolint:gosec // The binary is an argument of the person who runs the command.
	cmd.Env = []string{"HOME=" + home, "XDG_STATE_HOME=" + home, "XDG_CACHE_HOME=" + home, "XDG_RUNTIME_DIR=" + home, "NO_COLOR=1"}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	begun := time.Now()
	err := cmd.Run()
	took := time.Since(begun)
	if err != nil {
		return 0, fmt.Errorf("%s version: %w: %s", binary, err, strings.TrimSpace(stderr.String()))
	}
	if !strings.Contains(stdout.String(), "Version:") {
		return 0, fmt.Errorf("%s version printed %q, which names no version", binary, stdout.String())
	}
	return took, nil
}

// median returns the median of the durations: the middle one of an odd
// number, the mean of the two middle ones of an even number.
func median(times []time.Duration) time.Duration {
	if len(times) == 0 {
		return 0
	}
	sorted := slices.Clone(times)
	slices.Sort(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}
