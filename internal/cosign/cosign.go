// Package cosign starts the program cosign on the operator machine, the
// machine on which starshift runs, to verify the signature of an image of
// the ingress of the project before an ingress is created or upgraded
// from it (docs/spec/06-ingress.md, ING-002). It is the one package of
// the product that starts cosign.
//
// The program is looked up by its name in the absolute entries of the
// search path (docs/spec/16-security.md, SEC-014). It is started with an
// argument list and never through a shell (SEC-015), with "--" before
// the reference (SEC-016), with an environment of its own, as a child
// process of the invocation (internal/stop), and with one time limit for
// the whole verification. The identity and the issuer of the signature
// are constants of the release (docs/spec/17-distribution-and-
// compatibility.md, DST-043): no value of the configuration becomes an
// argument, and the reference is one that the Docker Engine of a server
// resolved, which names a digest.
//
// A verification is two starts of the program: "cosign version --json",
// which gives the version, and "cosign verify". A version older than the
// minimum of docs/spec/03-build-and-images.md (IMG-041), or one that
// cannot be read, confirms no signature. The image is verified only when
// "cosign verify" ends with the status 0 within the time limit; every
// other result is an error that states the answer of the program.
package cosign

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/stop"
)

// Program is the name under which cosign is looked up.
const Program = "cosign"

// The identity and the issuer of the signature of an image of the
// ingress of the project (DST-043).
const (
	Identity = "https://github.com/brmnl/starshift/.github/workflows/ingress-image.yml@refs/heads/main"
	Issuer   = "https://token.actions.githubusercontent.com"
)

const (
	// Timeout limits the time of one verification, both starts together
	// (ING-002).
	Timeout = 60 * time.Second
	// outputLimit is the number of bytes kept of the standard output of a
	// start.
	outputLimit = 1 << 20
	// messageLimit is the number of bytes kept of the standard error of a
	// start, of which the first lines are shown.
	messageLimit = 16 << 10
	// waitDelay limits the wait for the output of a process that was
	// stopped at its deadline.
	waitDelay = time.Second
	// shownLimit is the number of bytes shown of a text of the program.
	shownLimit = 300
)

// The oldest version of cosign that verifies a signature for starshift
// (IMG-041).
const (
	minimumMajor = 3
	minimumMinor = 0
	minimumPatch = 0
)

// The names of the environment variables that the package reads.
const (
	variablePath = "PATH"
	variableHome = "HOME"
)

// passed returns the names of the variables of the environment of
// starshift that cosign receives besides PATH: the home directory, in
// which it keeps the trust material of the signing service and finds
// the Docker configuration, the variables that name that configuration
// and that material, the proxy of the operator machine and the trust
// store of the system. With them cosign reaches the registry and the
// signing service as the operator's own invocation would.
func passed() []string {
	return []string{
		variableHome,
		"DOCKER_CONFIG", "TUF_ROOT", "SIGSTORE_ROOT_FILE",
		"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy",
		"SSL_CERT_FILE", "SSL_CERT_DIR",
	}
}

// Environment holds the variables of the environment of starshift that
// the package reads: the search path, and the variables that cosign
// receives.
type Environment struct {
	// path is the value of PATH.
	path string
	// variables holds the variables of passed that have a value, each in
	// the form "name=value".
	variables []string
}

// NewEnvironment reads the variables of the package through getenv,
// which returns the empty string for a variable that is not set.
func NewEnvironment(getenv func(name string) string) Environment {
	env := Environment{path: getenv(variablePath)}
	for _, name := range passed() {
		if value := getenv(name); value != "" {
			env.variables = append(env.variables, name+"="+value)
		}
	}
	return env
}

// searchPath returns the absolute entries of PATH, in their order.
func (e Environment) searchPath() []string {
	var entries []string
	for _, entry := range filepath.SplitList(e.path) {
		if filepath.IsAbs(entry) {
			entries = append(entries, entry)
		}
	}
	return entries
}

// process returns the complete environment of a cosign process: PATH
// with its absolute entries and the variables of passed that have a
// value. The result is never nil: a nil environment would make the
// process inherit the environment of starshift.
func (e Environment) process() []string {
	variables := make([]string, 0, len(e.variables)+1)
	if path := strings.Join(e.searchPath(), string(os.PathListSeparator)); path != "" {
		variables = append(variables, variablePath+"="+path)
	}
	return append(variables, e.variables...)
}

