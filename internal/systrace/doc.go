// Package systrace runs a program of a test and records what the program
// and every process that it starts ask of the kernel: the programs that are
// started, the files that are opened and changed, and the sockets. The
// tests of the security properties use it (docs/spec/16-security.md,
// SEC-027).
//
// It follows the processes with ptrace and runs on Linux, on amd64 and on
// arm64. It reads the system calls that it knows and reports every other
// way to start a program, to change a file or to reach the network as far
// as the tables of this package name it; a system call that no table names
// is not recorded.
//
// It is test support only: no product code imports it.
package systrace
