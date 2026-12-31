package hook

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
)

// maxErrorMessage is the largest STARSHIFT_ERROR_MESSAGE: 1 KiB
// (HKS-007).
const maxErrorMessage = 1 << 10

// The outcomes of a command that has succeeded (HKS-013).
const (
	outcomeSucceeded = "succeeded"
	outcomeUnchanged = "unchanged"
)

// Variables holds what the running command knows when a hook point runs:
// the values of the variables of HKS-007, as plain values. A value that
// the command does not have is left zero.
//
// Every entry receives every variable of HKS-007. A variable that has no
// value at the hook point of the entry is the empty string there, also
// when a field holds a value: the column "Has a value" of the table of
// HKS-007 decides, so that one value can serve every hook point of an
// invocation.
type Variables struct {
	// Command is the running command, such as "deploy" or
	// "ingress upgrade".
	Command string
	// Operation is the operation identifier, or the identifier of the
	// invocation for a command that starts no operation. With
	// STARSHIFT_HOOK it marks a nested invocation (HKS-021).
	Operation string
	// Project and Environment are the project name and the environment
	// name.
	Project     string
	Environment string
	// ConfigFile is the absolute path of the configuration file.
	ConfigFile string
	// StartedAt is the start of the invocation.
	StartedAt time.Time
	// Version is the version that is built or deployed.
	Version string
	// SourceDir is the absolute path of the directory that is built.
	SourceDir string
	// Image is a reference under which an entry can read the project
	// image, Images holds the references of all images of the release
	// with the project image first, and ImagePlatforms the platforms of
	// the image.
	Image          string
	Images         []string
	ImagePlatforms []string
	// ImageDigest is the release digest of the project image, once the
	// image is published. For an entry of pre_update it is the digest of
	// the new image of the service.
	ImageDigest string
	// Release is the release identifier.
	Release string
	// PreviousRelease and PreviousVersion are the current release before
	// the operation and its version, where they are the same on all
	// targeted servers.
	PreviousRelease string
	PreviousVersion string
	// Servers names the targeted servers, and Services the services that
	// the operation acts on.
	Servers  []string
	Services []string
	// Batch is the batch that the hook point belongs to (HKS-017).
	Batch Batch
	// Outcome is the outcome of the result of the command, ExitCode the
	// exit code with which the command will end, FailedPhase the phase or
	// hook point at which the command failed, and ErrorMessage its error
	// message.
	Outcome      string
	ExitCode     exit.Class
	FailedPhase  string
	ErrorMessage string
	// PreviousImageDigest is the digest of the image of the running
	// container of a stateful service, for the entries of pre_update.
	PreviousImageDigest string
}

// Batch holds the values of the batch variables of HKS-017. The zero
// Batch stands for no batch: every batch variable is then empty.
type Batch struct {
	// Index is the number of the batch, counted from 1, and Count the
	// number of batches of the rollout.
	Index int
	Count int
	// Servers names the servers of the batch in inventory order, and
	// Addresses holds their addresses in the same order.
	Servers   []string
	Addresses []string
	// Outcome is the outcome of the batch, and Succeeded, Failed and
	// Unknown hold its servers by their outcome. They have a value after
	// the batch.
	Outcome   string
	Succeeded []string
	Failed    []string
	Unknown   []string
}

// variable is one variable of an entry.
type variable struct {
	name  string
	value string
}