// ErrNotFound reports that no absolute entry of the search path holds
// cosign.
var ErrNotFound = errors.New("the program cosign was not found in an absolute entry of PATH")

// NotConfirmedError reports a verification that did not confirm the
// signature: the program did not start, did not end in time, is too old,
// or ended with another status than 0. It states the answer of the
// program in a form that is safe to show.
type NotConfirmedError struct {
	// Reason states why the signature is not confirmed, with the answer
	// of the program.
	Reason string
}

// Error states the reason.
func (e *NotConfirmedError) Error() string {
	return e.Reason
}

// Verifier starts cosign on the operator machine.
type Verifier struct {
	env     Environment
	timeout time.Duration
}

// New returns a Verifier that looks the program up in the search path of
// env and gives every verification the time timeout. A timeout of zero or
// less stands for Timeout.
func New(env Environment, timeout time.Duration) *Verifier {
	if timeout <= 0 {
		timeout = Timeout
	}
	return &Verifier{env: env, timeout: timeout}
}

// Path looks cosign up in the absolute entries of the search path and
// returns its absolute path. It starts nothing.
func (v *Verifier) Path() (string, bool) {
	return lookPath(v.env.searchPath(), Program)
}

// versionArguments returns the argument list of the question for the
// version.
func versionArguments() []string {
	return []string{"version", "--json"}
}

// verifyArguments returns the argument list of the verification of a
// reference with the identity and the issuer of the image workflow
// (F-465).
func verifyArguments(reference string) []string {
	return []string{"verify", "--certificate-identity", Identity, "--certificate-oidc-issuer", Issuer, "--", reference}
}

// Verify verifies the signature of the image that reference names, which
// holds a digest. It returns nil only when cosign confirmed the
// signature within the time limit.
//
// The error is ErrNotFound for a program that the search path does not
// hold, a *NotConfirmedError for a signature that was not confirmed,
// stop.ErrEnded after the invocation has ended at once, and an error that
// wraps the cause of ctx when the caller ended the verification.
func (v *Verifier) Verify(ctx context.Context, reference string) error {
	if _, digest, found := strings.Cut(reference, "@sha256:"); !found || len(digest) != 64 || strings.HasPrefix(reference, "-") {
		return &NotConfirmedError{Reason: "the reference " + shown(reference) + " names no digest, and only a digest is verified"}
	}
	limited, cancel := context.WithTimeout(ctx, v.timeout)
	defer cancel()
	version, err := v.run(ctx, limited, versionArguments())
	if err != nil {
		return err
	}
	if version.failed {
		return &NotConfirmedError{Reason: "cosign version ended with the status " + strconv.Itoa(version.status) + version.said()}
	}
	if err := supported(version.stdout); err != nil {
		return err
	}
	verified, err := v.run(ctx, limited, verifyArguments(reference))
	if err != nil {
		return err
	}
	if verified.failed {
		return &NotConfirmedError{Reason: "cosign verify ended with the status " + strconv.Itoa(verified.status) + verified.said()}
	}
	return nil
}

// supported checks the answer of "cosign version --json" against the
// minimum version. The version is the member gitVersion, such as
// "v3.1.7" (F-1150).
func supported(output string) error {
	var info struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := json.Unmarshal([]byte(output), &info); err != nil || info.GitVersion == "" {
		return &NotConfirmedError{Reason: "the version of cosign could not be read: cosign version --json printed " + shown(output)}
	}
	parts, ok := versionParts(info.GitVersion)
	if !ok {
		return &NotConfirmedError{Reason: "the version " + shown(info.GitVersion) + " of cosign could not be read"}
	}
	minimum := [3]int{minimumMajor, minimumMinor, minimumPatch}
	for index := range parts {
		switch {
		case parts[index] > minimum[index]:
			return nil
		case parts[index] < minimum[index]:
			return &NotConfirmedError{Reason: fmt.Sprintf("cosign %s is older than %d.%d.%d, the oldest version that verifies the signature", word(info.GitVersion), minimumMajor, minimumMinor, minimumPatch)}
		}
	}
	return nil
}

// versionParts returns the three numbers of a version such as "v3.1.7"
// or "3.1.7-rc.1". A suffix after the third number is not read.
func versionParts(version string) ([3]int, bool) {
	var parts [3]int
	fields := strings.SplitN(strings.TrimPrefix(version, "v"), ".", 3)
	if len(fields) != 3 {
		return parts, false
	}
	if end := strings.IndexFunc(fields[2], func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
		fields[2] = fields[2][:end]
	}
	for index, field := range fields {
		number, err := strconv.Atoi(field)
		if err != nil || number < 0 {
			return parts, false
		}
		parts[index] = number
	}
	return parts, true
}

