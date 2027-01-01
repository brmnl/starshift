package systrace

// The numbers of system calls that the package syscall does not name.
const (
	sysRenameat2 = 276
	sysExecveat  = 281
)

// olderCalls returns no system call: this architecture has only the ones
// with a folder.
func olderCalls() map[int]call { return nil }
