package systrace

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// Kind is the kind of an event.
type Kind string

// The kinds of events.
const (
	// Start: a program is started. Name is its path.
	Start Kind = "start"
	// Process: a process is created. Name is empty.
	Process Kind = "process"
	// Read: a file or folder is opened to be read. Name is its path.
	Read Kind = "read"
	// Change: a file or folder is opened to be written, created, renamed,
	// removed or given another mode, owner or time. Name is its path, or
	// that of the descriptor.
	Change Kind = "change"
	// Socket: a socket is created. Name is the family, such as "inet".
	Socket Kind = "socket"
	// Connect: a connection is opened, or a datagram sent to an address.
	// Name is the address, as "inet 127.0.0.1:80" or "unix /run/x".
	Connect Kind = "connect"
	// Bind: a socket receives an address of its own. Name is the address.
	Bind Kind = "bind"
)

// Event is one request to the kernel, recorded before the kernel answers
// it: also a request that fails is an event.
type Event struct {
	Kind Kind
	Name string
	// Program is the path of the program that made the request, and
	// Process the identifier of its process.
	Program string
	Process int
}

// String returns the event for the message of a test.
func (e Event) String() string {
	return strings.TrimSpace(fmt.Sprintf("%s %s", e.Kind, e.Name)) + " by " + filepath.Base(e.Program)
}

// The requests, options and events of ptrace that the package syscall does
// not name.
const (
	getSyscallInfo = 0x420e
	killWithTracer = 0x100000
	stopOfSyscall  = syscall.SIGTRAP | 0x80
	syscallEntry   = 1
	syscallSeccomp = 3
	// ownThread makes wait4 look only at the processes of this thread,
	// so that it takes no process of another test.
	ownThread = 0x20000000
	allKinds  = 0x40000000
)

// syscallInfo is the structure ptrace_syscall_info of the kernel for the
// entry of a system call, whose form is the same on every architecture.
type syscallInfo struct {
	op     uint8
	_      [3]byte
	_      uint32
	_      [2]uint64
	number uint64
	args   [6]uint64
	_      uint64
}

// Run starts a command, waits until it and every process that it started
// have ended, and returns the events of these processes in their order and
// the status of the command, which is -1 when a signal ended it. What the
// command wrote is complete when Run returns. The error is that of the
// trace, not of the command.
func Run(cmd *exec.Cmd) (events []Event, exit int, err error) {
	type result struct {
		events []Event
		exit   int
		err    error
	}
	done := make(chan result)
	// Every request of ptrace comes from the thread that started the
	// program. The thread ends with the goroutine, because it is never
	// unlocked.
	go func() {
		runtime.LockOSThread()
		t := tracer{programs: map[int]string{}}
		exit, err := t.run(cmd)
		done <- result{events: t.events, exit: exit, err: err}
	}()
	r := <-done
	if cmd.Process != nil {
		// The trace has taken the status of the command already, so this
		// returns an error that says nothing. It waits until the output of
		// the command has been copied. After a trace that failed, the end
		// of the thread has ended the processes.
		_ = cmd.Wait()
	}
	return r.events, r.exit, r.err
}

// tracer is the state of one trace.
type tracer struct {
	events []Event
	// programs holds the path of the program of each process.
	programs map[int]string
	// threads holds, for each thread, the process that it belongs to.
	threads map[int]int
}

