// Package hook runs the hook entries that a project declares under the
// key hooks, on the operator machine (docs/spec/13-hooks.md).
//
// Entries reads the declared entries of every hook point from the
// effective configuration. A Runner runs the entries of one hook point,
// one after another in the order of the list, and stops at the first
// entry that does not succeed (HKS-011). It returns the result of the
// hook point as a value, with the result of every entry.
//
// An entry with in: local is text for /bin/sh: the text of its key run is
// passed as the configuration writes it, as the one operand after "-c" and "--"
// (HKS-005, SEC-015). Nothing else is ever started: no file is looked
// for, and no file runs because of its name, its place or its permission
// bits (HKS-003). The package is one of the three places that use a
// shell.
//
// The entry runs in the folder of the configuration file, without input
// and without a terminal, as the leader of a session and of a process
// group of its own. Its environment is the one of HKS-006 and nothing
// else of the environment of starshift: the variables that every declared
// command takes over, those that pass_environment selects, the secrets of
// the entry (HKS-008) and the variables of HKS-007, whose values the
// caller gives as plain values. A secret reaches an entry through its
// environment only.
//
// An entry is limited by its timeout (HKS-009). When the timeout passes
// or the context of the caller ends, the whole process group of the entry
// is ended in the one way of HKS-014: SIGTERM and, after the kill delay,
// SIGKILL. An entry is a child process of the invocation, which the
// package stop notes: when the invocation ends at once, on a second
// signal, the group is killed without the delay. The start in a session
// of its own, the end of a group and the variables that a declared
// command takes over are those of the package subprocess, which secret
// commands use as well.
//
// What an entry writes to its standard output and its standard error is
// handed to the caller line by line, as it arrives, as events of the
// package output (HKS-022). The caller names the writer that stands
// before the lines, which is where the filter for known secret values of
// the package secret belongs (HKS-023).
//
// The package runs no entry with in: release, keeps no record of entries
// that completed, skips no entry and decides nothing about the command
// that runs a hook point: those parts belong to the deployment.
package hook
