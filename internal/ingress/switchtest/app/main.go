//go:build integration

// Command app is an application of the traffic switch harness: A in one
// release, or B. The harness builds it and runs it in a container.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/brmnl/starshift/internal/ingress/switchtest"
)

func main() {
	// The harness reads no exit status: an application that cannot start
	// fails its readiness check, and the message is in the container log.
	if err := switchtest.ServeApp(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "app:", err)
	}
}