func (t *tracer) run(cmd *exec.Cmd) (exit int, err error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Ptrace = true
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	first := cmd.Process.Pid
	t.threads = map[int]int{first: first}
	t.programs[first] = cmd.Path
	var status syscall.WaitStatus
	// The program stops before its first instruction.
	if err := wait(first, &status); err != nil {
		return 0, err
	}
	const options = syscall.PTRACE_O_TRACESYSGOOD | syscall.PTRACE_O_TRACECLONE | syscall.PTRACE_O_TRACEFORK |
		syscall.PTRACE_O_TRACEVFORK | syscall.PTRACE_O_TRACEEXEC | killWithTracer
	if err := syscall.PtraceSetOptions(first, options); err != nil {
		return 0, fmt.Errorf("set the options of the trace: %w", err)
	}
	if err := resume(first, 0); err != nil {
		return 0, err
	}
	for {
		pid, err := waitAny(&status)
		if errors.Is(err, syscall.ECHILD) {
			return exit, nil
		}
		if err != nil {
			return exit, fmt.Errorf("wait for the program: %w", err)
		}
		if status.Exited() || status.Signaled() {
			if pid == first {
				exit = status.ExitStatus()
			}
			continue
		}
		signal := 0
		switch stopped := status.StopSignal(); {
		case stopped == stopOfSyscall:
			if err := t.syscall(pid); err != nil && !errors.Is(err, syscall.ESRCH) {
				return exit, err
			}
		case stopped == syscall.SIGTRAP && status.TrapCause() > 0:
			t.created(pid, status.TrapCause())
		case stopped == syscall.SIGSTOP && t.threads[pid] == 0:
			// The first stop of a new process or thread.
			t.threads[pid] = owner(pid)
		default:
			signal = int(stopped)
		}
		// A process that was killed meanwhile is gone.
		if err := resume(pid, signal); err != nil && !errors.Is(err, syscall.ESRCH) {
			return exit, err
		}
	}
}

