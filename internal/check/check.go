// Package check holds the checks of a server that a command makes before
// it uses the server: the requirements of its Docker Engine
// (docs/spec/02-servers-and-ssh.md, HST-032 and HST-033), the identity of
// that engine (HST-034, HST-035), what the server provides to the fixed
// scripts and its state directory (HST-037;
// docs/spec/05-state-locking-and-recovery.md, STA-002), the registries
// that its engine lists as insecure (docs/spec/03-build-and-images.md,
// IMG-004), and the options of the networks that carry the labels of a
// project (docs/spec/11-networking.md, NET-003).
//
// Every check reports in the one form of docs/spec/14-operations.md,
// OPR-023: a Finding with an identifier, a result and a severity. The
// preflight phase of a command that changes servers ends with exit class
// 4 on a blocking finding, and a checking command reports the same
// findings and ends with exit class 7.
//
// A check is a function of what was read from a server: it takes plain
// values and returns its findings, so that every command shares it
// whatever it reads a server for. AskEngine, AskServer and Read are the
// functions that ask a server. They reach it through the engine interface
// and the fixed scripts that their caller gives, change nothing on it and
// take no lock.
package check

import (
	"strings"

	"github.com/brmnl/starshift/internal/exit"
)

// Result is the result of a check (OPR-023).
type Result string

// The results of a check.
const (
	// Pass: the check found what it needs. Observed may carry a fact.
	Pass Result = "pass"
	// Warn: the check found a problem of the severity warning.
	Warn Result = "warn"
	// Fail: the check found a problem of the severity blocking.
	Fail Result = "fail"
	// Skipped: a check that this one depends on did not pass.
	Skipped Result = "skipped"
	// Unknown: no result could be established. It counts as blocking.
	Unknown Result = "unknown"
)

// Severity is the severity of a finding (OPR-023).
type Severity string

// The severities of a finding.
const (
	Info     Severity = "info"
	Warning  Severity = "warning"
	Blocking Severity = "blocking"
)

// The identifiers of the findings of this package. Their areas and names
// are owned by the requirements that the comment of the package names.
const (
	DockerEngine           = "docker.engine"
	DockerLocal            = "docker.local"
	DockerMode             = "docker.mode"
	DockerVersion          = "docker.version"
	DockerCgroup           = "docker.cgroup"
	DockerSecurity         = "docker.security"
	DockerSwarm            = "docker.swarm"
	DockerUserNamespace    = "docker.userns"
	DockerIdentity         = "docker.identity"
	DockerInsecureRegistry = "docker.insecure_registry"
	PlatformTools          = "platform.tools"
	StateDirectory         = "state.directory"
	NameCollision          = "name.collision"
	NetGatewayMode         = "net.gateway_mode"
	NetIPv6Mismatch        = "net.ipv6_network_mismatch"
	NetOptionsDiffer       = "net.network_options_differ"
	NetIPv6KernelDisabled  = "net.ipv6_kernel_disabled"
	NetIPv6RouteHazard     = "net.ipv6_route_hazard"
	NetBindingMismatch     = "net.binding_mismatch"
	NetIngressNotInternal  = "net.ingress_network_not_internal"
	NetExternalMissing     = "net.external_network_missing"
	NetExternalUnsupported = "net.external_network_unsupported"
	NetExternalReserved    = "net.external_network_reserved"
	// NetFirewallExperimental and NetFirewallNone are the findings of the
	// firewall backend of the engine (docs/spec/11-networking.md,
	// NET-032).
	NetFirewallExperimental = "net.firewall_backend_experimental"
	NetFirewallNone         = "net.firewall_backend_none"
)

// The identifiers of the findings of the ingress
// (docs/spec/06-ingress.md, ING-048).
const (
	IngNotRunning            = "ing.not_running"
	IngVersionBelowMinimum   = "ing.version_below_minimum"
	IngModuleMissing         = "ing.module_missing"
	IngModuleIncompatible    = "ing.module_incompatible"
	IngImageUpdateAvailable  = "ing.image_update_available"
	IngSettingsDiffer        = "ing.settings_differ"
	IngImageDiffers          = "ing.image_differs"
	IngImageUnresolved       = "ing.image_unresolved"
	IngImageSignatureInvalid = "ing.image_signature_invalid"
	IngImageIncompatible     = "ing.image_incompatible"
	IngKernelSettingMissing  = "ing.kernel_setting_missing"
	IngAdminExposed          = "ing.admin_exposed"
	IngPointerUnreadable     = "ing.pointer_unreadable"
	IngHostConflict          = "ing.host_conflict"
)

// Finding is the result of one check on one server.
type Finding struct {
	// ID is the identifier of the check, <area>.<condition>.
	ID string
	// Result is the result of the check.
	Result Result
	// Server and Service name what the finding concerns. Each can be
	// empty.
	Server  string
	Service string
	// Observed states what was found, and Expected what the check needs.
	Observed string
	Expected string
	// Remediation states what to do, with a concrete command where one
	// exists. It is empty where nothing is to be done.
	Remediation string
	// Condition names, for a finding of the state directory, the narrower
	// condition that the published list of error codes has a code for:
	// one of the conditions of this package. It is empty otherwise.
	Condition string
}

