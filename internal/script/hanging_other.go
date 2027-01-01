//go:build !linux

package script

// groupProcesses states that this system has no list of processes that
// can be read without another program.
func groupProcesses(int) string {
	return "the list of processes is not available on this system"
}