// wait waits for one process.
func wait(pid int, status *syscall.WaitStatus) error {
	for {
		_, err := syscall.Wait4(pid, status, 0, nil)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// waitAny waits for the next process or thread of the trace.
func waitAny(status *syscall.WaitStatus) (int, error) {
	for {
		pid, err := syscall.Wait4(-1, status, ownThread|allKinds, nil)
		if !errors.Is(err, syscall.EINTR) {
			return pid, err
		}
	}
}

// resume lets a process run to its next system call.
func resume(pid, signal int) error {
	if err := syscall.PtraceSyscall(pid, signal); err != nil {
		return fmt.Errorf("resume the process %d: %w", pid, err)
	}
	return nil
}

// created notes a process or thread that a process created, and a program
// that it became.
func (t *tracer) created(pid, cause int) {
	process := t.process(pid)
	if cause == syscall.PTRACE_EVENT_EXEC {
		// The process runs the program under the identifier of its first
		// thread.
		if path, err := os.Readlink(procFile(pid, "exe")); err == nil {
			t.programs[process] = path
		}
		return
	}
	message, err := syscall.PtraceGetEventMsg(pid)
	if err != nil {
		return
	}
	child := int(message)
	if owner(child) == child {
		t.threads[child] = child
		t.programs[child] = t.programs[process]
		t.add(pid, Process, "")
		return
	}
	t.threads[child] = process
}

// process returns the process of a thread.
func (t *tracer) process(pid int) int {
	if process := t.threads[pid]; process != 0 {
		return process
	}
	return owner(pid)
}

// add records an event of a thread.
func (t *tracer) add(pid int, kind Kind, name string) {
	process := t.process(pid)
	t.events = append(t.events, Event{Kind: kind, Name: name, Program: t.programs[process], Process: process})
}

// syscall records what a system call asks for, where a table names it.
func (t *tracer) syscall(pid int) error {
	var info syscallInfo
	_, _, errno := syscall.Syscall6(syscall.SYS_PTRACE, getSyscallInfo, uintptr(pid), unsafe.Sizeof(info), uintptr(unsafe.Pointer(&info)), 0, 0) //nolint:gosec // The kernel fills the structure, whose size it is given.
	if errno != 0 {
		return fmt.Errorf("read a system call of the process %d: %w", pid, errno)
	}
	if info.op != syscallEntry && info.op != syscallSeccomp {
		return nil
	}
	if info.number > 1<<31 {
		return nil
	}
	call, found := calls()[int(info.number)]
	if !found {
		return nil
	}
	arg := func(i int) uint64 { return info.args[i] }
	switch call.form {
	case formExec:
		t.add(pid, Start, t.path(pid, call, info))
	case formOpen:
		flags := arg(call.flags)
		if call.form == formOpen && call.how {
			// The flags are the first field of a structure.
			flags = binary.NativeEndian.Uint64(append(memory(pid, arg(call.flags), 8), make([]byte, 8)...))
		}
		kind := Read
		if flags&(syscall.O_WRONLY|syscall.O_RDWR|syscall.O_CREAT|syscall.O_TRUNC) != 0 {
			kind = Change
		}
		t.add(pid, kind, t.path(pid, call, info))
	case formChange:
		t.add(pid, Change, t.path(pid, call, info))
	case formDescriptor:
		t.add(pid, Change, descriptor(pid, arg(0)))
	case formSocket:
		t.add(pid, Socket, family(uint16(arg(0)))) //nolint:gosec // The family of a socket has 16 bits.
	case formConnect, formBind:
		kind := Connect
		if call.form == formBind {
			kind = Bind
		}
		t.add(pid, kind, address(memory(pid, arg(1), int(min(arg(2), 128)))))
	case formSend:
		// A datagram names its address; a connected socket names none.
		if arg(4) != 0 {
			t.add(pid, Connect, address(memory(pid, arg(4), int(min(arg(5), 128)))))
		}
	case formRing:
		t.add(pid, Socket, "io_uring")
	}
	return nil
}

// form says how the arguments of a system call are read.
type form int

const (
	formExec form = iota + 1
	formOpen
	formChange
	// formDescriptor: the call changes the file of its first argument.
	formDescriptor
	formSocket
	formConnect
	formBind
	formSend
	// formRing: the call creates a queue through which requests reach the
	// kernel that no trace sees.
	formRing
)

// call describes a system call: the places of its arguments.
type call struct {
	form form
	// folder is the argument with the folder of a relative path, or -1
	// for the current folder, and name the argument with the path.
	folder int
	name   int
	flags  int
	// how is true where the flags lie in a structure.
	how bool
}

// calls returns the system calls that are recorded, by their numbers.
func calls() map[int]call {
	table := map[int]call{
		syscall.SYS_EXECVE:     {form: formExec, folder: -1},
		sysExecveat:            {form: formExec, folder: 0, name: 1},
		syscall.SYS_OPENAT:     {form: formOpen, folder: 0, name: 1, flags: 2},
		sysOpenat2:             {form: formOpen, folder: 0, name: 1, flags: 2, how: true},
		syscall.SYS_MKDIRAT:    {form: formChange, folder: 0, name: 1},
		syscall.SYS_MKNODAT:    {form: formChange, folder: 0, name: 1},
		syscall.SYS_UNLINKAT:   {form: formChange, folder: 0, name: 1},
		syscall.SYS_SYMLINKAT:  {form: formChange, folder: 1, name: 2},
		syscall.SYS_LINKAT:     {form: formChange, folder: 2, name: 3},
		syscall.SYS_RENAMEAT:   {form: formChange, folder: 2, name: 3},
		sysRenameat2:           {form: formChange, folder: 2, name: 3},
		syscall.SYS_FCHMODAT:   {form: formChange, folder: 0, name: 1},
		sysFchmodat2:           {form: formChange, folder: 0, name: 1},
		syscall.SYS_FCHOWNAT:   {form: formChange, folder: 0, name: 1},
		syscall.SYS_UTIMENSAT:  {form: formChange, folder: 0, name: 1},
		syscall.SYS_TRUNCATE:   {form: formChange, folder: -1},
		syscall.SYS_FTRUNCATE:  {form: formDescriptor},
		syscall.SYS_FCHMOD:     {form: formDescriptor},
		syscall.SYS_FCHOWN:     {form: formDescriptor},
		syscall.SYS_SOCKET:     {form: formSocket},
		syscall.SYS_SOCKETPAIR: {form: formSocket},
		syscall.SYS_CONNECT:    {form: formConnect},
		syscall.SYS_BIND:       {form: formBind},
		syscall.SYS_SENDTO:     {form: formSend},
		sysIoUringSetup:        {form: formRing},
	}
	for number, call := range olderCalls() {
		table[number] = call
	}
	return table
}

// The system calls that the package syscall names on no architecture or
// not on each. Their numbers are the same on amd64 and arm64.
const (
	sysIoUringSetup = 425
	sysOpenat2      = 437
	sysFchmodat2    = 452
)

// path returns the path that a system call names, made absolute.
func (t *tracer) path(pid int, c call, info syscallInfo) string {
	name := text(pid, info.args[c.name])
	if filepath.IsAbs(name) {
		return name
	}
	folder := procFile(pid, "cwd")
	if c.folder >= 0 {
		if at := int32(info.args[c.folder]); at >= 0 { //nolint:gosec // A descriptor has 32 bits.
			folder = procFile(pid, "fd/"+strconv.Itoa(int(at)))
		}
	}
	held, err := os.Readlink(folder)
	if err != nil {
		return name
	}
	return filepath.Join(held, name)
}

// descriptor returns the path of an open file of a process.
func descriptor(pid int, number uint64) string {
	held, err := os.Readlink(procFile(pid, "fd/"+strconv.FormatUint(number, 10)))
	if err != nil {
		return "descriptor " + strconv.FormatUint(number, 10)
	}
	return held
}

// procFile returns the path of a file about a process.
func procFile(pid int, name string) string {
	return "/proc/" + strconv.Itoa(pid) + "/" + name
}

// owner returns the process that a thread belongs to, or 0 for one that
// is gone.
func owner(pid int) int {
	content, err := os.ReadFile(procFile(pid, "status"))
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(content)) {
		if value, found := strings.CutPrefix(line, "Tgid:"); found {
			process, err := strconv.Atoi(strings.TrimSpace(value))
			if err == nil {
				return process
			}
		}
	}
	return 0
}

// memory returns up to length bytes of the memory of a process.
func memory(pid int, at uint64, length int) []byte {
	file, err := os.Open(procFile(pid, "mem"))
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	content := make([]byte, length)
	read, _ := file.ReadAt(content, int64(at)) //nolint:gosec // An address of a program lies in the lower half of the address space.
	return content[:read]
}

// text returns the text that ends with a NUL byte at an address.
func text(pid int, at uint64) string {
	content, _, _ := bytes.Cut(memory(pid, at, syscall.PathMax), []byte{0})
	return string(content)
}

// family returns the name of a family of sockets.
func family(number uint16) string {
	switch number {
	case syscall.AF_UNIX:
		return "unix"
	case syscall.AF_INET:
		return "inet"
	case syscall.AF_INET6:
		return "inet6"
	case syscall.AF_NETLINK:
		return "netlink"
	}
	return "family " + strconv.Itoa(int(number))
}

// address returns the address of a socket as the kernel takes it.
func address(raw []byte) string {
	if len(raw) < 2 {
		return "unknown"
	}
	kind := binary.NativeEndian.Uint16(raw)
	name := family(kind)
	switch {
	case kind == syscall.AF_UNIX:
		path, _, _ := bytes.Cut(raw[2:], []byte{0})
		return name + " " + string(path)
	case kind == syscall.AF_INET && len(raw) >= 8:
		host, _ := netip.AddrFromSlice(raw[4:8])
		return name + " " + netip.AddrPortFrom(host, binary.BigEndian.Uint16(raw[2:])).String()
	case kind == syscall.AF_INET6 && len(raw) >= 24:
		host, _ := netip.AddrFromSlice(raw[8:24])
		return name + " " + netip.AddrPortFrom(host, binary.BigEndian.Uint16(raw[2:])).String()
	}
	return name
}
