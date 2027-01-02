//go:build !linux

package transport

import (
	"context"
	"os"
)

// descendants returns no process: on this system the processes of another
// process are found only with a further program, and starshift starts none
// for it (SEC-014). A process of a jump server whose client was ended then
// ends by itself, at the latest at its own time limit or when the hop
// closes the connection.
func descendants(context.Context, int) []int {
	return nil
}

// writersTo returns no process, for the same reason.
func writersTo(*os.File) []*os.Process {
	return nil
}