// The conditions of a finding of the state directory.
const (
	// ConditionMissing: the state directory does not exist, or server
	// setup has not completed it.
	ConditionMissing = "missing"
	// ConditionUnusable: it is no directory, has not its access rights or
	// lies on a file system that is not local.
	ConditionUnusable = "unusable"
	// ConditionOtherEngine: it was set up for another engine.
	ConditionOtherEngine = "other_engine"
	// ConditionUnsupported: its format is one that this version does not
	// read.
	ConditionUnsupported = "unsupported_format"
	// ConditionUnreadable: its file VERSION cannot be parsed.
	ConditionUnreadable = "unreadable"
	// ConditionNotRead: its file VERSION could not be read.
	ConditionNotRead = "not_read"
)

// Severity returns the severity of the finding: info for the results pass
// and skipped, warning for warn, and blocking for fail and unknown.
func (f Finding) Severity() Severity {
	switch f.Result {
	case Warn:
		return Warning
	case Fail, Unknown:
		return Blocking
	default:
		return Info
	}
}

// Blocking reports whether the finding ends the preflight phase of a
// command.
func (f Finding) Blocking() bool {
	return f.Severity() == Blocking
}

// Refusal returns the error of a command that a blocking finding refuses
// in its preflight phase, before anything on a server changed (OPR-023;
// docs/spec/04-deployment-and-releases.md, REL-029). The code of the
// error is the identifier of the finding or, for the state directory,
// the code of its narrower condition. The caller adds the operation and
// the phase.
func (f Finding) Refusal() *exit.StructuredError {
	e := &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.FindingsBlocking,
		Message:  f.sentence(),
		Scope:    exit.Scope{Server: f.Server, Service: f.Service},
		Cause:    "the check " + f.ID + " needs: " + f.Expected,
		Observed: "nothing was changed on any server",
		Next:     []exit.Action{{Action: "correct what the message names, then run the command again"}},
	}
	if f.Remediation != "" {
		e.Next = []exit.Action{{Action: f.Remediation}}
	}
	switch f.ID {
	case DockerEngine:
		e.Code = exit.DockerEngine
	case DockerLocal:
		e.Code = exit.DockerLocal
	case DockerMode:
		e.Code = exit.DockerMode
	case DockerVersion:
		e.Code = exit.DockerVersion
	case DockerCgroup:
		e.Code = exit.DockerCgroup
	case DockerSecurity:
		e.Code = exit.DockerSecurity
	case DockerSwarm:
		e.Code = exit.DockerSwarm
	case DockerIdentity:
		e.Code = exit.DockerIdentity
	case DockerInsecureRegistry:
		e.Code = exit.DockerInsecureRegistry
	case PlatformTools:
		e.Code = exit.PlatformTools
	case NameCollision:
		e.Code = exit.NameCollision
	case NetGatewayMode:
		e.Code = exit.NetGatewayMode
	case NetIPv6RouteHazard:
		e.Code = exit.NetIPv6RouteHazard
	case NetBindingMismatch:
		e.Code = exit.NetBindingMismatch
	case NetExternalMissing:
		e.Code = exit.NetExternalMissing
	case NetExternalReserved:
		e.Code = exit.NetExternalReserved
	case NetExternalUnsupported:
		e.Code = exit.NetExternalUnsupported
	case NetIngressNotInternal:
		e.Code = exit.NetIngressNetworkNotInternal
	case IngNotRunning:
		e.Code = exit.IngNotRunning
	case IngVersionBelowMinimum:
		e.Code = exit.IngVersionBelowMinimum
	case IngModuleMissing:
		e.Code = exit.IngModuleMissing
	case IngModuleIncompatible:
		e.Code = exit.IngModuleIncompatible
	case IngImageUnresolved:
		e.Code = exit.IngImageUnresolved
	case IngImageSignatureInvalid:
		e.Code = exit.IngImageSignatureInvalid
	case IngImageIncompatible:
		e.Code = exit.IngImageIncompatible
	case IngKernelSettingMissing:
		e.Code = exit.IngKernelSettingMissing
	case IngAdminExposed:
		e.Code = exit.IngAdminExposed
	case IngPointerUnreadable:
		e.Code = exit.IngPointerUnreadable
	case IngHostConflict:
		e.Code = exit.IngHostConflict
	case TLSHostSetting:
		e.Code = exit.TLSHostSettingConflict
	case StateDirectory:
		switch f.Condition {
		case ConditionMissing:
			e.Code = exit.StateDirectoryMissing
		case ConditionOtherEngine:
			e.Code = exit.StateOtherEngine
		case ConditionUnsupported:
			e.Code = exit.StateUnsupportedFormat
		case ConditionUnreadable:
			e.Code = exit.StateRecordUnreadable
		case ConditionNotRead:
			e.Code = exit.StateReadFailed
		default:
			e.Code = exit.StateDirectoryUnusable
		}
	}
	return e
}

// sentence states the finding in one sentence that names its server.
func (f Finding) sentence() string {
	text := f.Observed
	if f.Server != "" && !strings.Contains(text, f.Server) {
		text = f.Server + ": " + text
	}
	return text
}

// Blockers returns the blocking findings among the given ones, in their
// order.
func Blockers(findings []Finding) []Finding {
	var blocking []Finding
	for _, finding := range findings {
		if finding.Blocking() {
			blocking = append(blocking, finding)
		}
	}
	return blocking
}

// pass returns the finding of a check that found what it needs.
func pass(id, server, observed, expected string) Finding {
	return Finding{ID: id, Result: Pass, Server: server, Observed: observed, Expected: expected}
}

// fail returns the finding of a check that found a blocking problem.
func fail(id, server, observed, expected, remediation string) Finding {
	return Finding{ID: id, Result: Fail, Server: server, Observed: observed, Expected: expected, Remediation: remediation}
}
