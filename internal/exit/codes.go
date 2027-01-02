package exit

// Code is an error code: the stable identifier of one condition, in the
// form <area>.<condition>. A code never changes its meaning and never
// moves to another exit class.
type Code string

// The error codes of starshift. Every error is created with one of these
// constants, and Codes describes each of them: a test fails for a constant
// without a description and for an error that is created with another
// value. A package that reports a new condition adds its code here.
const (
	AuditCommandEndFailed           Code = "audit.command_end_failed"
	AuditEndFailed                  Code = "audit.end_failed"
	AuditStartFailed                Code = "audit.start_failed"
	BuildFailed                     Code = "build.failed"
	BuildNotBuilt                   Code = "build.not_built"
	BuildPrerequisite               Code = "build.prerequisite_missing"
	BuildSourceRefused              Code = "build.source_refused"
	BuildVersionPublished           Code = "build.version_published"
	ConfigAmbiguous                 Code = "config.ambiguous"
	ConfigExists                    Code = "config.exists"
	ConfigInvalid                   Code = "config.invalid"
	ConfigNotFound                  Code = "config.not_found"
	ConfigUnreadable                Code = "config.unreadable"
	ConfigUnsupportedVersion        Code = "config.unsupported_version"
	ConfigWriteFailed               Code = "config.write_failed"
	ConfirmationDeclined            Code = "confirmation.declined"
	ConfirmationRequired            Code = "confirmation.required"
	ContainerNotRemoved             Code = "container.not_removed"
	ContainerNotStopped             Code = "container.not_stopped"
	DeployNotBuilt                  Code = "deploy.not_built"
	DockerCgroup                    Code = "docker.cgroup"
	DockerEngine                    Code = "docker.engine"
	DockerIdentity                  Code = "docker.identity"
	DockerInsecureRegistry          Code = "docker.insecure_registry"
	DockerLocal                     Code = "docker.local"
	DockerMode                      Code = "docker.mode"
	DockerSecurity                  Code = "docker.security"
	DockerSwarm                     Code = "docker.swarm"
	DockerVersion                   Code = "docker.version"
	EngineRequestFailed             Code = "engine.request_failed"
	ExecInputIncomplete             Code = "exec.input_incomplete"
	ExecNotBuilt                    Code = "exec.not_built"
	ExecNotStarted                  Code = "exec.not_started"
	ExecOutcomeUnknown              Code = "exec.outcome_unknown"
	ExecOutputIncomplete            Code = "exec.output_incomplete"
	FindingsBlocking                Code = "findings.blocking"
	HookFailed                      Code = "hook.failed"
	HookNotRecorded                 Code = "hook.not_recorded"
	HookOutcomeUnknown              Code = "hook.outcome_unknown"
	HookTimedOut                    Code = "hook.timed_out"
	ImageDeliveryRefused            Code = "image.delivery_refused"
	ImageNotResolved                Code = "image.not_resolved"
	ImagePlatformMismatch           Code = "image.platform_mismatch"
	ImagePullFailed                 Code = "image.pull_failed"
	ImageReservedLabels             Code = "image.reserved_labels"
	IngAdminExposed                 Code = "ing.admin_exposed"
	IngHostConflict                 Code = "ing.host_conflict"
	IngImageIncompatible            Code = "ing.image_incompatible"
	IngImageSignatureInvalid        Code = "ing.image_signature_invalid"
	IngImageUnresolved              Code = "ing.image_unresolved"
	IngKernelSettingMissing         Code = "ing.kernel_setting_missing"
	IngModuleIncompatible           Code = "ing.module_incompatible"
	IngModuleMissing                Code = "ing.module_missing"
	IngNotRunning                   Code = "ing.not_running"
	IngPointerUnreadable            Code = "ing.pointer_unreadable"
	IngVersionBelowMinimum          Code = "ing.version_below_minimum"
	IngressChangeFailed             Code = "ingress.change_failed"
	IngressChangeRejected           Code = "ingress.change_rejected"
	IngressCreateFailed             Code = "ingress.create_failed"
	IngressNotBuilt                 Code = "ingress.not_built"
	IngressNotInstalled             Code = "ingress.not_installed"
	IngressProblems                 Code = "ingress.problems"
	IngressSwitchUnconfirmed        Code = "ingress.switch_unconfirmed"
	InternalUnexpected              Code = "internal.unexpected"
	InterruptedSignal               Code = "interrupted.signal"
	LockChangeInProgress            Code = "lock.change_in_progress"
	LockFrozen                      Code = "lock.frozen"
	LockHeld                        Code = "lock.held"
	LockLost                        Code = "lock.lost"
	LockReleaseFailed               Code = "lock.release_failed"
	LockSessionFailed               Code = "lock.session_failed"
	LockStatusBusy                  Code = "lock.status_busy"
	LogDirectoryNotPrivate          Code = "log.directory_not_private"
	LogsConnectionLost              Code = "logs.connection_lost"
	LogsNoContainer                 Code = "logs.no_container"
	LogsNoKeptTail                  Code = "logs.no_kept_tail"
	LogsReadFailed                  Code = "logs.read_failed"
	MountInUse                      Code = "mount.in_use"
	MountSourceMissing              Code = "mount.source_missing"
	NameCollision                   Code = "name.collision"
	NetBindingMismatch              Code = "net.binding_mismatch"
	NetExternalMissing              Code = "net.external_network_missing"
	NetExternalReserved             Code = "net.external_network_reserved"
	NetExternalUnsupported          Code = "net.external_network_unsupported"
	NetGatewayMode                  Code = "net.gateway_mode"
	NetIngressNetworkNotInternal    Code = "net.ingress_network_not_internal"
	NetIPv6RouteHazard              Code = "net.ipv6_route_hazard"
	NetworkCreateFailed             Code = "network.create_failed"
	OutputNotWritten                Code = "output.not_written"
	PlanNotBuilt                    Code = "plan.not_built"
	PlanNotConfirmed                Code = "plan.not_confirmed"
	PlanNotObserved                 Code = "plan.not_observed"
	PlatformTools                   Code = "platform.tools"
	PruneDeletionFailed             Code = "prune.deletion_failed"
	PruneNotBuilt                   Code = "prune.not_built"
	PublishFailed                   Code = "publish.failed"
	PublishTagConflict              Code = "publish.tag_conflict"
	RecoverNotBuilt                 Code = "recover.not_built"
	ReleaseNotRecorded              Code = "release.not_recorded"
	RemoveNotBuilt                  Code = "remove.not_built"
	RemoveStepFailed                Code = "remove.step_failed"
	RetentionFailed                 Code = "retention.failed"
	RollbackCurrentReleaseUnknown   Code = "rollback.current_release_unknown"
	RollbackImageUnavailable        Code = "rollback.image_unavailable"
	RollbackLimitedToServices       Code = "rollback.limited_to_services"
	RollbackNoPreviousRelease       Code = "rollback.no_previous_release"
	RollbackNotBuilt                Code = "rollback.not_built"
	RollbackPreviousReleasesDiffer  Code = "rollback.previous_releases_differ"
	RollbackRecordMissing           Code = "rollback.record_missing"
	RollbackRecordUnreadable        Code = "rollback.record_unreadable"
	RollbackSecretNotDeclared       Code = "rollback.secret_not_declared"
	RolloutCreateFailed             Code = "rollout.create_failed"
	RolloutHeldBack                 Code = "rollout.held_back"
	RolloutNotReady                 Code = "rollout.not_ready"
	RunNotBuilt                     Code = "run.not_built"
	RuntimeDirectory                Code = "runtime.directory"
	SSHAuthentication               Code = "ssh.authentication"
	SSHClientMissing                Code = "ssh.client_missing"
	SSHClientUnsupported            Code = "ssh.client_unsupported"
	SSHClosedEarly                  Code = "ssh.closed_early"
	SSHConnectionLost               Code = "ssh.connection_lost"
	SSHControlSocket                Code = "ssh.control_socket"
	SSHForwardingDenied             Code = "ssh.forwarding_denied"
	SSHHostKeyChanged               Code = "ssh.host_key_changed"
	SSHHostKeyRevoked               Code = "ssh.host_key_revoked"
	SSHHostKeyUnknown               Code = "ssh.host_key_unknown"
	SSHIdentityConflict             Code = "ssh.identity_conflict"
	SSHIdentitySecretUnsupported    Code = "ssh.identity_secret_unsupported" //nolint:gosec // The value is an error code and no credential.
	SSHIdentityUnusable             Code = "ssh.identity_unusable"
	SSHImplicitRoot                 Code = "ssh.implicit_root"
	SSHNameTemporary                Code = "ssh.name_temporary"
	SSHNameUnresolved               Code = "ssh.name_unresolved"
	SSHRefused                      Code = "ssh.refused"
	SSHSessionLimit                 Code = "ssh.session_limit"
	SSHTimeout                      Code = "ssh.timeout"
	SSHUnclassified                 Code = "ssh.unclassified"
	SSHUnreachable                  Code = "ssh.unreachable"
	SecretCommandFailed             Code = "secret.command_failed"
	SecretCommandTimeout            Code = "secret.command_timeout"
	SecretEmpty                     Code = "secret.empty"
	SecretFieldMissing              Code = "secret.field_missing"
	SecretFieldNotString            Code = "secret.field_not_string"
	SecretFilePermissions           Code = "secret.file_permissions"
	SecretNotDeliverable            Code = "secret.not_deliverable"
	SecretNotGiven                  Code = "secret.not_given"
	SecretSourceInvalid             Code = "secret.source_invalid"
	SecretSourceMissing             Code = "secret.source_missing"
	SecretTooLarge                  Code = "secret.too_large"
	SecretValueInvalid              Code = "secret.value_invalid"
	ServerClockUnreadable           Code = "server.clock_unreadable"
	ServerLost                      Code = "server.lost"
	ServerUnreachable               Code = "server.unreachable"
	ServiceDisabled                 Code = "service.disabled"
	ServiceKindChanged              Code = "service.kind_changed"
	ServiceNotDeployed              Code = "service.not_deployed"
	ServiceNotRunning               Code = "service.not_running"
	ServiceOnAnotherServer          Code = "service.on_another_server"
	SetupNotBuilt                   Code = "setup.not_built"
	SetupOutcomeUnknown             Code = "setup.outcome_unknown"
	SetupPlatformUnsupported        Code = "setup.platform_unsupported"
	SetupRootUnavailable            Code = "setup.root_unavailable"
	SetupStepFailed                 Code = "setup.step_failed"
	SetupStepRefused                Code = "setup.step_refused"
	SetupStepsPending               Code = "setup.steps_pending"
	StateDirectoryMissing           Code = "state.directory_missing"
	StateDirectoryUnusable          Code = "state.directory_unusable"
	StateOtherEngine                Code = "state.other_engine"
	StateReadFailed                 Code = "state.read_failed"
	StateRecordMissing              Code = "state.record_missing"
	StateRecordTooLarge             Code = "state.record_too_large"
	StateRecordUnreadable           Code = "state.record_unreadable"
	StateUnsupportedFormat          Code = "state.unsupported_format"
	StatusProblems                  Code = "status.problems"
	StatusUnobserved                Code = "status.unobserved"
	TaskAlreadyRunning              Code = "task.already_running"
	TaskFailedToStart               Code = "task.failed_to_start"
	TaskImageUnavailable            Code = "task.image_unavailable"
	TaskImageUnknown                Code = "task.image_unknown"
	TaskMountInUse                  Code = "task.mount_in_use"
	TaskOutcomeUnknown              Code = "task.outcome_unknown"
	TaskStorageMissing              Code = "task.storage_missing"
	TaskTimedOut                    Code = "task.timed_out"
	TimeoutInvocation               Code = "timeout.invocation"
	TLSHostSettingConflict          Code = "tls.host_setting_conflict"
	TransferFailed                  Code = "transfer.failed"
	TrustCertificateAuthority       Code = "trust.certificate_authority"
	TrustFile                       Code = "trust.file"
	TrustFingerprintMismatch        Code = "trust.fingerprint_mismatch"
	TrustKnownHostsCommand          Code = "trust.known_hosts_command"
	TrustLock                       Code = "trust.lock"
	TrustSourceUnreadable           Code = "trust.source_unreadable"
	UsageConflictingOptions         Code = "usage.conflicting_options"
	UsageEmptySelection             Code = "usage.empty_selection"
	UsageEnvironmentRequired        Code = "usage.environment_required"
	UsageFollowLimit                Code = "usage.follow_limit"
	UsageInvalidEnvironmentVariable Code = "usage.invalid_environment_variable"
	UsageInvalidValue               Code = "usage.invalid_value"
	UsageMissingArgument            Code = "usage.missing_argument"
	UsageMissingCommand             Code = "usage.missing_command"
	UsageOptionNotApplicable        Code = "usage.option_not_applicable"
	UsageServerRequired             Code = "usage.server_required"
	UsageUnexpectedArgument         Code = "usage.unexpected_argument"
	UsageUnknownCommand             Code = "usage.unknown_command"
	UsageUnknownEnvironment         Code = "usage.unknown_environment"
	UsageUnknownOption              Code = "usage.unknown_option"
	UsageUnknownTarget              Code = "usage.unknown_target"
	VolumeBindMount                 Code = "volume.bind_mount"
	VolumeChanged                   Code = "volume.changed"
	VolumeCreateFailed              Code = "volume.create_failed"
	VolumeDeletionFailed            Code = "volume.deletion_failed"
	VolumeDeletionUnknown           Code = "volume.deletion_unknown"
	VolumeExternal                  Code = "volume.external"
	VolumeForeign                   Code = "volume.foreign"
	VolumeInUse                     Code = "volume.in_use"
	VolumeMissing                   Code = "volume.missing"
	VolumeNotBuilt                  Code = "volume.not_built"
	VolumeNotFound                  Code = "volume.not_found"
	VolumePathNotCovered            Code = "volume.path_not_covered"
)

