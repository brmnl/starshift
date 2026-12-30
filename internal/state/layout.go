package state

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The files and directories of the state directory that have a fixed name.
// Every path of this package is relative to the state directory and uses
// the slash as its separator.
const (
	// VersionFile holds the format of the state directory and the identity
	// of the Docker Engine it was set up for.
	VersionFile = "VERSION"
	// AuditFile is the audit log.
	AuditFile = "audit.jsonl"
	// EarlierAuditFile is the earlier generation of the audit log.
	EarlierAuditFile = "audit.jsonl.1"
	// LocksDir holds the lock files. Nothing below it is ever deleted,
	// renamed or replaced.
	LocksDir = "locks"
	// AuditLockFile is the lock file of one append to the audit log.
	AuditLockFile = LocksDir + "/audit.lock"
	// IngressDir holds the ingress configuration.
	IngressDir = "ingress"
	// LiveFile is the copy of the main file of the live generation.
	LiveFile = IngressDir + "/live.caddy"
	// ActivationFile is the marker of the last activation.
	ActivationFile = IngressDir + "/activation.json"
	// GenerationsDir holds one directory per generation of the ingress
	// configuration.
	GenerationsDir = IngressDir + "/gen"
	// ProjectsDir holds one directory per project.
	ProjectsDir = "projects"
)

// Lock names the files of one lock.
type Lock struct {
	// File is the lock file, on which the kernel lock is held.
	File string
	// StepFile is the lock file of the step lock.
	StepFile string
	// HolderFile names the operation that holds the lock.
	HolderFile string
	// EvictFile is the request for an eviction of the holder.
	EvictFile string
	// FreezeFile is the freeze of the lock.
	FreezeFile string
}

// ServerLock returns the files of the server-wide lock. Its freeze applies
// to every lock of the server.
func ServerLock() Lock {
	return Lock{
		File:       LocksDir + "/server.lock",
		StepFile:   LocksDir + "/server.step.lock",
		HolderFile: "server.holder",
		EvictFile:  "server.evict",
		FreezeFile: "freeze",
	}
}

// NameError reports a value that is not a valid name of its kind. Such a
// value never becomes part of a path.
type NameError struct {
	// Kind is what the value should name, for example "project".
	Kind string
	// Value is the refused value.
	Value string
}

// Error returns the message with the value in quoted form.
func (e *NameError) Error() string {
	return fmt.Sprintf("%q is not a valid %s", e.Value, e.Kind)
}

// ValidName reports whether s is a valid name of a project, an environment
// or a service: 1 to 32 characters, lower-case letters, digits and
// hyphens, starting with a letter and ending with a letter or a digit.
func ValidName(s string) bool {
	if len(s) < 1 || len(s) > 32 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9', c == '-':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return s[len(s)-1] != '-'
}

// ValidRelease reports whether s has the form of a release identifier:
// eight digits, six digits and eight lower-case hexadecimal characters,
// joined with hyphens.
func ValidRelease(s string) bool {
	if len(s) != 24 || s[8] != '-' || s[15] != '-' {
		return false
	}
	return isDigits(s[:8]) && isDigits(s[9:15]) && isHex(s[16:])
}

// ValidOperation reports whether s has the form of an operation
// identifier: 32 lower-case hexadecimal characters.
func ValidOperation(s string) bool {
	return len(s) == 32 && isHex(s)
}

func isDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isHex(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Namespace is a project and an environment, which together name
// everything that starshift creates for them on a server. The zero value
// is not valid: its paths have empty components, which the fixed scripts
// refuse. NewNamespace returns a valid one.
type Namespace struct {
	project     string
	environment string
}

// NewNamespace returns the namespace of a project and an environment. It
// refuses a name that is not valid, so that no path of the namespace
// leaves its directories.
func NewNamespace(project, environment string) (Namespace, error) {
	if !ValidName(project) {
		return Namespace{}, &NameError{Kind: "project name", Value: project}
	}
	if !ValidName(environment) {
		return Namespace{}, &NameError{Kind: "environment name", Value: environment}
	}
	return Namespace{project: project, environment: environment}, nil
}

// Project returns the project name.
func (n Namespace) Project() string { return n.project }

// Environment returns the environment name.
func (n Namespace) Environment() string { return n.environment }

// Dir returns the directory of the state of the project and environment.
func (n Namespace) Dir() string {
	return ProjectsDir + "/" + n.project + "/" + n.environment
}

// LockDir returns the directory of the lock files of the project and
// environment.
func (n Namespace) LockDir() string {
	return LocksDir + "/" + n.project + "/" + n.environment
}

// Lock returns the files of the lock of the project and environment.
func (n Namespace) Lock() Lock {
	return Lock{
		File:       n.LockDir() + "/lock",
		StepFile:   n.LockDir() + "/step.lock",
		HolderFile: n.Dir() + "/holder",
		EvictFile:  n.Dir() + "/evict",
		FreezeFile: n.Dir() + "/freeze",
	}
}

// ReleasesDir returns the directory of the release records.
func (n Namespace) ReleasesDir() string { return n.Dir() + "/releases" }

// ServicesDir returns the directory of the service records.
func (n Namespace) ServicesDir() string { return n.Dir() + "/services" }

// StatefulDir returns the directory of the records of stateful services
// and of the gates of their updates.
func (n Namespace) StatefulDir() string { return n.Dir() + "/stateful" }

// HooksDir returns the directory of the gates of releases.
func (n Namespace) HooksDir() string { return n.Dir() + "/hooks" }

// LogsDir returns the directory of the kept log tails.
func (n Namespace) LogsDir() string { return n.Dir() + "/logs" }

// logTime is the form of the time in the name of a kept log tail: the
// date and the time in UTC, in whole seconds.
const logTime = "20060102T150405Z"

// logContainer is the number of characters of the identifier of a
// container that the name of a kept log tail holds.
const logContainer = 12

// LogFile returns the file of the kept log tail of a container of a
// service: the time at which the tail was kept, the service and the first
// 12 characters of the identifier of the container. The identifier is the
// one that Docker Engine gave: lower-case hexadecimal characters.
func (n Namespace) LogFile(at time.Time, service, container string) (string, error) {
	if !ValidName(service) {
		return "", &NameError{Kind: "service name", Value: service}
	}
	if len(container) < logContainer || !isHex(container) {
		return "", &NameError{Kind: "container identifier", Value: container}
	}
	return n.LogsDir() + "/" + at.UTC().Format(logTime) + "-" + service + "-" + container[:logContainer] + ".log", nil
}

// ParseLogFile returns the time, the service and the first characters of
// the identifier of the container that the name of a file in the
// directory of the kept log tails states. It reports false for a name that
// LogFile does not produce.
func ParseLogFile(name string) (at time.Time, service, container string, ok bool) {
	base, found := strings.CutSuffix(name, ".log")
	if !found || len(base) < len(logTime)+1 || base[len(logTime)] != '-' {
		return time.Time{}, "", "", false
	}
	at, err := time.Parse(logTime, base[:len(logTime)])
	if err != nil {
		return time.Time{}, "", "", false
	}
	rest := base[len(logTime)+1:]
	cut := strings.LastIndexByte(rest, '-')
	if cut < 0 {
		return time.Time{}, "", "", false
	}
	service, container = rest[:cut], rest[cut+1:]
	if !ValidName(service) || len(container) != logContainer || !isHex(container) {
		return time.Time{}, "", "", false
	}
	return at.UTC(), service, container, true
}

// Dirs returns every directory of the state of the project and
// environment, each parent before its children.
func (n Namespace) Dirs() []string {
	return []string{n.Dir(), n.ReleasesDir(), n.ServicesDir(), n.StatefulDir(), n.HooksDir(), n.LogsDir()}
}

// ReleaseFile returns the file of the release record with the sequence
// number seq, which starts at 1.
func (n Namespace) ReleaseFile(seq uint64, release string) (string, error) {
	if seq == 0 {
		return "", &NameError{Kind: "sequence number", Value: "0"}
	}
	if !ValidRelease(release) {
		return "", &NameError{Kind: "release identifier", Value: release}
	}
	return n.ReleasesDir() + "/" + strconv.FormatUint(seq, 10) + "-" + release + ".json", nil
}

// ParseReleaseFile returns the sequence number and the release identifier
// that the name of a file in the directory of the release records states.
// It reports false for a name that ReleaseFile does not produce.
func ParseReleaseFile(name string) (seq uint64, release string, ok bool) {
	base, found := strings.CutSuffix(name, ".json")
	if !found {
		return 0, "", false
	}
	number, release, found := strings.Cut(base, "-")
	if !found || !isDigits(number) || strings.HasPrefix(number, "0") || !ValidRelease(release) {
		return 0, "", false
	}
	seq, err := strconv.ParseUint(number, 10, 64)
	if err != nil {
		return 0, "", false
	}
	return seq, release, true
}

// ServiceFile returns the file of the record of an application service.
func (n Namespace) ServiceFile(service string) (string, error) {
	if !ValidName(service) {
		return "", &NameError{Kind: "service name", Value: service}
	}
	return n.ServicesDir() + "/" + service + ".json", nil
}

// StatefulFile returns the file of the record of a stateful service.
func (n Namespace) StatefulFile(service string) (string, error) {
	if !ValidName(service) {
		return "", &NameError{Kind: "service name", Value: service}
	}
	return n.StatefulDir() + "/" + service + ".json", nil
}

// UpdateGateFile returns the file of the gate of the pre_update entries of
// a stateful service. No service name contains a dot, so the file never
// has the name of a record.
func (n Namespace) UpdateGateFile(service string) (string, error) {
	if !ValidName(service) {
		return "", &NameError{Kind: "service name", Value: service}
	}
	return n.StatefulDir() + "/" + service + ".hooks.json", nil
}

// ReleaseGateFile returns the file of the gate of the pre-switch entries
// of a release.
func (n Namespace) ReleaseGateFile(release string) (string, error) {
	if !ValidRelease(release) {
		return "", &NameError{Kind: "release identifier", Value: release}
	}
	return n.HooksDir() + "/" + release + ".json", nil
}

// Generation is the number of a generation of the ingress configuration.
// The first generation has the number 1.
type Generation uint64

// Dir returns the directory of the generation.
func (g Generation) Dir() string {
	return GenerationsDir + "/" + strconv.FormatUint(uint64(g), 10)
}

// MainFile returns the main file of the generation.
func (g Generation) MainFile() string { return g.Dir() + "/Caddyfile" }

// SettingsFile returns the file of the server-level settings and of the
// definition of the ingress container.
func (g Generation) SettingsFile() string { return g.Dir() + "/settings.json" }

// SitesDir returns the directory of the site files and site records.
func (g Generation) SitesDir() string { return g.Dir() + "/sites" }

// SiteFile returns the site file of a project and environment.
func (g Generation) SiteFile(n Namespace) string {
	return g.SitesDir() + "/" + n.project + "-" + n.environment + ".caddy"
}

// SiteRecordFile returns the site record of a project and environment.
func (g Generation) SiteRecordFile(n Namespace) string {
	return g.SitesDir() + "/" + n.project + "-" + n.environment + ".json"
}
