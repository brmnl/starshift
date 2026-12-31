package subprocess

import (
	"os"
	"strconv"
	"syscall"
)

// descriptors is the directory in which the system lists the open
// descriptors of the process that reads it, on Linux and on macOS.
const descriptors = "/dev/fd"

// firstInherited is the first descriptor above the standard streams.
const firstInherited = 3

// maxScanned bounds the descriptors that are marked one by one where the
// system does not list them.
const maxScanned = 1 << 16

// MarkInherited sets the close-on-exec mark on every descriptor above the
// standard streams that is open in the process, so that no program which
// starshift starts receives a file that was open when starshift itself
// was started (docs/spec/16-security.md, SEC-011). A terminal or a CI
// system can leave such files open, and a hook entry, a secret command
// or the OpenSSH client would inherit each of them: the system keeps a
// descriptor without the mark open in a new program.
//
// The program calls it once, at its start, before it opens a file or
// starts a program. The files that the standard library opens carry the
// mark from their creation, and a command receives its standard streams
// and nothing else, so the descriptors of that moment are the inherited
// ones. The standard streams are not touched: a started program receives
// those that its caller gives it. The files stay open for starshift
// itself, which does not use them.
//
// The descriptors are taken from the list of the system. Where the list
// cannot be read, every number up to the limit of the process for open
// files is marked instead, at most 65536 of them.
func MarkInherited() {
	entries, err := os.ReadDir(descriptors)
	if err != nil {
		markUpTo(scanLimit())
		return
	}
	for _, entry := range entries {
		fd, err := strconv.Atoi(entry.Name())
		if err != nil || fd < firstInherited {
			continue
		}
		// The descriptor with which the list was read is closed by now,
		// and the mark of a descriptor that is not open is refused
		// without an effect.
		syscall.CloseOnExec(fd)
	}
}

// markUpTo sets the mark on every descriptor from the first one above the
// standard streams up to the one before limit.
func markUpTo(limit int) {
	for fd := firstInherited; fd < limit; fd++ {
		syscall.CloseOnExec(fd)
	}
}

// scanLimit returns the number below which the descriptors of the process
// lie: its limit for open files, and at most maxScanned.
func scanLimit() int {
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil || limit.Cur > maxScanned {
		return maxScanned
	}
	return int(limit.Cur)
}