// CodeDeclaration states what the published list of error codes says about
// one code.
type CodeDeclaration struct {
	Code Code
	// Classes holds the exit classes that an error with the code can lead
	// to on its own, in ascending order. Most codes have one class.
	Classes []Class
	// Meaning states the condition that the code identifies.
	Meaning string
	// Next states the typical next action.
	Next string
}

// Codes returns the declaration of every error code that this version of
// starshift can report, in ascending order of the codes. The published
// list, docs/reference/error-codes.md, is written from it.
func Codes() []CodeDeclaration {
	return []CodeDeclaration{
		{
			Code:    AuditCommandEndFailed,
			Classes: []Class{Failed},
			Meaning: "The end entry of a command of `exec` could not be appended to the audit log of the server. The command itself completed and ended with the status 0, and the audit log holds its start entry without its end. A command that ended with another status keeps it, and a warning says the same",
			Next:    "Do not run the command again: its work is done. Check the state directory of the server with `starshift server check`",
		},
		{
			Code:    AuditEndFailed,
			Classes: []Class{LiveWithFailures},
			Meaning: "The end entry of an operation that had succeeded could not be appended to the audit log of a server. The change is complete on every targeted server, and the audit log of the server holds the start entry of the operation without its end",
			Next:    "Nothing is to be repeated. Check the state directory of the server with `starshift server check`",
		},
		{
			Code:    AuditStartFailed,
			Classes: []Class{Failed},
			Meaning: "The start entry of an operation could not be appended to the audit log of a server. The operation ended before it changed anything",
			Next:    "Check the server with `starshift server check`, then run the command again",
		},
		{
			Code:    BuildFailed,
			Classes: []Class{Failed},
			Meaning: "The build of an image failed. Nothing was published, and no server was changed; the output of the build, which was shown as it was produced, states the cause",
			Next:    "Correct the cause that the output of the build shows, then run the command again",
		},
		{
			Code:    BuildNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The build needs what this version of `starshift` does not carry out yet: build settings of Release 1 (`build.ssh`, `build.cache_from`, `build.cache_to`, `build: false`), `--skip-hook`, or a service with an image of its own. Nothing was built",
			Next:    "Remove what the message names from the configuration, or use a later version of `starshift`",
		},
		{
			Code:    BuildPrerequisite,
			Classes: []Class{Refused},
			Meaning: "A prerequisite of a build or of the local registry is missing on the operator machine: the docker program, a Docker Engine that answers, Buildx of the minimum version, a usable builder, the containerd image store, Git, registry settings that cover 127.0.0.1, a free port for the local registry, or its image. Every missing prerequisite is reported, and nothing was changed",
			Next:    "Provide what the message names, then run the command again",
		},
		{
			Code:    BuildSourceRefused,
			Classes: []Class{Refused},
			Meaning: "The source of a build was refused: the configuration file is not inside a Git work tree, the working tree has uncommitted changes, the build context holds a submodule or lies outside the work tree, or the context or the Dockerfile is missing in the source. Nothing was built",
			Next:    "Correct what the message names, then run the command again",
		},
		{
			Code:    BuildVersionPublished,
			Classes: []Class{Refused},
			Meaning: "The version is already published in the registry of the image, and `--no-cache` or `--pull` asks for a new build of it. A published version is never replaced. Nothing was built",
			Next:    "Build a new version: commit a change, or supply another version",
		},
		{
			Code:    ConfigAmbiguous,
			Classes: []Class{InvalidConfiguration},
			Meaning: "No path names the configuration file, and the current working directory holds more than one candidate. No file was loaded",
			Next:    "Remove all but one of the files that the message names, or name one with `--config`",
		},
		{
			Code:    ConfigExists,
			Classes: []Class{Refused},
			Meaning: "`init` found a configuration file where it would create one. An existing file is never overwritten, and nothing was written",
			Next:    "Use the file that the message names, or remove it and run `init` again",
		},
		{
			Code:    ConfigInvalid,
			Classes: []Class{InvalidConfiguration},
			Meaning: "The configuration is not valid: the static validation found an error, or a command found that a value of the configuration cannot be used, such as an identity file that does not exist",
			Next:    "Correct the configuration and check it with `starshift config validate`",
		},
		{
			Code:    ConfigNotFound,
			Classes: []Class{InvalidConfiguration},
			Meaning: "No configuration file was found: the current working directory holds no candidate, or the path that `--config` or `STARSHIFT_CONFIG` names does not exist or is empty",
			Next:    "Run the command in the project root, or name the file with `--config` or `STARSHIFT_CONFIG`",
		},
		{
			Code:    ConfigUnreadable,
			Classes: []Class{InvalidConfiguration},
			Meaning: "The configuration file exists and cannot be read: it is a directory or another file that is not regular, it leads out of its directory through a symbolic link, or the account may not read it",
			Next:    "Check the path and the permissions of the file",
		},
		{
			Code:    ConfigUnsupportedVersion,
			Classes: []Class{InvalidConfiguration},
			Meaning: "The format version of the configuration is newer than the versions that this version of `starshift` reads",
			Next:    "Use a version of `starshift` that reads the format version",
		},
		{
			Code:    ConfigWriteFailed,
			Classes: []Class{Failed},
			Meaning: "`init` could not write the configuration file. No part of it was left",
			Next:    "Correct what the cause names, such as the permissions of the directory, then run the command again",
		},
		{
			Code:    ConfirmationDeclined,
			Classes: []Class{Refused},
			Meaning: "A confirmation was declined: by an answer other than the confirming one, by an empty answer or by the end of the input. Nothing was changed for what the question named",
			Next:    "Run the command again and confirm, or give the option that answers the question in advance, such as `--yes`, after reading what the command printed",
		},
		{
			Code:    ConfirmationRequired,
			Classes: []Class{Refused},
			Meaning: "A confirmation was needed and could not be asked for, because standard input and standard error are not both terminals. Nothing was changed for what needed it",
			Next:    "Read what the command printed, then run it again with the option that the message names, such as `--yes`",
		},
		{
			Code:    ContainerNotRemoved,
			Classes: []Class{Failed, Partial, LiveWithFailures},
			Meaning: "The removal of a container was not confirmed after three attempts. The class is 1 for a leftover, before anything else was changed for its service, 5 where the service is left without its container, and 6 for the former container of a service whose new container is current",
			Next:    "Run the command again: it removes the container first. `starshift status` shows the container until then",
		},
		{
			Code:    ContainerNotStopped,
			Classes: []Class{Failed, Partial},
			Meaning: "The container of a service that is stopped on purpose could not be stopped. The service stays recorded as stopped. The class is 5 when its routes answer 503 by then",
			Next:    "Run `starshift service stop` again; `starshift status` shows the service as running while stopped until then",
		},
		{
			Code:    DeployNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The command line or the configuration asks `deploy` for a part that this version of `starshift` does not hold yet: the build of an image, the delivery of an image without a registry, the verification of a signature, the update of a stateful service, or an option of a later part. No server was contacted, and nothing was changed",
			Next:    "Remove what the message names from the command line or the configuration, or use a later version of `starshift`",
		},
		{
			Code:    DockerCgroup,
			Classes: []Class{Refused},
			Meaning: "A server does not use control groups version 2. The check refused before anything was changed on any server",
			Next:    "Start the server with the unified control group hierarchy, then check it with `starshift server check`",
		},
		{
			Code:    DockerEngine,
			Classes: []Class{Refused},
			Meaning: "The account cannot reach the Docker Engine of a server: the `docker` program is missing, the engine does not answer on its socket, or the account may not use the socket. Nothing was changed on any server",
			Next:    "Install or start Docker Engine on the server and add the account to the group of the Docker socket; `starshift server setup` shows the steps",
		},
		{
			Code:    DockerIdentity,
			Classes: []Class{Refused},
			Meaning: "The engine identity of a server is not the one that the project records for it in `.starshift/engines`, or two or more servers that the invocation contacts report the same engine identity. Nothing was changed on any server",
			Next:    "Correct the inventory, or record the new identity of a server whose engine was replaced on purpose with `starshift server trust --replace`",
		},
		{
			Code:    DockerInsecureRegistry,
			Classes: []Class{Refused},
			Meaning: "The Docker Engine of a server, or of the operator machine for a run that publishes to a registry, lists a registry of the configuration as insecure. No request for that registry was sent to that engine, and nothing was changed on any server",
			Next:    "Remove the entry from `insecure-registries` in the settings of the Docker daemon of the server, or use another registry",
		},
		{
			Code:    DockerLocal,
			Classes: []Class{Refused},
			Meaning: "The engine that answers for a server is not the engine of that server: `/var/run/docker.sock` is no Unix socket, or the engine reports another host name or kernel release than the server. Nothing was changed on any server",
			Next:    "Make the `docker` program of the account reach the engine of the server itself, without a relay to another machine",
		},
		{
			Code:    DockerMode,
			Classes: []Class{Refused},
			Meaning: "The engine of a server runs in a mode that is not supported, such as rootless mode. Nothing was changed on any server",
			Next:    "Run Docker Engine as the system service of the server",
		},
		{
			Code:    DockerSecurity,
			Classes: []Class{Refused},
			Meaning: "The built-in seccomp support of the engine of a server is not active. Nothing was changed on any server",
			Next:    "Remove the seccomp setting from the configuration of the Docker daemon of the server, so that the built-in profile applies",
		},
		{
			Code:    DockerSwarm,
			Classes: []Class{Refused},
			Meaning: "The engine of a server is part of a swarm. Nothing was changed on any server",
			Next:    "Leave the swarm on the server, or deploy to another server",
		},
		{
			Code:    DockerVersion,
			Classes: []Class{Refused},
			Meaning: "A server runs a Docker Engine that is older than the minimum version, or reports a version that is not understood. Nothing was changed on any server",
			Next:    "Upgrade Docker Engine on the server to the version that the message names or to a later one",
		},
		{
			Code:    EngineRequestFailed,
			Classes: []Class{Failed, Refused},
			Meaning: "Docker Engine answered a request that observes a server with an error. The class is 4 when nothing was changed on the server before",
			Next:    "Check the server with `starshift server check`, then run the command again",
		},
		{
			Code:    ExecInputIncomplete,
			Classes: []Class{Failed},
			Meaning: "The standard input of `starshift` could not be read to its end, so the command of `exec` received only a part of it, and it ended with the status 0. Its `exit_status` is in the document. A command that ended with another status keeps that status, and a warning with this code states that the input was incomplete",
			Next:    "Find out what the command did with the part that it received, and correct the source of the input before the command is run again",
		},
		{
			Code:    ExecNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The command line asks `exec` for a part that this version of `starshift` does not hold yet: a terminal, raw output, or a variable for one command. No server was contacted, and nothing was changed",
			Next:    "Remove what the message names from the command line, or use a later version of `starshift`",
		},
		{
			Code:    ExecNotStarted,
			Classes: []Class{Failed},
			Meaning: "The command of `exec` could not be started in the container: the image holds no such program, or the user or the directory that the command line names does not exist there. The container is as before",
			Next:    "Name a program, a user and a directory that exist in the container. A shell is used only where the command names one, for example `-- sh -c '<command>'`",
		},
		{
			Code:    ExecOutcomeUnknown,
			Classes: []Class{Partial},
			Meaning: "The outcome of the command of `exec` could not be read: the connection was lost, or the container was stopped or removed while the command ran. The command may still be running in the container, and it ends at the latest when the container stops. Nothing runs it again",
			Next:    "Find out in the service whether the command did its work before it is run again",
		},
		{
			Code:    ExecOutputIncomplete,
			Classes: []Class{Failed},
			Meaning: "A part of the output of the command of `exec` is missing: it could not be written on the operator machine, for example because the disk is full, or its stream from the server ended early. The command itself completed and ended with the status 0. Its `exit_status` is in the result. A command that ended with another status keeps it, and a warning says the same",
			Next:    "Do not use the output as if it were whole. Find out whether the work of the command may be done twice before it is run again",
		},
		{
			Code:    FindingsBlocking,
			Classes: []Class{ProblemsFound},
			Meaning: "A command whose purpose is to check ran to its end, and one or more of its findings are blocking: a check failed, or its result could not be established. The findings are the result of the command; nothing was changed",
			Next:    "Follow the remediation of each blocking finding, then run the command again",
		},
		{
			Code:    HookFailed,
			Classes: []Class{Failed, Partial, LiveWithFailures},
			Meaning: "A hook entry ended with a status other than 0, was ended by a signal or could not be started. No further entry of its hook point ran, and the command did not continue past a hook point up to `post-batch`. The class follows the hook point and what the command had changed: 1 when nothing that is being served changed, 5 when targeted servers are left on different releases, and 6 when every targeted server serves the new release",
			Next:    "Correct the command of the entry, or what it needs to run without input and without a terminal, then run the command again",
		},
		{
			Code:    HookNotRecorded,
			Classes: []Class{Failed, Partial},
			Meaning: "The state of a `pre-switch` entry could not be recorded on a targeted server, before the entry started or after it ended. No container of an application service of the new release was started. An entry whose start could not be recorded did not run. The class is 5 when a stateful service was created before, and otherwise 1. `recover --hooks` reports the code with the class 5 for a server on which the answer could not be recorded",
			Next:    "See what the server holds with `starshift status`, correct the cause and run the command again: it continues the release, and is refused with `hook.outcome_unknown` where the outcome of an entry is then not known",
		},
		{
			Code:    HookOutcomeUnknown,
			Classes: []Class{Refused},
			Meaning: "A hook entry of the project and environment was started on a server and its outcome is not known, so the command was refused before it changed anything. `starshift` never runs such an entry again by itself and never counts it as completed",
			Next:    "State the outcome with `starshift recover --hooks completed`, or let the entry run again with `starshift recover --hooks rerun`, then run the command again",
		},
		{
			Code:    HookTimedOut,
			Classes: []Class{Failed, Partial, LiveWithFailures},
			Meaning: "A hook entry did not end within its `timeout`, or within a shorter limit that the message names. The entry and the processes that it started were ended. The class follows the hook point and what the command had changed, as for `hook.failed`",
			Next:    "Make sure that the entry needs no input and no terminal, or give it a longer `timeout`, then run the command again",
		},
		{
			Code:    ImageDeliveryRefused,
			Classes: []Class{Refused},
			Meaning: "A targeted server cannot pull from the local registry: its SSH server refused the forwarding, the port of the forwarding is in use there, the listener of the forwarding is bound to another address than 127.0.0.1, or the registry settings of its Docker Engine do not reach 127.0.0.1 without TLS. The message names the condition; every condition of every server is reported. No service on any server was touched, and the local registry served nothing through a forwarding that was not verified",
			Next:    "Change the setting that the message names, or configure a registry for the project",
		},
		{
			Code:    ImageNotResolved,
			Classes: []Class{Refused},
			Meaning: "A reference of an image could not be resolved to its digest in its registry: the tag or the version does not exist in the repository, the registry cannot be reached from the server that was asked, or it rejects the credentials. No lock was taken, and nothing was changed",
			Next:    "Check the reference, the version and the credentials of the registry, then run the command again",
		},
		{
			Code:    ImagePlatformMismatch,
			Classes: []Class{Refused},
			Meaning: "The image that a server holds under the digest of the release has another operating system or architecture than the declared platform of the server. No service on any server was touched",
			Next:    "Deploy an image that offers the platform of the server, or correct the key `platform` of the server",
		},
		{
			Code:    ImagePullFailed,
			Classes: []Class{Refused},
			Meaning: "A targeted server does not hold an image of the release and could not pull it by its digest. No service on any server was touched; layers that were downloaded stay, and a repeated run continues from them",
			Next:    "Make the image available in its registry and check that the server reaches the registry, then run the command again",
		},
		{
			Code:    ImageReservedLabels,
			Classes: []Class{Refused},
			Meaning: "An image carries a label of the namespace `dev.starshift.` that does not apply to the container that was to be created from it. A container inherits the labels of its image, and these labels state what a container is for `starshift`. No container was created from the image",
			Next:    "Build the image without labels of the namespace `dev.starshift.`, also in its base image, then run the command again",
		},
		{
			Code:    IngAdminExposed,
			Classes: []Class{Failed, Refused, Partial},
			Meaning: "The ingress container of a server has a binding that refers to the port of the administration endpoint of Caddy. The endpoint must stay inside the container. A new ingress container that shows it is removed. The class is 5 when the operation had already changed something on the server",
			Next:    "Run `starshift ingress setup`, which replaces the ingress container",
		},
		{
			Code:    IngHostConflict,
			Classes: []Class{Failed, Refused},
			Meaning: "A host name of a route belongs to another project and environment on the server. The class is 4 in the preflight phase, where nothing was changed on any server, and 1 when the comparison under the server-wide lock finds the conflict: the ingress configuration is unchanged then",
			Next:    "Use another host name, or remove the route from the other project and environment and deploy it first",
		},
		{
			Code:    IngImageIncompatible,
			Classes: []Class{Refused},
			Meaning: "The image of the ingress fails a check that is made before it is used: it is built for another platform than the server, it lists no modules of Caddy, or it does not accept the configuration that the ingress would load. Nothing was created or replaced",
			Next:    "Fix an image that passes the checks with the key `ingress.image`, or remove the key so that the image of the project is used",
		},
		{
			Code:    IngImageSignatureInvalid,
			Classes: []Class{Refused},
			Meaning: "`cosign` on the operator machine did not confirm the signature of the image of the ingress within its limit. The image is not used, and nothing was created or replaced",
			Next:    "Check the image and its digest; an image of the project carries the signature of the image workflow of the project",
		},
		{
			Code:    IngImageUnresolved,
			Classes: []Class{Refused},
			Meaning: "An ingress is to be created, and the registry did not answer the Docker Engine of the server which image the tag names, or the image could not be pulled by its digest. Nothing was created",
			Next:    "Check that the server reaches the registry, or fix an image by its digest with the key `ingress.image`, then run the command again",
		},
		{
			Code:    IngKernelSettingMissing,
			Classes: []Class{Refused},
			Meaning: "The kernel of a server does not provide the setting `net.ipv4.tcp_migrate_req`, which the ingress container is created with. Nothing was created or stopped",
			Next:    "Use a server with a kernel of version 5.14 or later",
		},
		{
			Code:    IngModuleIncompatible,
			Classes: []Class{Refused},
			Meaning: "The switch module of the ingress image, or of the running ingress, is of a line that this build of `starshift` does not support. Nothing was changed",
			Next:    "Use an image of a supported line, or a version of `starshift` that supports the line of the server",
		},
		{
			Code:    IngModuleMissing,
			Classes: []Class{Refused},
			Meaning: "The ingress image, or the running ingress, holds no switch module. `starshift` has no other mechanism for the traffic switch and never falls back to one. Nothing was changed",
			Next:    "Fix an image with the switch module with the key `ingress.image`, built by the recipe of the documentation, or remove the key so that the image of the project is used",
		},
		{
			Code:    IngNotRunning,
			Classes: []Class{Refused, Partial},
			Meaning: "The ingress of a server is installed and its container is absent or does not run, or a file that it starts from cannot be read. No operation of a project creates, starts or repairs it. The class is 5 when the operation had already changed something on the server",
			Next:    "Run `starshift ingress setup`",
		},
		{
			Code:    IngPointerUnreadable,
			Classes: []Class{Refused},
			Meaning: "The pointer file of a service with a route is missing or does not hold exactly one upstream alias. A running ingress keeps forwarding to the container that it read last. A run that handles the service is refused",
			Next:    "Run `starshift recover` for the project and environment",
		},
		{
			Code:    IngVersionBelowMinimum,
			Classes: []Class{Refused},
			Meaning: "The ingress image, or the running ingress, holds a version of Caddy below the minimum supported version. Nothing was changed",
			Next:    "Use an image with a supported version of Caddy",
		},
		{
			Code:    IngressChangeFailed,
			Classes: []Class{Failed, Partial},
			Meaning: "A step of a change of the shared ingress failed on a server: the ingress network, the attachment of the ingress container, a file of the ingress configuration or the pointer file of a service. The container that served before keeps serving. The class is 5 when the outcome of the step is not known",
			Next:    "Correct the cause that the error names, then run the command again",
		},
		{
			Code:    IngressChangeRejected,
			Classes: []Class{Failed, Partial},
			Meaning: "Caddy rejected a change of the ingress configuration, at the check or when it loaded. What is being served is unchanged, and the generation was discarded. The class is 5 when `service stop` has recorded the service as stopped and its container keeps serving",
			Next:    "Correct what the message of Caddy names, then run the command again",
		},
		{
			Code:    IngressCreateFailed,
			Classes: []Class{Failed},
			Meaning: "The ingress of a server could not be created: a network, a volume or the container could not be created, or the new container failed its check and was removed. The ingress is not installed, and no service was touched",
			Next:    "Correct the cause that the error names, such as a port of the server that is in use, then run the command again",
		},
		{
			Code:    IngressNotBuilt,
			Classes: []Class{Refused},
			Meaning: "A command of the shared ingress needs a part that this version of `starshift` does not hold. Nothing was done",
			Next:    "Run the command without the part that the error names, or use a later version of `starshift`",
		},
		{
			Code:    IngressNotInstalled,
			Classes: []Class{Refused},
			Meaning: "A server has no ingress container, so the command has nothing to read there. No server was changed",
			Next:    "Name the servers that have an ingress with `--servers`. A deployment creates the ingress on each server on which a service with a route runs",
		},
		{
			Code:    IngressProblems,
			Classes: []Class{ProblemsFound},
			Meaning: "`ingress status` read every selected server and found a problem with a shared ingress: it is not installed although the configuration places a route on the server, it does not run, the outcome of its last change is unknown, or a blocking finding applies. Nothing was changed",
			Next:    "Follow the remediation of each finding, then run `starshift ingress status` again",
		},
		{
			Code:    IngressSwitchUnconfirmed,
			Classes: []Class{Partial},
			Meaning: "The ingress did not confirm a traffic switch within 60 seconds. The pointer file names the new container, which is current; both containers keep running, and nothing was stopped",
			Next:    "Run the command again: it asks the ingress to load the pointer file, drains the former container and retires it",
		},
		{
			Code:    InternalUnexpected,
			Classes: []Class{Failed, Partial},
			Meaning: "An internal error occurred. The class is 1 when no server was changed before it",
			Next:    "Run the command again. If the error persists, report it with the output of `starshift version`",
		},
		{
			Code:    InterruptedSignal,
			Classes: []Class{Interrupted, Terminated},
			Meaning: "An interrupt or termination signal ended the command before its work was complete. The class is 130 after SIGINT and 143 after SIGTERM or SIGHUP",
			Next:    "Run the command again; after a second signal, or where servers were changed, look at `starshift status` first",
		},
		{
			Code:    LockChangeInProgress,
			Classes: []Class{Refused},
			Meaning: "A lock could not be taken, because a file change of an earlier operation was still in progress on a server after `60s`",
			Next:    "Run the command again. If it is refused again, look on the server for the process that holds the step lock",
		},
		{
			Code:    LockFrozen,
			Classes: []Class{Refused},
			Meaning: "A freeze of the project and environment, or of the whole server, refuses every command that takes a lock",
			Next:    "Remove the freeze with `starshift lock unfreeze` when its reason has ended",
		},
		{
			Code:    LockHeld,
			Classes: []Class{Refused},
			Meaning: "Another operation holds the lock of the project and environment, or the server-wide lock, on a server",
			Next:    "Run the command again when the operation has ended, or let it wait with `--lock-wait`; `starshift lock status` shows the holder",
		},
		{
			Code:    LockLost,
			Classes: []Class{Failed, Refused, Partial},
			Meaning: "The operation lost its lock on a server and made no further change there. The class is 4 when the operation had changed nothing before, and 1 when a deletion of volumes had begun and no volume was deleted",
			Next:    "Look at `starshift status`, then run the command again, or use `starshift rollback` or `starshift recover`. No waiting time is needed",
		},
		{
			Code:    LockReleaseFailed,
			Classes: []Class{LiveWithFailures},
			Meaning: "A lock of an operation that had succeeded was not released in an orderly way. The change is complete on every targeted server, and the lock becomes free by itself",
			Next:    "Nothing is to be repeated. `starshift lock status` shows the lock",
		},
		{
			Code:    LockSessionFailed,
			Classes: []Class{Refused},
			Meaning: "The session that takes a lock on a server could not be started or failed before it held the lock",
			Next:    "Check the server with `starshift server check`",
		},
		{
			Code:    LockStatusBusy,
			Classes: []Class{Refused},
			Meaning: "The status of a lock could not be read on a server, because a lock was being taken or given up there for longer than `5s`. The lock was not tried, and nothing was changed",
			Next:    "Run the command again. If it is refused again, look on the server for the process that holds the step lock",
		},
		{
			Code:    LogDirectoryNotPrivate,
			Classes: []Class{Refused},
			Meaning: "A folder of `starshift` that holds the local log files exists and grants access to the group or to others",
			Next:    "Set the mode of the named folder to 0700",
		},
		{
			Code:    LogsConnectionLost,
			Classes: []Class{Failed},
			Meaning: "The connection to a server was lost while `logs --follow` followed its containers, and every stream that remained ended this way. The lines that were received were printed. Nothing was changed",
			Next:    "Run the command again; `--since` with the time of the last line continues from there",
		},
		{
			Code:    LogsNoContainer,
			Classes: []Class{Failed},
			Meaning: "No container matches the selection of `logs` on any selected server. The log of a container exists as long as the container: the logs of removed containers are not available",
			Next:    "See which containers exist with `starshift status --containers --all`; `starshift logs <service> --kept` prints the kept log tail of a container that failed",
		},
		{
			Code:    LogsNoKeptTail,
			Classes: []Class{Failed},
			Meaning: "No selected server has a kept log tail of the service that `logs --kept` names",
			Next:    "See the kept log tails of the servers with `starshift status`",
		},
		{
			Code:    LogsReadFailed,
			Classes: []Class{Failed},
			Meaning: "The Docker Engine of a server refused to return the log of a container, for another reason than a log driver that cannot be read. The logs of the other containers were printed. Nothing was changed",
			Next:    "Check the server with `starshift server check`, then run the command again",
		},
		{
			Code:    MountInUse,
			Classes: []Class{Failed, Refused},
			Meaning: "A container other than the current container of a service has a volume or a bind mount of that service mounted for writing, and the mount is not declared as shared. Nothing was changed for the service. The class is 4 when the check refused before anything was changed on the server",
			Next:    "Stop the other container, or declare the mount as shared where the application allows it",
		},
		{
			Code:    MountSourceMissing,
			Classes: []Class{Failed, Refused},
			Meaning: "The source of a bind mount does not exist on a server. Nothing creates it, and no container was created. The class is 4 when the check refused before anything was changed on the server",
			Next:    "Create the directory or file on the server with the owner and the mode that the container needs, or correct the configuration",
		},
		{
			Code:    NameCollision,
			Classes: []Class{Failed, Refused, Partial},
			Meaning: "An object without the labels of the project and environment holds a name that `starshift` needs: the name of a container, or the name of a managed volume. The object is never used, changed or removed. The class is 4 when the check refused before anything was changed on the server, and 5 when a stop-first replacement had retired the container that was serving",
			Next:    "Remove or rename the named object, then run the command again",
		},
		{
			Code:    NetBindingMismatch,
			Classes: []Class{Failed, Refused, Partial},
			Meaning: "The port bindings that the Docker Engine reports for a new container differ from the expected ones. A new ingress container that shows the difference is removed. The class is 5 when the operation had already changed something on the server",
			Next:    "Free the ports on the server, or change the bindings in the configuration, then run the command again",
		},
		{
			Code:    NetExternalMissing,
			Classes: []Class{Refused},
			Meaning: "A network that a service names under `network.external` does not exist on a server of the service. `starshift` creates no external network. Nothing was changed on any server",
			Next:    "Create the network on the server, or remove the entry from `network.external`, then run the command again",
		},
		{
			Code:    NetExternalReserved,
			Classes: []Class{Refused},
			Meaning: "A network that a service names under `network.external` is the edge network or the ingress network of a project and environment. Only the ingress joins them, and through `routes` a service receives its requests. Nothing was changed on any server",
			Next:    "Remove the entry from `network.external`, then run the command again",
		},
		{
			Code:    NetExternalUnsupported,
			Classes: []Class{Refused},
			Meaning: "A network that a service names under `network.external` is no local network of the driver `bridge`. Nothing was changed on any server",
			Next:    "Name a local network of the driver `bridge`, or remove the entry from `network.external`, then run the command again",
		},
		{
			Code:    NetGatewayMode,
			Classes: []Class{Refused},
			Meaning: "A network that carries the labels of the project and environment has, for an address family, another gateway mode than `nat`. Nothing was changed on any server",
			Next:    "Remove what uses the network with `starshift remove` and deploy again, so that the network is created anew",
		},
		{
			Code:    NetIngressNetworkNotInternal,
			Classes: []Class{Failed, Refused},
			Meaning: "The ingress network of the project and environment exists on a server and is not internal. The ingress container is never attached to such a network",
			Next:    "Remove the project and environment from the server with `starshift remove` and deploy again, so that the network is created anew",
		},
		{
			Code:    NetIPv6RouteHazard,
			Classes: []Class{Refused},
			Meaning: "The IPv6 default route of a server comes from a router advertisement on an interface whose setting `accept_ra` is 1. The command would create a network with IPv6, with which the route is lost, and the server could become unreachable. Nothing was changed on any server",
			Next:    "Set `accept_ra` to 2 for the interface, or configure the route statically. `--allow-ipv6-route-hazard` continues all the same",
		},
		{
			Code:    NetworkCreateFailed,
			Classes: []Class{Failed},
			Meaning: "A network of the project and environment could not be created on a server. No service was touched there; networks that were created stay and are used again",
			Next:    "Correct the cause that the error names, such as exhausted address pools of the engine, then deploy again",
		},
		{
			Code:    OutputNotWritten,
			Classes: []Class{Failed, LiveWithFailures},
			Meaning: "The result of the command could not be written to standard output, for example because the disk is full. The class is 6 when the change of the command is complete on every targeted server, and 1 for a command that changes no server. The error states what the command did",
			Next:    "Correct the cause. With class 6 the command itself is complete and is not to be repeated; `starshift status` shows what the servers hold",
		},
		{
			Code:    PlanNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The plan holds something that this version of `starshift` does not carry out yet: a service that uses a feature of a later milestone, the removal of a service, or `pre-switch` entries with `in: release`. Nothing was changed",
			Next:    "Remove what the message names from the configuration, or use a later version of `starshift`",
		},
		{
			Code:    PlanNotConfirmed,
			Classes: []Class{Refused},
			Meaning: "The plan that was computed under the lock holds what the plan that was shown before did not: for a deployment the removal or the interruption of a service, for a rollback any change, another target or another image. Nothing was changed",
			Next:    "Read the plan that the command printed and run the command again",
		},
		{
			Code:    PlanNotObserved,
			Classes: []Class{Refused},
			Meaning: "The plan of a deployment or of a rollback cannot be computed, because a targeted server could not be observed. Nothing was changed",
			Next:    "Make the server reachable, or limit the command to the other servers with `--servers`",
		},
		{
			Code:    PlatformTools,
			Classes: []Class{Refused},
			Meaning: "A server does not provide what the fixed scripts need: Bash 4.0 or later, `flock` and the named utilities, `stat` and `df` among them. Nothing was changed on any server",
			Next:    "Install the programs that the message names on the server",
		},
		{
			Code:    PruneDeletionFailed,
			Classes: []Class{Failed},
			Meaning: "`prune` did not delete an object of its list on a server. The command continued with the other objects and servers; the summary lists what was deleted and what was not. Nothing that serves was changed",
			Next:    "Correct the cause that the error names, then run `starshift prune` again: it lists what is left",
		},
		{
			Code:    PruneNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The command line asks `prune` for a part that this version of `starshift` does not hold yet: `--skip-hook`. No server was contacted, and nothing was changed",
			Next:    "Remove what the message names from the command line, or use a later version of `starshift`",
		},
		{
			Code:    PublishFailed,
			Classes: []Class{Failed},
			Meaning: "The publication of a built image to its registry failed: the version tag could not be looked up, the push failed, the registry could not be reached or rejected the credentials, or the check after the push found that the registry does not hold the pushed image under the version tag. No server was contacted, and the built image stays in the local image store",
			Next:    "Correct what the message names, then run the command again; a publication that was interrupted is completed by the next run",
		},
		{
			Code:    PublishTagConflict,
			Classes: []Class{Refused},
			Meaning: "The version tag in the registry names another image than the one that was built and checked. Nothing was pushed, and the tag is unchanged: a version tag is never moved",
			Next:    "Build a new version: commit a change, or supply another version",
		},
		{
			Code:    RecoverNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The command line asks `recover` for a part that this version of `starshift` does not hold yet: the report without an option, `--resume`, `--abort` or `--skip-hook`. No server was contacted",
			Next:    "Look at `starshift status`. Run the interrupted command again, which completes the run, or return to the previous release with `starshift rollback`. The outcome of a hook entry is stated with `starshift recover --hooks completed` or `starshift recover --hooks rerun`",
		},
		{
			Code:    ReleaseNotRecorded,
			Classes: []Class{Failed},
			Meaning: "A release that the command line of a command that only reads names is recorded on no selected server that was read. Nothing was changed",
			Next:    "List the releases that the servers record with `starshift releases`",
		},
		{
			Code:    RemoveNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The command line or what a targeted server holds asks `remove` for a part that this version of `starshift` does not hold yet: the withdrawal of routes from the ingress, or `--skip-hook`. Nothing was changed",
			Next:    "Limit the removal with `--services` to services that this version removes, remove what the message names from the command line, or use a later version of `starshift`",
		},
		{
			Code:    RemoveStepFailed,
			Classes: []Class{Failed, Partial},
			Meaning: "A step of a removal failed on a server: a network, an image or a file of the state directory was not deleted. The command stopped there and did not start the next server. The class is 1 when nothing had been removed on the server before, and 5 when the removal was completed in part",
			Next:    "Look at `starshift status`, correct the cause that the error names, then run the same command again: it observes what is left and completes the removal",
		},
		{
			Code:    RetentionFailed,
			Classes: []Class{LiveWithFailures},
			Meaning: "Release records or kept log tails beyond the retention limits could not be read or deleted on a server. The release is live there, and its record is `succeeded`",
			Next:    "Run `starshift prune`, or deploy again: the next deployment that succeeds deletes them",
		},
		{
			Code:    RollbackCurrentReleaseUnknown,
			Classes: []Class{Refused},
			Meaning: "A rollback without a release identifier found a targeted server whose current release is not known, because a release record that is newer than its newest `succeeded` record cannot be read. An older release is never taken in its place. Nothing was changed",
			Next:    "Name the release to return to, as `starshift rollback <release>`, or deploy: a deployment that succeeds makes the current release known again",
		},
		{
			Code:    RollbackImageUnavailable,
			Classes: []Class{Refused},
			Meaning: "An image of the release record that a rollback restores is not on a targeted server and cannot be pulled by its digest. No service on any server was touched",
			Next:    "Make the image available in its registry or on the server, or name a release whose images exist",
		},
		{
			Code:    RollbackLimitedToServices,
			Classes: []Class{Refused},
			Meaning: "The release that a rollback returns to only ever ran for selected services on a targeted server, so no record there states every service, or the release never ran for a selected service there. The message names the services that its records cover. Nothing was changed",
			Next:    "Limit the rollback with `--services` to services that the records cover",
		},
		{
			Code:    RollbackNoPreviousRelease,
			Classes: []Class{Refused},
			Meaning: "A rollback without a release identifier found no previous release on any targeted server. Nothing was changed",
			Next:    "List the recorded releases with `starshift releases` and name one, as `starshift rollback <release>`",
		},
		{
			Code:    RollbackNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The command line asks `rollback` for a part that this version of `starshift` does not hold yet: the dry run of a rollback, or an option of a later part. No server was contacted, and nothing was changed",
			Next:    "Remove what the message names from the command line, or use a later version of `starshift`",
		},
		{
			Code:    RollbackPreviousReleasesDiffer,
			Classes: []Class{Refused},
			Meaning: "A rollback without a release identifier found that the previous releases of the targeted servers are not one release. The message lists the previous release of every server. Nothing was changed",
			Next:    "Name the release to return to, as `starshift rollback <release>`, or limit the rollback with `--servers`",
		},
		{
			Code:    RollbackRecordMissing,
			Classes: []Class{Refused},
			Meaning: "A targeted server holds no `succeeded` record of the release that a rollback returns to. No service on any server was touched",
			Next:    "Limit the rollback with `--servers` to the servers that hold the record, or name a release that every targeted server records",
		},
		{
			Code:    RollbackRecordUnreadable,
			Classes: []Class{Refused},
			Meaning: "The record of the release that a rollback returns to cannot be read on a targeted server, has a later format than this version of `starshift` supports, or states a service in a form that this version does not read. No service on any server was touched",
			Next:    "Use the version of `starshift` that wrote the record, or name another release",
		},
		{
			Code:    RollbackSecretNotDeclared,
			Classes: []Class{Refused},
			Meaning: "A definition in the release record that a rollback restores names a secret that the configuration does not declare. The values of secrets are never restored: they come from the sources of the local configuration. No service on any server was touched",
			Next:    "Declare the secret in the configuration, then run the rollback again",
		},
		{
			Code:    RolloutCreateFailed,
			Classes: []Class{Failed, Partial},
			Meaning: "The new container of a service could not be created or started. The class is 5 when a stop-first replacement leaves a service without a container that was serving before",
			Next:    "Correct the cause that the error names and deploy again",
		},
		{
			Code:    RolloutHeldBack,
			Classes: []Class{Failed, Partial},
			Meaning: "Services were not replaced on a server, because a stateful service that they need has an update that was interrupted or has failed, which a deployment leaves as it is. The other services were handled. The class is 5 when a service of the server was made current with the release",
			Next:    "Settle the update with `starshift service update <service>` or `starshift service update <service> --previous`, then deploy again",
		},
		{
			Code:    RolloutNotReady,
			Classes: []Class{Failed, Partial},
			Meaning: "The new container of a service did not become ready: it exited, Docker restarted it, or the readiness timeout passed. The class is 5 when a stop-first replacement leaves a service without a container that was serving before",
			Next:    "Read the kept log tail with `starshift logs <service> --kept`, correct the cause and deploy again",
		},
		{
			Code:    RunNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The command line or the configuration asks `run` for a part that this version of `starshift` does not hold yet: a form that acts on an earlier run, a detached or an interactive run, raw output, a variable for one command, the image of a version, or a task that would receive secret files or provisioned files. No container was created, and nothing was changed",
			Next:    "Remove what the message names from the command line, or use a later version of `starshift`",
		},
		{
			Code:    RuntimeDirectory,
			Classes: []Class{Refused},
			Meaning: "The private directory of the invocation on the operator machine could not be created or used, or the folder of `starshift` that holds it grants access to the group or to others",
			Next:    "Set the mode of the named folder to 0700, or make sure that `XDG_RUNTIME_DIR` or the temporary directory of the system can be written to",
		},
		{
			Code:    SecretCommandFailed,
			Classes: []Class{Refused},
			Meaning: "The command of a secret ended with a status other than 0, or could not be started. Its output is not shown",
			Next:    "Run `starshift secrets check --show-command-output` on a terminal to see the error output of the command",
		},
		{
			Code:    SecretCommandTimeout,
			Classes: []Class{Refused},
			Meaning: "The command of a secret did not end within its timeout, or within a shorter limit that the message names. The command and the processes it started were ended",
			Next:    "Make sure that the command needs no input, or give the secret a longer `timeout`",
		},
		{
			Code:    SecretEmpty,
			Classes: []Class{Refused},
			Meaning: "The value of a secret has zero bytes after the processing that its `format` and `decode` settings state",
			Next:    "Give the source of the secret a value",
		},
		{
			Code:    SecretFieldMissing,
			Classes: []Class{Refused},
			Meaning: "The JSON Pointer in `field` of a secret selects nothing in the JSON document of its source",
			Next:    "Correct `field` of the secret, or the content of its source",
		},
		{
			Code:    SecretFieldNotString,
			Classes: []Class{Refused},
			Meaning: "The JSON Pointer in `field` of a secret selects a number, a boolean, an object, an array or null, and not a string",
			Next:    "Let `field` select a JSON string, or adapt the content inside the `command` of the secret",
		},
		{
			Code:    SecretFilePermissions,
			Classes: []Class{Refused},
			Meaning: "The permission bits of the file of a secret grant access to the group or to others",
			Next:    "Limit the access to the owner with the command that the error names",
		},
		{
			Code:    SecretNotDeliverable,
			Classes: []Class{Refused},
			Meaning: "The value of a secret cannot be delivered in the form that a consumer declares. As an environment variable, a value is valid UTF-8, holds no NUL byte and has at most 64 KiB",
			Next:    "Give the secret a value that meets the conditions, or deliver it in another form",
		},
		{
			Code:    SecretNotGiven,
			Classes: []Class{Refused},
			Meaning: "A release record of a server names a secret for a service to which the configuration on the operator machine does not give that secret on that server. No secret was resolved for the server, and no running service was touched",
			Next:    "Give the secret to the service in the configuration, or deploy a release whose definition does not name it",
		},
		{
			Code:    SecretSourceInvalid,
			Classes: []Class{Refused},
			Meaning: "The path of the file of a secret does not refer to a regular file, or a relative path leaves the project root",
			Next:    "Let `file` of the secret name a regular file",
		},
		{
			Code:    SecretSourceMissing,
			Classes: []Class{Refused},
			Meaning: "The environment variable of a secret is not set, or the file of a secret does not exist or cannot be read",
			Next:    "Set the variable, or create the file and make it readable for the user who runs `starshift`",
		},
		{
			Code:    SecretTooLarge,
			Classes: []Class{Refused},
			Meaning: "The content that the source of a secret supplies exceeds 1 MiB",
			Next:    "Let the source supply the value alone",
		},
		{
			Code:    SecretValueInvalid,
			Classes: []Class{Refused},
			Meaning: "The content that the source of a secret supplies does not satisfy the `format` or the `decode` setting of the secret",
			Next:    "Correct the content of the source, or set `format: binary` for a value that is not text",
		},
		{
			Code:    ServerClockUnreadable,
			Classes: []Class{Refused},
			Meaning: "The clock of a server could not be read. The times of a release record come from the clock of its server, so the operation ended before it changed anything",
			Next:    "Check the server with `starshift server check`, then run the command again",
		},
		{
			Code:    ServerLost,
			Classes: []Class{Failed, Refused, Partial},
			Meaning: "A request to a server stayed unanswered, or a change of its state directory was not confirmed: the connection to the server was lost, and no further change was made there. The class is 4 when the operation had changed nothing before, and 1 when a deletion of volumes had begun and no volume was deleted",
			Next:    "Look at `starshift status`, then run the command again, or use `starshift rollback` or `starshift recover`. No waiting time is needed",
		},
		{
			Code:    ServerUnreachable,
			Classes: []Class{Refused},
			Meaning: "A targeted server could not be reached before the operation took its locks. Nothing was changed",
			Next:    "Make the server reachable, or limit the command to the other servers with `--servers`",
		},
		{
			Code:    ServiceDisabled,
			Classes: []Class{Refused},
			Meaning: "A command names a service as its target that is disabled in the selected environment",
			Next:    "Select another service, or enable the service in the environment",
		},
		{
			Code:    ServiceKindChanged,
			Classes: []Class{Failed, Refused},
			Meaning: "The configuration declares a service as stateful that exists on a server as an application service. Nothing was changed for the service. The class is 4 when the check refused before anything was changed on the server",
			Next:    "Remove the existing containers of the service with `starshift remove --services <service>`, then deploy again",
		},
		{
			Code:    ServiceNotDeployed,
			Classes: []Class{Refused},
			Meaning: "A command for one service found no record of the service on a server: the service was never deployed there",
			Next:    "Deploy the service with `starshift deploy`",
		},
		{
			Code:    ServiceNotRunning,
			Classes: []Class{Refused},
			Meaning: "A command that needs the running container of a service found the service in another state on the server; the message names the state. No container was created or started, and nothing was changed",
			Next:    "Read the state with `starshift status` and bring the service to the state `running` first",
		},
		{
			Code:    ServiceOnAnotherServer,
			Classes: []Class{Refused},
			Meaning: "A stateful service is to be created on a server for the first time, and another server of the inventory holds its container or its record. A stateful service has one instance, and `starshift` moves no data. Nothing was created on any server",
			Next:    "Place the service on the server that the error names, or move it: back up its data, restore it on the new server, and remove the service from the former one with `starshift remove --servers <server> --services <service>`, which keeps its volumes",
		},
		{
			Code:    SetupNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The command line or the configuration asks `server setup --apply` for a part that this version of `starshift` does not hold yet: hook entries at the hook points `on-failure` and `finally`, or the option `--skip-hook`. No server was contacted, and nothing was changed",
			Next:    "Remove what the message names from the command line or the configuration, or run the script that `starshift server setup` prints as `root` on the server",
		},
		{
			Code:    SetupOutcomeUnknown,
			Classes: []Class{Partial},
			Meaning: "The setup script of `server setup --apply` did not end within its deadline of `15m`, or the invocation was ended while it ran. The script may still run on the server, and what it changed is not known",
			Next:    "Wait until the script has ended on the server, then check the server with `starshift server check` and run `starshift server setup` again: it continues with the pending steps",
		},
		{
			Code:    SetupPlatformUnsupported,
			Classes: []Class{Refused},
			Meaning: "`server setup` found a server that it does not prepare: its operating system is not Linux, its architecture is neither `x86_64` nor `aarch64`, or it has no shell `sh`. Nothing was changed on that server",
			Next:    "Use a Linux server on `x86_64` or `aarch64`",
		},
		{
			Code:    SetupRootUnavailable,
			Classes: []Class{Refused},
			Meaning: "`server setup --apply` cannot run its script as `root` on a server: the account is not `root`, and `sudo -n` is not permitted without a password or is not installed. The cause says which of the two the answer of the server shows. Nothing was changed on that server, and `starshift` never asks for a password for `sudo`",
			Next:    "Run the script that `starshift server setup` prints as `root` on the server, or permit `sudo` without a password for the account; a rule for the one command line `bash --noprofile --norc -s` suffices",
		},
		{
			Code:    SetupStepFailed,
			Classes: []Class{Failed},
			Meaning: "A step of the setup script failed on a server, for example a package manager that ended with an error or an engine that does not answer. The steps that completed before are not undone, and later steps did not run",
			Next:    "Read the line of the script that begins with `failed:`, correct its cause on the server, then run `starshift server setup --apply` again: it continues with the pending steps",
		},
		{
			Code:    SetupStepRefused,
			Classes: []Class{Failed},
			Meaning: "The setup script refused a step on a server before it changed anything of that step, for example because a package would be upgraded or removed, or because the fingerprint of the signing key of Docker differs. The steps that completed before are not undone, and later steps did not run",
			Next:    "Read the line of the script that begins with `refused:`. What it names is left to the administrator of the server",
		},
		{
			Code:    SetupStepsPending,
			Classes: []Class{ProblemsFound},
			Meaning: "`server setup` without `--apply` found a server on which steps of the setup script are pending, or which lacks something for which the command provides no step. The script was printed, and nothing was changed",
			Next:    "Run the printed script as `root` on the server, or run `starshift server setup --apply`; what no step supplies is named with its remedy",
		},
		{
			Code:    SSHAuthentication,
			Classes: []Class{Refused},
			Meaning: "A server accepted none of the identities that the OpenSSH client offered, or none could be offered. Only public key authentication is used",
			Next:    "Make sure that the account exists on the server and accepts a key that the client can offer",
		},
		{
			Code:    SSHClientMissing,
			Classes: []Class{Refused},
			Meaning: "No `ssh` program was found through the absolute entries of `PATH`",
			Next:    "Install the OpenSSH client, version 8.9 or later, or add its folder to `PATH`",
		},
		{
			Code:    SSHClientUnsupported,
			Classes: []Class{Refused},
			Meaning: "The `ssh` program is not the OpenSSH client, is older than version 8.9 or reports no version",
			Next:    "Install the OpenSSH client, version 8.9 or later, and place its folder first in `PATH`",
		},
		{
			Code:    SSHClosedEarly,
			Classes: []Class{Refused},
			Meaning: "On every attempt the other side closed the connection before the SSH identification exchange completed",
			Next:    "Check the SSH service of the server and its limits for new connections, then run the command again",
		},
		{
			Code:    SSHConnectionLost,
			Classes: []Class{Refused, Partial},
			Meaning: "An established connection to a server ended. The class is 4 while nothing was changed on the server, and 5 afterwards",
			Next:    "See what the server holds with `starshift status`; after a change that was in progress, complete it with `starshift recover`",
		},
		{
			Code:    SSHControlSocket,
			Classes: []Class{Refused},
			Meaning: "The control socket of the shared connection to a server could not be created in the runtime directory",
			Next:    "Make sure that `XDG_RUNTIME_DIR` or the temporary directory of the system can be written to",
		},
		{
			Code:    SSHForwardingDenied,
			Classes: []Class{Refused},
			Meaning: "A jump server refused to relay the connection to the next server on the way",
			Next:    "Permit TCP forwarding for the account on the jump server",
		},
		{
			Code:    SSHHostKeyChanged,
			Classes: []Class{Refused},
			Meaning: "A server presented a host key that differs from every key recorded for it",
			Next:    "Obtain the fingerprint of the new key through a trusted channel, then record the key with `starshift server trust --replace`",
		},
		{
			Code:    SSHHostKeyRevoked,
			Classes: []Class{Refused},
			Meaning: "A server presented a host key that a trust source marks as revoked",
			Next:    "Replace the host key of the server, or correct the line that revokes it",
		},
		{
			Code:    SSHHostKeyUnknown,
			Classes: []Class{Refused},
			Meaning: "A server presented a host key that no trust source holds",
			Next:    "Compare the fingerprint with a value obtained through a trusted channel, then record the key with `starshift server trust`",
		},
		{
			Code:    SSHIdentityConflict,
			Classes: []Class{Refused},
			Meaning: "With the operator profile, the SSH configuration of the operator or of the system adds an identity file or a certificate file for a server whose entry in the configuration has `identity`. With `identity`, no other identity is offered, so no connection was opened",
			Next:    "Remove the entry from the SSH configuration of the operator, or run the command with `--ssh-profile isolated`",
		},
		{
			Code:    SSHIdentitySecretUnsupported,
			Classes: []Class{Refused},
			Meaning: "The entry of a server in the configuration has `identity.secret`, which this version of `starshift` does not support. No connection to the server was attempted",
			Next:    "Name a key file under `identity.file` of the server, or leave the server out with `--servers`",
		},
		{
			Code:    SSHIdentityUnusable,
			Classes: []Class{Refused},
			Meaning: "The file of `identity.file` of a server exists, and the OpenSSH client could not use it: the file cannot be read, other accounts can access it, it holds no private key, or the key needs a passphrase that cannot be asked for",
			Next:    "Correct the file or its modes as the error states, or name another file under `identity.file`",
		},
		{
			Code:    SSHImplicitRoot,
			Classes: []Class{Refused},
			Meaning: "With the operator profile, the account for a server or a jump server would be `root`, and the configuration does not name `root` for it. No connection to it was attempted",
			Next:    "Name the account under `user` of the server, or before the address of the jump server under `jump`",
		},
		{
			Code:    SSHNameTemporary,
			Classes: []Class{Refused},
			Meaning: "The resolution of the name of a server failed temporarily on every attempt",
			Next:    "Check the name resolution of the operator machine, then run the command again",
		},
		{
			Code:    SSHNameUnresolved,
			Classes: []Class{Refused},
			Meaning: "The name of a server does not exist",
			Next:    "Correct `host` of the server in the configuration",
		},
		{
			Code:    SSHRefused,
			Classes: []Class{Refused},
			Meaning: "A server refused the connection on every attempt",
			Next:    "Check that the SSH service of the server runs and that `port` names its port",
		},
		{
			Code:    SSHSessionLimit,
			Classes: []Class{Refused},
			Meaning: "A server refused a session of the shared connection, although `starshift` opens at most 8 at the same time",
			Next:    "Set `MaxSessions` of the SSH service of the server to 8 or more",
		},
		{
			Code:    SSHTimeout,
			Classes: []Class{Refused},
			Meaning: "The connection to a server timed out on every attempt, or the authentication did not complete within its time limit",
			Next:    "Check that the server can be reached, or give `--connect-timeout` a longer duration",
		},
		{
			Code:    SSHUnclassified,
			Classes: []Class{Refused},
			Meaning: "The OpenSSH client failed for a reason that `starshift` does not recognise",
			Next:    "Read the text of the client in the error, and check the server with `starshift server check`",
		},
		{
			Code:    SSHUnreachable,
			Classes: []Class{Refused},
			Meaning: "No route leads to a server, or its address family is not available on the operator machine",
			Next:    "Check the network of the operator machine and the address of the server",
		},
		{
			Code:    StateDirectoryMissing,
			Classes: []Class{Refused},
			Meaning: "The state directory of a server does not exist: the server was not set up",
			Next:    "Set the server up with `starshift server setup`",
		},
		{
			Code:    StateDirectoryUnusable,
			Classes: []Class{Refused},
			Meaning: "The state directory of a server, or a lock file in it, is not what it must be: it is a symbolic link, or it is no directory or no regular file, or the owner, the group or the mode of the state directory or of its folder of lock files is not `root`, the group of the Docker socket and `2770`, or it lies on a file system that is not local. Nothing was read through it, and nothing was changed",
			Next:    "Look at the named path on the server, then check the server with `starshift server check`; `starshift server setup` shows the step that corrects the owner, the group and the mode",
		},
		{
			Code:    StateOtherEngine,
			Classes: []Class{Refused},
			Meaning: "The state directory of a server was set up for another Docker Engine than the one that answers. Nothing was changed on any server",
			Next:    "Run `starshift server setup`, which repairs the state directory for the engine that answers after a confirmation",
		},
		{
			Code:    StateReadFailed,
			Classes: []Class{Failed},
			Meaning: "The state directory of a server could not be read: the fixed script that reads it failed, did not end within its deadline, or answered in a form that is not understood, or the server did not state the owner, the group and the mode of the state directory. Nothing was changed",
			Next:    "Check the server with `starshift server check`, then run the command again",
		},
		{
			Code:    StateRecordMissing,
			Classes: []Class{Refused},
			Meaning: "A service has containers on a server and no record in the state directory. The containers are not cleared, and the run that would handle the service was refused with nothing changed",
			Next:    "Look at `starshift status`. The record is written new by a deployment that confirms the interruption of the service",
		},
		{
			Code:    StateRecordTooLarge,
			Classes: []Class{Failed, Refused},
			Meaning: "The release record of a server, or the record of a stateful service, would be larger than the 16777216 bytes (16 MiB) that are read of a file of the state directory. The record was not written. The class is 4 when nothing was changed on the server before",
			Next:    "Reduce the definitions of the services that are placed on the server, or place fewer services on it",
		},
		{
			Code:    StateRecordUnreadable,
			Classes: []Class{Refused},
			Meaning: "A record of the state directory that the run needs cannot be parsed. It is never repaired silently, and the run was refused with nothing changed",
			Next:    "Follow the repair that the message names for the file",
		},
		{
			Code:    StateUnsupportedFormat,
			Classes: []Class{Refused},
			Meaning: "The state directory of a server has a format that this version of `starshift` does not support",
			Next:    "Run the command with the version of `starshift` that the message names, or a later one",
		},
		{
			Code:    StatusProblems,
			Classes: []Class{ProblemsFound},
			Meaning: "`status` observed every targeted server and found one or more problems: a service that is down, without a container, being replaced or without its record, a leftover, an unhealthy container, drift, an interrupted run or a hook entry with an unknown outcome. Nothing was changed",
			Next:    "Take the next action that the status names for each problem, then run `starshift status` again",
		},
		{
			Code:    StatusUnobserved,
			Classes: []Class{Partial},
			Meaning: "A command that reads what the servers hold could not read a value on a server that it reached: the Docker Engine, the state directory, the locks or the ingress. The values from that source are shown as unknown, and the rest is shown. Nothing was changed",
			Next:    "Check the server with `starshift server check`, then run the command again",
		},
		{
			Code:    TaskAlreadyRunning,
			Classes: []Class{Refused},
			Meaning: "The container of a run of a task runs on the server. A further run of a named task is refused while an earlier run of it runs there, and the container of a running task is not removed. No container was created or changed",
			Next:    "Wait for the earlier run with `starshift run --wait <id>`, end it with `starshift run --cancel <id>`, or start a named task beside it with `--allow-concurrent`",
		},
		{
			Code:    TaskFailedToStart,
			Classes: []Class{Failed},
			Meaning: "The container of a task could not be created or started, and the command of the task did not run. A container that was created is removed, unless the message says that its removal was not confirmed",
			Next:    "Correct the cause that the error names, such as a command that the image does not hold, and run the task again",
		},
		{
			Code:    TaskImageUnavailable,
			Classes: []Class{Refused},
			Meaning: "The server does not hold the image of a task, and the image could not be pulled by its digest. No container was created",
			Next:    "Make the image available to the server, or run the task with the image of a release that the server holds",
		},
		{
			Code:    TaskImageUnknown,
			Classes: []Class{Refused},
			Meaning: "The image that a task runs could not be determined on the server: its base service has no container there and no recorded release that holds its image, the named release is not kept, or a stateful base service has no container. No container was created",
			Next:    "Deploy the base service, or name a release that `starshift releases` lists",
		},
		{
			Code:    TaskMountInUse,
			Classes: []Class{Refused},
			Meaning: "A container on the server has a volume or a bind mount mounted for writing that a task would mount for writing as well, and the mount is not declared as shared. No container was created",
			Next:    "Let the task mount the storage read-only or leave it out, for example with `--no-volumes`, or stop the other container",
		},
		{
			Code:    TaskOutcomeUnknown,
			Classes: []Class{Partial},
			Meaning: "The outcome of a run of a task could not be read: the connection or the lock was lost, the stop of its container was not confirmed, or its container was not found or was never started. The task may have run once and may still run. Nothing starts it again",
			Next:    "Read the state of the run with `starshift run --status <id>`, wait for it with `starshift run --wait <id>` or end it with `starshift run --cancel <id>`, before the task is run again",
		},
		{
			Code:    TaskStorageMissing,
			Classes: []Class{Refused},
			Meaning: "A volume that a task mounts does not exist on the server. A run of a task creates no volume. No container was created",
			Next:    "Deploy the service that declares the volume, create an external volume on the server, or run the task without it",
		},
		{
			Code:    TaskTimedOut,
			Classes: []Class{Failed},
			Meaning: "A task did not end within its time limit. Its container received its stop signal, was killed where it did not exit within its stop timeout, and was removed; the last lines of its log are kept on the server. The work of the task may be half done",
			Next:    "Read the kept log tail that the message names, and run the task again with a longer `--timeout` where it needs more time",
		},
		{
			Code:    TimeoutInvocation,
			Classes: []Class{Failed, Partial, LiveWithFailures},
			Meaning: "The limit of `--timeout` for the work of the invocation was reached. The class follows from what was changed before",
			Next:    "Run the command again with a longer `--timeout`, after `starshift status` where servers were changed",
		},
		{
			Code:    TLSHostSettingConflict,
			Classes: []Class{Refused},
			Meaning: "A deployment that is limited to services gives a host name another value of a setting than the routes of a service that it does not include. The settings `tls`, `redirect_to_https` and `access_log` apply to a host name as a whole. Nothing was changed on any server",
			Next:    "Deploy the services with routes for the host name together, or give them the same value",
		},
		{
			Code:    TransferFailed,
			Classes: []Class{Failed},
			Meaning: "The local registry on the operator machine could not be started, could not take the pushed image, or could not be switched to read-only mode, or a check of it failed. The local registry was removed, no server was contacted, and the built image stays in the local image store",
			Next:    "Check that the Docker Engine of the operator machine reaches a port published on 127.0.0.1, then run the command again",
		},
		{
			Code:    TrustCertificateAuthority,
			Classes: []Class{Refused},
			Meaning: "A trust source names a certificate authority for a server, and no trust source holds a host key that the server offers. `starshift server trust` reads host keys and no certificate, so it cannot tell whether the server is trusted through the authority. Nothing was recorded for the server",
			Next:    "Record nothing for a server that presents a host certificate of the authority; otherwise change the names of the `@cert-authority` line so that they no longer hold the server",
		},
		{
			Code:    TrustFile,
			Classes: []Class{Refused},
			Meaning: "The file `.starshift/known_hosts` of the project, its folder or its lock file cannot be read or written, or is not a regular file below the project root",
			Next:    "Make sure that the folder `.starshift` of the project can be written to and that `known_hosts` and `trust.lock` in it are regular files",
		},
		{
			Code:    TrustFingerprintMismatch,
			Classes: []Class{Refused},
			Meaning: "None of the fingerprints given with `--fingerprint` is the fingerprint of a host key that the server offers. Nothing was recorded for the server",
			Next:    "Obtain the fingerprint of a host key of the server through a trusted channel and compare it with the offered ones, which the message lists",
		},
		{
			Code:    TrustKnownHostsCommand,
			Classes: []Class{Refused},
			Meaning: "With the operator profile, the SSH configuration of the operator names a `KnownHostsCommand` for a server, and no trust source that was read holds a host key that the server offers. The program is not started, so the keys that it holds are not known. Nothing was recorded for the server",
			Next:    "Run the command with `--ssh-profile isolated`, or remove `KnownHostsCommand` for the host from the SSH configuration of the operator",
		},
		{
			Code:    TrustLock,
			Classes: []Class{Refused},
			Meaning: "The lock on `.starshift/trust.lock` was not obtained within 30s, because another invocation was recording trust in the same project. Nothing was recorded",
			Next:    "Run the command again when the other invocation has ended",
		},
		{
			Code:    TrustSourceUnreadable,
			Classes: []Class{Refused},
			Meaning: "With the operator profile, a known hosts file that the OpenSSH client reads for a server exists and cannot be read, or the list of these files cannot be told, and no trust source that was read holds a host key that the server offers. Nothing was recorded for the server",
			Next:    "Make the file a regular file that the account can read, name every file of `UserKnownHostsFile` and `GlobalKnownHostsFile` in the SSH configuration of the operator by an absolute path without a space, or run the command with `--ssh-profile isolated`",
		},
		{
			Code:    UsageConflictingOptions,
			Classes: []Class{Usage},
			Meaning: "Two options contradict each other, or an option that takes one value was given more than once with different values",
			Next:    "Give one of the options, or give the option once",
		},
		{
			Code:    UsageEmptySelection,
			Classes: []Class{Usage},
			Meaning: "A selection of servers or services leaves nothing to act on: it holds only exclusions, its exclusions or operands joined with `+` leave nothing, or none of the selected services runs on a selected server",
			Next:    "Correct the selection; `all,-<term>` selects everything except the term",
		},
		{
			Code:    UsageEnvironmentRequired,
			Classes: []Class{Usage},
			Meaning: "No environment is selected, and the configuration declares more than one environment or the environment `production`",
			Next:    "Select an environment with `--environment`; the message lists the declared ones",
		},
		{
			Code:    UsageFollowLimit,
			Classes: []Class{Usage},
			Meaning: "`logs --follow` selects more containers than are followed at the same time: more than 4 on one server, or more than 32 in total. Nothing was followed",
			Next:    "Narrow the selection with `--services`, `--servers` or `--release`",
		},
		{
			Code:    UsageInvalidEnvironmentVariable,
			Classes: []Class{Usage},
			Meaning: "A recognised environment variable has a value that is not valid",
			Next:    "Set the variable to a valid value, or unset it",
		},
		{
			Code:    UsageInvalidValue,
			Classes: []Class{Usage},
			Meaning: "The value of an option is missing or not valid, a switch was given a value, an argument names nothing, such as a key path that does not exist, or a selection of servers does not fit the command: it is absent where the command needs one, or it names several servers where the command acts on one",
			Next:    "Correct the value as the help of the command states",
		},
		{
			Code:    UsageMissingArgument,
			Classes: []Class{Usage},
			Meaning: "The command line lacks an argument that the command needs: the task or the service of `run`, the command after `--` for a service, or the shell of `completion`",
			Next:    "Add the argument; the help of the command shows its forms",
		},
		{
			Code:    UsageMissingCommand,
			Classes: []Class{Usage},
			Meaning: "The command line names no command, or a command that has subcommands is followed by none of them",
			Next:    "Choose a command from the overview of `starshift --help`, or a subcommand from the help of its command",
		},
		{
			Code:    UsageOptionNotApplicable,
			Classes: []Class{Usage},
			Meaning: "A global option was given to a command that does not accept it",
			Next:    "Leave the option out; the help of the command lists the global options that apply",
		},
		{
			Code:    UsageServerRequired,
			Classes: []Class{Usage},
			Meaning: "The command acts on exactly one server, and more than one server of the service is selected; the message lists them",
			Next:    "Select one of the servers with `--servers`",
		},
		{
			Code:    UsageUnexpectedArgument,
			Classes: []Class{Usage},
			Meaning: "The command line holds an argument that the command does not take, or more arguments than it takes",
			Next:    "Leave the argument out; the help of the command shows its synopsis",
		},
		{
			Code:    UsageUnknownCommand,
			Classes: []Class{Usage},
			Meaning: "The first word of the command line is not a command, or the word after a command that has subcommands is none of them",
			Next:    "Choose a command from the overview of `starshift --help`, or a subcommand from the help of its command",
		},
		{
			Code:    UsageUnknownEnvironment,
			Classes: []Class{Usage},
			Meaning: "The environment that `--environment` names is not declared in the configuration",
			Next:    "Name a declared environment; the message lists them",
		},
		{
			Code:    UsageUnknownOption,
			Classes: []Class{Usage},
			Meaning: "The command line holds an option that the command does not have, or an option of a command before the name of the command",
			Next:    "Choose an option from the help of the command",
		},
		{
			Code:    UsageUnknownTarget,
			Classes: []Class{Usage},
			Meaning: "A term of a selection names nothing that is declared: a name that is no server, group or service, or a pattern that matches nothing",
			Next:    "Choose a name from the list of the message",
		},
		{
			Code:    VolumeBindMount,
			Classes: []Class{Refused},
			Meaning: "An argument of `volume remove` is the path of a bind mount. `starshift` never deletes the source of a bind mount. No server was contacted",
			Next:    "Delete the directory on the server with your own tools, if it is no longer needed",
		},
		{
			Code:    VolumeChanged,
			Classes: []Class{Refused},
			Meaning: "A volume of the confirmed plan of `volume remove` was replaced before the lock was held: a volume of the same name carries other labels. Nothing was deleted",
			Next:    "Find out what created the volume, then run the command again and confirm the new plan",
		},
		{
			Code:    VolumeCreateFailed,
			Classes: []Class{Failed},
			Meaning: "A managed volume of an application service could not be created on a server. No service was touched there; volumes that were created stay and are used again",
			Next:    "Correct the cause that the error names, then deploy again",
		},
		{
			Code:    VolumeDeletionFailed,
			Classes: []Class{Failed, Partial},
			Meaning: "The engine of a server did not delete a volume that `volume remove` requested to delete, for example because a container that uses it has appeared. The volume stays, and nothing further was deleted on any server. The class is 5 when other volumes had been deleted before",
			Next:    "Correct the cause that the error names, then run the command that the error names: it holds the names that are left",
		},
		{
			Code:    VolumeDeletionUnknown,
			Classes: []Class{Partial},
			Meaning: "The deletion of a volume was requested, and its outcome is not known: the connection was lost, or the engine failed. Nothing further was deleted on any server",
			Next:    "Create no volume of that name before the command that the error names was run again and answered",
		},
		{
			Code:    VolumeExternal,
			Classes: []Class{Refused},
			Meaning: "An argument of `volume remove` is the name of an entry with `external: true`, or stands for the Docker name that such an entry gives. `starshift` never deletes an external volume. No server was contacted",
			Next:    "Delete the volume on the server with your own tools, if it is no longer needed",
		},
		{
			Code:    VolumeForeign,
			Classes: []Class{Refused},
			Meaning: "A volume has the name that `volume remove` looks for and does not carry the labels of the project and environment: `starshift` did not create it for them. Nothing was deleted",
			Next:    "Delete the volume on the server with your own tools, if it is no longer needed, or leave out its name",
		},
		{
			Code:    VolumeInUse,
			Classes: []Class{Refused},
			Meaning: "A container, running or stopped, references a volume that `volume remove` is to delete. Nothing was deleted",
			Next:    "Remove the containers that the error names, with the commands that it names, then run the command again",
		},
		{
			Code:    VolumeMissing,
			Classes: []Class{Failed, Refused},
			Meaning: "A volume that a service mounts does not exist on a server: an external volume, or a volume that the record of a stateful service names. No container and no volume was created. The class is 4 when the check refused before anything was changed on the server",
			Next:    "Create or restore the volume on the server, or correct the configuration, then deploy again",
		},
		{
			Code:    VolumeNotBuilt,
			Classes: []Class{Refused},
			Meaning: "The command line asks `volume remove` for a part that this version of `starshift` does not hold yet: `--ingress` or `--skip-hook`. No server was contacted, and nothing was changed",
			Next:    "Remove what the error names from the command line, or use a later version of `starshift`",
		},
		{
			Code:    VolumeNotFound,
			Classes: []Class{Refused},
			Meaning: "A name of `volume remove` matches no volume that `starshift` created for the project and environment on any server that was read. Nothing was deleted",
			Next:    "Choose a name from the list of the message, and leave out a name whose volume was deleted before",
		},
		{
			Code:    VolumePathNotCovered,
			Classes: []Class{Refused},
			Meaning: "The image of a stateful service declares a volume path that no entry under `volumes` covers. The engine would attach an anonymous volume there, which is deleted with the container. Nothing was changed on any server",
			Next:    "Add an entry under `volumes` whose target is exactly the path that the error names, then run the command again",
		},
	}
}

// LookupCode returns the declaration of a code. It reports false for a
// code that is not declared.
func LookupCode(code Code) (CodeDeclaration, bool) {
	for _, declaration := range Codes() {
		if declaration.Code == code {
			return declaration, true
		}
	}
	return CodeDeclaration{}, false
}
