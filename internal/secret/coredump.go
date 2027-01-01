package secret

import (
	"fmt"
	"syscall"
)

// DisableCoreDumps sets the limit of the size of a core file of the
// process to zero, the soft and the hard limit, so that the system writes
// no core file of the process and no memory that holds a secret value
// reaches one (docs/spec/12-secrets.md, SCT-030). A lower limit can always
// be set, and a process cannot raise its hard limit again without
// privileges, so the limit holds for the whole life of the process. A
// program that the process starts inherits it.
//
// The program calls it once, at its start, before a secret can be
// resolved.
func DisableCoreDumps() error {
	if err := syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{Cur: 0, Max: 0}); err != nil {
		return fmt.Errorf("set the limit of the size of a core file to 0: %w", err)
	}
	return nil
}