// lookPath returns the path of the first executable regular file with the
// given name in the directories. The directories are absolute, so the
// result never depends on the current directory.
func lookPath(directories []string, name string) (string, bool) {
	for _, directory := range directories {
		candidate := filepath.Join(directory, name)
		info, err := os.Stat(candidate)
		if err != nil {
			continue
		}
		if info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, true
		}
	}
	return "", false
}

// command prepares one start of cosign: the program by the absolute path
// that the lookup found, an argument list of this package and the
// environment of Environment.process. No shell takes part. The caller
// gives ctx its deadline. The error is ErrNotFound.
func (v *Verifier) command(ctx context.Context, arguments []string) (*exec.Cmd, error) {
	program, found := lookPath(v.env.searchPath(), Program)
	if !found {
		return nil, ErrNotFound
	}
	cmd := exec.CommandContext(ctx, program, arguments...) //nolint:gosec // The program is the one found through the absolute entries of the search path, and the arguments are an argument list of this package with "--" before the reference.
	cmd.Env = v.env.process()
	cmd.WaitDelay = waitDelay
	return cmd, nil
}

// answer is what one start printed and how the program ended.
type answer struct {
	stdout string
	// message holds the first lines of the standard error, in a form that
	// is safe to show.
	message string
	// failed states that the program ended with the status in status,
	// which is not zero.
	failed bool
	status int
}

// said returns the message of the program for a reason, or nothing.
func (a answer) said() string {
	if a.message == "" {
		return ""
	}
	return ": " + a.message
}

// run starts cosign with the arguments under the deadline of limited, and
// returns what it printed. ctx is the context of the caller, by which an
// end that the caller asked for is told from the time limit.
func (v *Verifier) run(ctx, limited context.Context, arguments []string) (answer, error) {
	var a answer
	name := Program + " " + arguments[0]
	cmd, err := v.command(limited, arguments)
	if err != nil {
		return a, err
	}
	stdout, stderr := &limitedBuffer{limit: outputLimit}, &limitedBuffer{limit: messageLimit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	forget, err := stop.Start(limited, func() (*os.Process, error) {
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd.Process, nil
	})
	switch {
	case errors.Is(err, stop.ErrEnded):
		return a, err
	case err != nil:
		return a, &NotConfirmedError{Reason: name + " could not be started: " + shown(err.Error())}
	}
	defer forget()
	err = cmd.Wait()
	a.stdout, a.message = stdout.String(), lines(stderr.String())
	var status *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return a, fmt.Errorf("%s: %w", name, context.Cause(ctx))
	case limited.Err() != nil:
		return a, &NotConfirmedError{Reason: fmt.Sprintf("%s gave no answer within %s", name, v.timeout)}
	case stdout.dropped:
		return a, &NotConfirmedError{Reason: fmt.Sprintf("%s printed more than %d bytes", name, outputLimit)}
	case err == nil:
		return a, nil
	case errors.As(err, &status) && status.Exited():
		a.failed, a.status = true, status.ExitCode()
		return a, nil
	default:
		return a, &NotConfirmedError{Reason: name + " did not run to its end: " + shown(err.Error())}
	}
}

// limitedBuffer keeps the first bytes written to it, up to its limit, and
// accepts and drops the rest.
type limitedBuffer struct {
	limit   int
	data    []byte
	dropped bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	room := b.limit - len(b.data)
	if room < len(p) {
		b.dropped = true
	}
	if room > 0 {
		b.data = append(b.data, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return string(b.data)
}

// lines returns the lines of a text of the program that are not empty,
// joined with "; ", in a form that is safe to show, or the empty string.
func lines(text string) string {
	var kept []string
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			kept = append(kept, line)
		}
	}
	if len(kept) == 0 {
		return ""
	}
	return shown(strings.Join(kept, "; "))
}

// shown returns free text of the program in a form that is safe to show:
// shortened, and quoted with every control character escaped.
func shown(text string) string {
	text = strings.TrimSpace(text)
	if len(text) > shownLimit {
		text = strings.ToValidUTF8(text[:shownLimit], "") + "..."
	}
	return strconv.Quote(text)
}

// word returns a version that the program stated in a form that is safe
// to show.
func word(text string) string {
	quoted := shown(text)
	return quoted[1 : len(quoted)-1]
}