// of returns every variable of HKS-007 for an entry that starts at the
// time now, in the order of the table. A variable that has no value at
// the hook point is the empty string. redact returns a text without the
// known secret values (HKS-023).
func (v Variables) of(point Point, entry Entry, now time.Time, redact func(string) string) []variable {
	at := func(points ...Point) bool { return slices.Contains(points, point) }
	// when returns the value where the variable has one at the hook
	// point.
	when := func(has bool, value string) string {
		if has {
			return value
		}
		return ""
	}
	list := func(names []string) string { return strings.Join(names, ",") }

	closing := at(OnFailure, Finally)
	// "From post-build" and "from pre-deploy" refer to the order of the
	// hook points. The entries of pre_update belong to neither.
	built := !at(PreBuild, PreUpdate)
	deploying := !at(PreBuild, PostBuild, PreUpdate)
	// The publish phase follows post-build. For an entry of pre_update
	// the digest is that of the new image of the service.
	published := !at(PreBuild, PostBuild)
	inBatch := (at(PreBatch, PostBatch) || closing) && v.Batch.Index > 0
	afterBatch := inBatch && !at(PreBatch)
	finished := closing || at(PostDeploy)
	failed := at(OnFailure) || (at(Finally) && v.Outcome != outcomeSucceeded && v.Outcome != outcomeUnchanged)

	elapsed := max(now.Sub(v.StartedAt), 0)
	return []variable{
		{"STARSHIFT_HOOK", string(point)},
		{"STARSHIFT_HOOK_NAME", entry.ID},
		{"STARSHIFT_COMMAND", v.Command},
		{"STARSHIFT_OPERATION_ID", v.Operation},
		{"STARSHIFT_PROJECT", v.Project},
		{"STARSHIFT_ENVIRONMENT", v.Environment},
		{"STARSHIFT_CONFIG_FILE", v.ConfigFile},
		{"STARSHIFT_STARTED_AT", v.StartedAt.UTC().Format(time.RFC3339)},
		{"STARSHIFT_VERSION", v.Version},
		{"STARSHIFT_SOURCE_DIR", when(at(PreBuild), v.SourceDir)},
		{"STARSHIFT_IMAGE", when(built, v.Image)},
		{"STARSHIFT_IMAGES", when(built, strings.Join(v.Images, " "))},
		{"STARSHIFT_IMAGE_PLATFORMS", when(built, list(v.ImagePlatforms))},
		{"STARSHIFT_IMAGE_DIGEST", when(published, v.ImageDigest)},
		{"STARSHIFT_RELEASE", when(deploying, v.Release)},
		{"STARSHIFT_PREVIOUS_RELEASE", when(deploying, v.PreviousRelease)},
		{"STARSHIFT_PREVIOUS_VERSION", when(deploying, v.PreviousVersion)},
		{"STARSHIFT_SERVERS", when(deploying || at(PreUpdate), list(v.Servers))},
		{"STARSHIFT_SERVICES", when(deploying || at(PreUpdate), list(v.Services))},
		{"STARSHIFT_BATCH_INDEX", when(inBatch, strconv.Itoa(v.Batch.Index))},
		{"STARSHIFT_BATCH_COUNT", when(inBatch, strconv.Itoa(v.Batch.Count))},
		{"STARSHIFT_BATCH_SERVERS", when(inBatch, list(v.Batch.Servers))},
		{"STARSHIFT_BATCH_ADDRESSES", when(inBatch, list(v.Batch.Addresses))},
		{"STARSHIFT_BATCH_OUTCOME", when(afterBatch, v.Batch.Outcome)},
		{"STARSHIFT_BATCH_SUCCEEDED", when(afterBatch, list(v.Batch.Succeeded))},
		{"STARSHIFT_BATCH_FAILED", when(afterBatch, list(v.Batch.Failed))},
		{"STARSHIFT_BATCH_UNKNOWN", when(afterBatch, list(v.Batch.Unknown))},
		{"STARSHIFT_OUTCOME", when(finished, v.Outcome)},
		{"STARSHIFT_EXIT_CODE", when(closing, strconv.Itoa(int(v.ExitCode)))},
		{"STARSHIFT_FAILED_PHASE", when(failed, v.FailedPhase)},
		{"STARSHIFT_ERROR_MESSAGE", when(failed, errorMessage(redact(v.ErrorMessage)))},
		{"STARSHIFT_DURATION_SECONDS", when(finished, strconv.FormatInt(int64(elapsed/time.Second), 10))},
		{"STARSHIFT_PREVIOUS_IMAGE_DIGEST", when(at(PreUpdate), v.PreviousImageDigest)},
	}
}

// errorMessage returns an error message as STARSHIFT_ERROR_MESSAGE holds
// it: on one line, as valid text, and with at most 1 KiB.
func errorMessage(message string) string {
	line := strings.Join(strings.FieldsFunc(strings.ToValidUTF8(message, "�"), func(r rune) bool {
		return r == '\n' || r == '\r' || r == 0
	}), " ")
	if len(line) <= maxErrorMessage {
		return line
	}
	end := maxErrorMessage
	for end > 0 && !utf8.RuneStart(line[end]) {
		end--
	}
	return line[:end]
}
