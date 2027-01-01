package script

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// TestMain adds the flag -update, which writes the golden files anew.
func TestMain(m *testing.M) {
	flag.Bool("update", false, "write the golden files in testdata anew")
	m.Run()
}

// updating reports whether the flag -update was given.
func updating() bool {
	update := flag.Lookup("update")
	return update != nil && update.Value.String() == "true"
}

// setupGoldenDir holds the golden files of the setup script: the complete
// script and the script of each single step.
const setupGoldenDir = "testdata/setup"

// goldenSetupSteps returns the sets of steps whose script is a golden
// file. Together they hold every text of the script; the script of every
// other set is composed of the same texts (TestSetupScript_Composition).
func goldenSetupSteps() []SetupSteps {
	sets := []SetupSteps{AllSetupSteps()}
	for step := SetupTools; step <= SetupVersion; step++ {
		sets = append(sets, NewSetupSteps(step))
	}
	return sets
}

// everySetupSteps returns every set of steps: all 128 combinations of the
// seven steps, the empty set first.
func everySetupSteps() []SetupSteps {
	var sets []SetupSteps
	for bits := range 1 << 7 {
		var steps []SetupStep
		for step := SetupTools; step <= SetupVersion; step++ {
			if bits&(1<<(step-1)) != 0 {
				steps = append(steps, step)
			}
		}
		sets = append(sets, NewSetupSteps(steps...))
	}
	return sets
}

// commandLines returns the lines of a script that are no comments, each
// without its indentation.
func commandLines(text string) []string {
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	return lines
}

// commands returns the text of a script without its comments.
func commands(text string) string {
	return strings.Join(commandLines(text), "\n") + "\n"
}

// The complete script and the script of each single step are golden
// files.
//
// Spec: HST-045, HST-047
func TestSetupScript_Golden(t *testing.T) {
	root, err := os.OpenRoot(setupGoldenDir)
	if err != nil {
		t.Fatalf("open %s: got %v, want no error", setupGoldenDir, err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Errorf("close %s: got %v, want no error", setupGoldenDir, err)
		}
	}()

	wanted := map[string]bool{}
	for _, steps := range goldenSetupSteps() {
		file := "steps-" + steps.String() + ".sh"
		wanted[file] = true
		t.Run(steps.String(), func(t *testing.T) {
			got := SetupScript(steps)
			if got.Name() != "server-setup" {
				t.Errorf("name: got %q, want %q", got.Name(), "server-setup")
			}
			if updating() {
				if err := root.WriteFile(file, []byte(got.Text()), 0o644); err != nil {
					t.Fatalf("write %s: got %v, want no error", file, err)
				}
				return
			}
			want, err := root.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: got %v, want no error; -update writes the golden files", file, err)
			}
			if got.Text() != string(want) {
				t.Errorf("script of the steps %s: got a text that differs from %s, want it equal; -update writes the golden files", steps, file)
			}
		})
	}
	if len(wanted) != 8 {
		t.Errorf("golden files: got %d, want 8", len(wanted))
	}

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		t.Fatalf("list %s: got %v, want no error", setupGoldenDir, err)
	}
	for _, entry := range entries {
		if wanted[entry.Name()] {
			continue
		}
		if !updating() {
			t.Errorf("%s: got a golden file of no set of steps, want none", entry.Name())
			continue
		}
		if err := root.Remove(entry.Name()); err != nil {
			t.Errorf("remove %s: got %v, want no error", entry.Name(), err)
		}
	}
}

// The script of every set of steps is a composition and nothing else. The
// table names every part of the script in its order and the steps that
// bring it: a part without steps stands in every script, a common part
// stands where one of the steps that use it is in the set, and the text
// of a step stands where the step is. Two parts stand only where steps
// are absent: the line of a script without a step, and the sentence that
// no group membership changes. The golden files pin the texts; this test
// shows that the script of each of the 128 sets holds exactly the parts
// of its set.
//
// Spec: HST-045, HST-047
func TestSetupScript_Composition(t *testing.T) {
	all := AllSetupSteps().List()
	installation := []SetupStep{SetupTools, SetupKey, SetupSource, SetupEngine}
	parts := []struct {
		text string
		// with names the steps of which one brings the part. Without with
		// and without, the part stands in every script.
		with []SetupStep
		// without names the steps whose absence, all of them, brings the
		// part.
		without []SetupStep
	}{
		{text: setupTitle},
		{text: setupNoStep, without: all},
		{text: setupStepList, with: all},
		{text: "#   step 1  refreshes the package lists, installs ca-certificates and curl\n", with: []SetupStep{SetupTools}},
		{text: "#   step 2  downloads and stores the key that signs the packages of Docker\n", with: []SetupStep{SetupKey}},
		{text: "#   step 3  writes the package source of Docker\n", with: []SetupStep{SetupSource}},
		{text: "#   step 4  installs Docker Engine from its repository and verifies it\n", with: []SetupStep{SetupEngine}},
		{text: "#   step 5  adds the account to the group of the Docker socket\n", with: []SetupStep{SetupAccess}},
		{text: "#   step 6  creates the state directory /var/lib/starshift\n", with: []SetupStep{SetupDirectory}},
		{text: "#   step 7  completes the state directory for the engine of the server\n", with: []SetupStep{SetupVersion}},
		{text: setupUsage},
		{text: setupUsageAccount, with: []SetupStep{SetupAccess}},
		{text: setupRules},
		{text: setupRulesMembership, with: []SetupStep{SetupAccess}},
		{text: setupRulesNoMembership, without: []SetupStep{SetupAccess}},
		{text: setupValuesHead},
		{text: "name='starshift'\nkey_fingerprint='9DC858229FC7DD38854AE2D88D81803C0EBFCD88'\n"},
		{text: setupPrelude},
		{text: setupArgument, with: []SetupStep{SetupAccess}},
		{text: setupPlatform, with: installation},
		{text: setupPackages, with: []SetupStep{SetupTools, SetupEngine}},
		{text: setupTemporary, with: []SetupStep{SetupKey}},
		{text: setupEngine, with: []SetupStep{SetupEngine, SetupVersion}},
		{text: setupSocketGroup, with: []SetupStep{SetupAccess, SetupDirectory}},
		{text: setupStep1, with: []SetupStep{SetupTools}},
		{text: setupStep2, with: []SetupStep{SetupKey}},
		{text: setupStep3, with: []SetupStep{SetupSource}},
		{text: setupStep4, with: []SetupStep{SetupEngine}},
		{text: setupStep5, with: []SetupStep{SetupAccess}},
		{text: setupStep6, with: []SetupStep{SetupDirectory}},
		{text: setupStep7, with: []SetupStep{SetupVersion}},
		{text: setupMainHead},
		{text: "\tstep_1\n", with: []SetupStep{SetupTools}},
		{text: "\tstep_2\n", with: []SetupStep{SetupKey}},
		{text: "\tstep_3\n", with: []SetupStep{SetupSource}},
		{text: "\tstep_4\n", with: []SetupStep{SetupEngine}},
		{text: "\tstep_5\n", with: []SetupStep{SetupAccess}},
		{text: "\tstep_6\n", with: []SetupStep{SetupDirectory}},
		{text: "\tstep_7\n", with: []SetupStep{SetupVersion}},
		{text: setupMainFoot},
	}

	sets := everySetupSteps()
	if len(sets) != 128 {
		t.Fatalf("sets of steps: got %d, want 128", len(sets))
	}
	seen := map[string]bool{}
	for _, steps := range sets {
		var want strings.Builder
		for _, part := range parts {
			switch {
			case len(part.with) > 0:
				if !slices.ContainsFunc(part.with, steps.Has) {
					continue
				}
			case len(part.without) > 0:
				if slices.ContainsFunc(part.without, steps.Has) {
					continue
				}
			}
			want.WriteString(part.text)
		}
		got := SetupScript(steps).Text()
		if got != want.String() {
			t.Errorf("script of the steps %s: got a text of %d bytes that is not the parts of its set in their order, %d bytes", steps, len(got), want.Len())
		}
		if seen[got] {
			t.Errorf("script of the steps %s: got the text of another set, want a text of its own", steps)
		}
		seen[got] = true
	}

	// Every part stands in a golden file: in the complete script, or, for
	// the two parts of absent steps, in the script of a single step.
	root, err := os.OpenRoot(setupGoldenDir)
	if err != nil {
		t.Fatalf("open %s: got %v, want no error", setupGoldenDir, err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Errorf("close %s: got %v, want no error", setupGoldenDir, err)
		}
	}()
	complete, err := root.ReadFile("steps-1234567.sh")
	if err != nil {
		t.Fatalf("read the complete script: got %v, want no error", err)
	}
	single, err := root.ReadFile("steps-1.sh")
	if err != nil {
		t.Fatalf("read the script of step 1: got %v, want no error", err)
	}
	for _, part := range parts {
		switch {
		case part.text == setupNoStep:
			// The script without a step is no golden file: nothing prints it.
		case len(part.without) > 0:
			if !bytes.Contains(single, []byte(part.text)) {
				t.Errorf("part %.40q: got it in no golden file, want it in the script of step 1", part.text)
			}
		case !bytes.Contains(complete, []byte(part.text)):
			t.Errorf("part %.40q: got it in no golden file, want it in the complete script", part.text)
		}
	}
}

// A script holds its steps in the order of the requirement, and nothing
// of a step that is not pending.
//
// Spec: HST-005, HST-045, HST-047
func TestSetupScript_Order(t *testing.T) {
	definition := regexp.MustCompile(`(?m)^step_([1-7])\(\) \{$`)
	call := regexp.MustCompile(`(?m)^\tstep_([1-7])$`)
	summary := regexp.MustCompile(`(?m)^#   step ([1-7])  `)
	// What only the named steps need, and so no other script holds.
	only := []struct {
		pattern string
		steps   []SetupStep
	}{
		{`apt-get`, []SetupStep{SetupTools, SetupEngine}},
		{`curl --`, []SetupStep{SetupKey}},
		{`mktemp`, []SetupStep{SetupKey}},
		{`\bgpg --`, []SetupStep{SetupKey}},
		{`docker\.sources`, []SetupStep{SetupSource}},
		{`usermod`, []SetupStep{SetupAccess}},
		{`first_argument`, []SetupStep{SetupAccess}},
		{`docker --host`, []SetupStep{SetupEngine, SetupVersion}},
		{`/etc/os-release`, []SetupStep{SetupTools, SetupKey, SetupSource, SetupEngine}},
		{`\bmkdir -m 2770`, []SetupStep{SetupDirectory}},
		{`/VERSION\b`, []SetupStep{SetupVersion}},
	}

	for _, steps := range everySetupSteps() {
		t.Run(steps.String(), func(t *testing.T) {
			text := SetupScript(steps).Text()
			var want []string
			for _, step := range steps.List() {
				want = append(want, strconv.Itoa(int(step)))
			}
			for name, pattern := range map[string]*regexp.Regexp{"functions": definition, "calls": call, "lines of the head": summary} {
				var got []string
				for _, match := range pattern.FindAllStringSubmatch(text, -1) {
					got = append(got, match[1])
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s of the steps: got %v, want %v", name, got, want)
				}
			}
			code := commands(text)
			for _, o := range only {
				found := regexp.MustCompile(o.pattern).MatchString(code)
				needed := slices.ContainsFunc(o.steps, steps.Has)
				if found != needed {
					t.Errorf("%q in the commands: got %t, want %t for the steps %s", o.pattern, found, needed, steps)
				}
			}
			// The function main is the last function: it runs the steps and
			// nothing else, and the script ends with the compound command
			// that ends the shell.
			wantEnd := "\nmain() {\n\texec </dev/null\n\t[ \"$(id -u)\" = 0 ] || fail 'this script must be run as root'\n"
			for _, number := range want {
				wantEnd += "\tstep_" + number + "\n"
			}
			wantEnd += "\tprintf 'done: every step of this script is complete\\n'\n\texit 0\n}\n{ main; exit 70; }\n"
			if !strings.HasSuffix(text, wantEnd) {
				t.Errorf("end of the script: got another one, want %q", wantEnd)
			}
		})
	}
}

// Only the name of starshift and the fingerprint of the signing key of
// Docker are written into the script. The distribution, its release name
// and the architecture are not.
//
// Spec: HST-047
func TestSetupScript_WrittenValues(t *testing.T) {
	if !regexp.MustCompile(`^[0-9A-F]{40}$`).MatchString(DockerKeyFingerprint) {
		t.Errorf("DockerKeyFingerprint: got %q, want 40 digits and upper-case letters A to F", DockerKeyFingerprint)
	}
	if DockerKeyFingerprint != "9DC858229FC7DD38854AE2D88D81803C0EBFCD88" {
		t.Errorf("DockerKeyFingerprint: got %q, want the fingerprint of the signing key of Docker", DockerKeyFingerprint)
	}
	if !regexp.MustCompile(`^[a-z]+$`).MatchString(setupName) {
		t.Errorf("name: got %q, want lower-case letters", setupName)
	}
	if got := "/var/lib/" + setupName; got != state.Dir {
		t.Errorf("state directory of the script: got %q, want %q", got, state.Dir)
	}

	const otherName, otherFingerprint = "othername", "0123456789ABCDEF0123456789ABCDEF01234567"
	for _, steps := range everySetupSteps() {
		t.Run(steps.String(), func(t *testing.T) {
			text := SetupScript(steps).Text()
			for _, want := range []string{"\nname='starshift'\n", "\nkey_fingerprint='" + DockerKeyFingerprint + "'\n"} {
				if strings.Count(text, want) != 1 {
					t.Errorf("got %d lines %q, want one", strings.Count(text, want), want)
				}
			}
			if strings.Count(text, DockerKeyFingerprint) != 1 {
				t.Errorf("fingerprint: got it %d times, want it once, as a written value", strings.Count(text, DockerKeyFingerprint))
			}

			// A script with other values differs in the two lines of the
			// values and in nothing else.
			lines := strings.Split(text, "\n")
			other := strings.Split(setupText(steps, otherName, otherFingerprint), "\n")
			if len(lines) != len(other) {
				t.Fatalf("lines of a script with other values: got %d, want %d", len(other), len(lines))
			}
			var differing []string
			for i := range lines {
				if lines[i] != other[i] {
					differing = append(differing, other[i])
				}
			}
			if want := []string{"name='" + otherName + "'", "key_fingerprint='" + otherFingerprint + "'"}; !slices.Equal(differing, want) {
				t.Errorf("lines that differ with other values: got %q, want %q", differing, want)
			}

			// Nothing of a server is written: no release name, no
			// architecture outside the list of the supported ones.
			code := commands(text)
			for _, word := range []string{"trixie", "noble", "resolute", "bookworm", "x86_64", "aarch64"} {
				if strings.Contains(code, word) {
					t.Errorf("got %q in the commands, want nothing of a server written into the script", word)
				}
			}
		})
	}
}

// The texts of the script state the package rules and never ask for
// what HST-049 excludes. The checks read the commands of the script,
// without its comments.
//
// Spec: HST-047, HST-049
func TestSetupScript_Rules(t *testing.T) {
	text := SetupScript(AllSetupSteps()).Text()
	code := commands(text)

	contains := []struct {
		name string
		want string
	}{
		{"lock wait of 60 seconds", `apt-get -o DPkg::Lock::Timeout=60 "$@"`},
		{"simulation before the installation", `package_manager --simulate --no-install-recommends install -- "$@"`},
		{"enforcement", `package_manager --no-install-recommends --no-remove --trivial-only install -- "$@"`},
		{"each package with its version", `set -- "$@" "$package=$version"`},
		{"source bound to the key", `Signed-By: %s`},
		{"key over HTTPS only", `curl --fail --silent --show-error --proto '=https' --tlsv1.2`},
		{"key of Debian", `https://download.docker.com/linux/debian/gpg`},
		{"key of Ubuntu", `https://download.docker.com/linux/ubuntu/gpg`},
		{"key file", `key_file=/etc/apt/keyrings/docker.asc`},
		{"source file", `source_file=/etc/apt/sources.list.d/docker.sources`},
		{"temporary directory removed at the end", `trap remove_temporary EXIT`},
		{"temporary directory removed after a signal", `trap 'exit 143' TERM`},
		{"variables that select another engine removed", `env -u DOCKER_HOST -u DOCKER_CONTEXT -u DOCKER_TLS -u DOCKER_TLS_VERIFY -u DOCKER_CERT_PATH -u DOCKER_CONFIG -u DOCKER_API_VERSION docker --host unix:///var/run/docker.sock info`},
		{"state directory", `state_directory=/var/lib/$name`},
		{"mode of the state directory", `chmod -- 2770 "$directory"`},
		{"refusal line", `printf 'refused: %s: %s\n' "$where" "$1" >&2`},
	}
	for _, c := range contains {
		if !strings.Contains(code, c.want) {
			t.Errorf("%s: got no %q in the commands, want it", c.name, c.want)
		}
	}
	if got := strings.Count(code, "apt-get"); got != 1 {
		t.Errorf("apt-get: got %d uses, want one, with the lock wait", got)
	}
	if got := strings.Count(code, "curl --"); got != 1 {
		t.Errorf("curl: got %d uses, want one, the download of the key", got)
	}

	// The packages that the script names, and no other.
	var named []string
	for _, match := range regexp.MustCompile(`(?m)\|\| set -- "\$@" (\S+)$`).FindAllStringSubmatch(code, -1) {
		named = append(named, match[1])
	}
	if want := []string{"ca-certificates", "curl", "docker-ce", "docker-ce-cli", "containerd.io"}; !slices.Equal(named, want) {
		t.Errorf("packages that the script names: got %q, want %q", named, want)
	}
	// The uses of the package manager: the refresh, the simulation and the
	// installation.
	var uses []string
	for _, match := range regexp.MustCompile(`(?m)package_manager (-.*)$`).FindAllStringSubmatch(code, -1) {
		uses = append(uses, strings.TrimSuffix(strings.TrimSuffix(match[1], " ||"), ")"))
	}
	if want := []string{
		"--error-on=any update 2>&1 >&3",
		`--simulate --no-install-recommends install -- "$@"`,
		`--no-install-recommends --no-remove --trivial-only install -- "$@"`,
	}; !slices.Equal(uses, want) {
		t.Errorf("uses of the package manager: got %q, want %q", uses, want)
	}

	never := []struct {
		name    string
		pattern string
		// example is a line that the pattern must find.
		example string
	}{
		{"the installation script of Docker", `get\.docker\.com`, `curl https://get.docker.com`},
		{"the daemon configuration of Docker", `daemon\.json|/etc/docker|docker\.service\.d`, `cat >/etc/docker/daemon.json`},
		{"downloaded content passed to a shell", `\|\s*(sudo\s+)?(ba|da|z)?sh\b|\b(ba|da)?sh -c\b|\beval\b|(^|[;&|]\s*)(\.|source)\s`, `curl https://example.com/install | sh`},
		{"downloaded content in a command substitution", `\$\((curl|wget)\b`, `x=$(curl https://example.com)`},
		{"another download program", `\bwget\b`, `wget https://example.com`},
		{"signature verification switched off", `(?i)allow-unauthenticated|allow-insecure|allowunauthenticated|allowinsecure|trusted=yes|--insecure|no-check-certificate|--no-verify|-k\b`, `apt-get --allow-unauthenticated install x`},
		{"automatic answer to a question of the package manager", `--yes\b|--assume-yes|\s-y\b|-qy\b|--force-yes|APT::Get::Assume-Yes`, `apt-get -y install x`},
		{"removal of a package", `\b(apt-get|apt|package_manager)\s([^\n]*\s)?(remove|purge|autoremove|autopurge)\b|--auto-remove|--purge\b`, `package_manager remove docker.io`},
		{"upgrade or downgrade of a package", `\b(apt-get|apt|package_manager)\s([^\n]*\s)?(upgrade|dist-upgrade|full-upgrade)\b|--only-upgrade|--allow-downgrades|--reinstall|--with-new-pkgs`, `package_manager --yes upgrade`},
		{"pin or hold of a package", `apt-mark|--allow-change-held-packages|/etc/apt/preferences|Pin-Priority|\bhold\b`, `apt-mark hold docker-ce`},
		{"direct use of dpkg to change a package", `\bdpkg (-i|-r|-P|--install|--remove|--purge|--configure|--force)`, `dpkg -i package.deb`},
		{"start or change of a service", `systemctl\s+(--\S+\s+)*(start|stop|restart|reload|enable|disable|mask|unmask|daemon-reload)|\bservice\s+\S+\s+(start|stop|restart)|update-rc\.d|invoke-rc\.d`, `systemctl enable --now docker`},
		{"change of an account", `\b(useradd|adduser|userdel|deluser|groupadd|addgroup|groupdel|gpasswd|passwd|chpasswd|chsh|chage)\b`, `useradd deploy`},
		{"change of access or system settings", `sudoers|visudo|sshd_config|\bsysctl\b|/proc/sys|\b(iptables|ip6tables|nft|ufw|firewall-cmd)\b|\b(swapon|swapoff)\b|timedatectl|chronyc|/etc/fstab`, `sysctl -w net.ipv4.ip_forward=1`},
		{"package for display", `set -- "\$@" (gpg|gnupg|gnupg2|gpgv)\b|install [^\n]*\b(gpg|gnupg|gnupg2|gpgv)\b`, `set -- "$@" gpg`},
	}
	for _, n := range never {
		pattern := regexp.MustCompile(n.pattern)
		if !pattern.MatchString(n.example) {
			t.Errorf("%s: the pattern does not find %q, want it found", n.name, n.example)
		}
		if found := pattern.FindString(code); found != "" {
			t.Errorf("%s: got %q in the commands, want none", n.name, found)
		}
	}
	// The whole text, comments included, names neither of these.
	for _, word := range []string{"get.docker.com", "daemon.json"} {
		if strings.Contains(text, word) {
			t.Errorf("got %q in the script, want it nowhere", word)
		}
	}

	// A group membership changes in step 5 only, whose comment says what
	// it grants.
	if got := strings.Count(code, "usermod"); got != 1 {
		t.Errorf("usermod: got %d uses, want one, in step 5", got)
	}
	if !strings.Contains(setupStep5, "access that is equivalent to root") {
		t.Errorf("comment of step 5: got no statement that the membership grants access equivalent to root, want it")
	}
	if !strings.Contains(setupStep7, "set up for\n# another engine is set up for the engine that answers") {
		t.Errorf("comment of step 7: got no statement about a state directory of another engine, want it")
	}
}

// Every step is explained by a comment, so that a person can review the
// script before it is run.
//
// Spec: HST-045
func TestSetupScript_Comments(t *testing.T) {
	text := SetupScript(AllSetupSteps()).Text()
	if !strings.HasPrefix(text, "#!/bin/sh\n# Setup script of starshift for one server.\n") {
		t.Errorf("first lines: got others, want the interpreter line and the title")
	}
	for step := SetupTools; step <= SetupVersion; step++ {
		heading := "\n# Step " + strconv.Itoa(int(step)) + ". "
		function := "\nstep_" + strconv.Itoa(int(step)) + "() {\n"
		at := strings.Index(text, heading)
		if at < 0 || !strings.Contains(text[at:], function) {
			t.Errorf("step %d: got no comment %q before its function, want one", step, strings.TrimSpace(heading))
			continue
		}
		// The comment reaches the function without an empty line.
		comment := text[at+1 : at+strings.Index(text[at:], function)]
		for line := range strings.SplitSeq(comment, "\n") {
			if !strings.HasPrefix(line, "#") {
				t.Errorf("step %d: got the line %q between the comment and the function, want comment lines only", step, line)
			}
		}
	}
	for line := range strings.SplitSeq(text, "\n") {
		// The script is plain text: no character outside ASCII, which
		// excludes every dash that is no hyphen, and no trailing space.
		if strings.ContainsFunc(line, func(r rune) bool { return r > 0x7e }) || strings.TrimRight(line, " \t") != line {
			t.Errorf("line %q: got a character outside ASCII or a trailing space, want neither", line)
		}
		if strings.HasPrefix(line, "#") && len(line) > 76 {
			t.Errorf("comment line %q: got %d characters, want at most 76", line, len(line))
		}
	}
}

// Spec: HST-005, HST-045, HST-046
func TestPendingSetupSteps(t *testing.T) {
	// A fresh server of Tier 1, as the first row of HST-045 describes it.
	fresh := SetupFacts{Tier1: true, Account: "deploy"}
	prepared := SetupFacts{
		Tier1: true, EngineInstalled: true, ToolsInstalled: true, KeyStored: true, SourceWritten: true,
		Account: "deploy", AccountInGroup: true, DirectoryReady: true, VersionWritten: true,
	}
	with := func(base SetupFacts, change func(*SetupFacts)) SetupFacts {
		change(&base)
		return base
	}
	tests := []struct {
		name  string
		facts SetupFacts
		want  string
	}{
		{"fresh_tier_1_server", fresh, "123467"},
		{"fresh_tier_1_server_with_grant", with(fresh, func(f *SetupFacts) { f.GrantAccess = true }), "1234567"},
		{"prepared_server", prepared, "none"},
		{"prepared_server_with_grant", with(prepared, func(f *SetupFacts) { f.GrantAccess = true }), "none"},
		{"tools_installed", with(fresh, func(f *SetupFacts) { f.ToolsInstalled = true }), "23467"},
		{"key_stored", with(fresh, func(f *SetupFacts) { f.KeyStored = true }), "13467"},
		{"source_written", with(fresh, func(f *SetupFacts) { f.SourceWritten = true }), "12467"},
		{"only_the_engine_missing", with(fresh, func(f *SetupFacts) { f.ToolsInstalled, f.KeyStored, f.SourceWritten = true, true, true }), "467"},
		{"engine_missing_and_version_file_of_an_earlier_engine", with(prepared, func(f *SetupFacts) { f.EngineInstalled = false }), "47"},
		// HST-045, row 2 and case 3: an engine from another package source.
		{"engine_installed_without_state_directory", SetupFacts{Tier1: true, EngineInstalled: true, Account: "deploy", AccountInGroup: true}, "67"},
		// HST-045, row 3 and case 4: no installation step.
		{"conflicting_package", with(fresh, func(f *SetupFacts) { f.ConflictingPackage = true }), "67"},
		{"conflicting_package_and_engine", with(fresh, func(f *SetupFacts) { f.ConflictingPackage, f.EngineInstalled = true, true }), "67"},
		// HST-045, row 4, and HST-046, case 4: a platform outside Tier 1.
		{"outside_tier_1_without_engine", SetupFacts{Account: "deploy", GrantAccess: true}, "567"},
		{"outside_tier_1_with_engine", SetupFacts{EngineInstalled: true, Account: "deploy", AccountInGroup: true, GrantAccess: true}, "67"},
		// HST-045, row 5.
		{"state_directory_met", with(fresh, func(f *SetupFacts) { f.EngineInstalled, f.DirectoryReady, f.VersionWritten = true, true, true }), "none"},
		{"state_directory_without_version_file", with(prepared, func(f *SetupFacts) { f.VersionWritten = false }), "7"},
		{"state_directory_with_other_access_rights", with(prepared, func(f *SetupFacts) { f.DirectoryReady = false }), "6"},
		// HST-005, cases 7 and 8.
		{"grant_for_root", with(prepared, func(f *SetupFacts) { f.GrantAccess, f.Account, f.AccountInGroup = true, "root", false }), "none"},
		{"no_grant_for_an_account_outside_the_group", with(prepared, func(f *SetupFacts) { f.AccountInGroup = false }), "none"},
		{"grant_for_an_account_outside_the_group", with(prepared, func(f *SetupFacts) { f.GrantAccess, f.AccountInGroup = true, false }), "5"},
		{"grant_without_an_account", with(prepared, func(f *SetupFacts) { f.GrantAccess, f.Account, f.AccountInGroup = true, "", false }), "none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PendingSetupSteps(tt.facts).String(); got != tt.want {
				t.Errorf("PendingSetupSteps: got the steps %s, want %s", got, tt.want)
			}
		})
	}

	t.Run("without_the_option_no_script_changes_a_membership", func(t *testing.T) {
		for _, facts := range []SetupFacts{fresh, with(prepared, func(f *SetupFacts) { f.AccountInGroup = false })} {
			if text := SetupScript(PendingSetupSteps(facts)).Text(); strings.Contains(commands(text), "usermod") {
				t.Errorf("script without --grant-docker-access: got a usermod command, want none")
			}
		}
	})
}

// PendingSetupSteps returns 40 of the 128 sets of steps and no other,
// whatever is observed on a server. With the installation, step 4 and
// step 7 are pending, and each of the steps 1, 2, 3, 5 and 6 is pending or
// not: 32 sets. Without it, each of the steps 5, 6 and 7 is pending or
// not: 8 sets, the empty set among them.
//
// Spec: HST-045, HST-046
func TestPendingSetupSteps_Sets(t *testing.T) {
	chosen := func(bits int, candidates ...SetupStep) []SetupStep {
		var steps []SetupStep
		for i, step := range candidates {
			if bits&(1<<i) != 0 {
				steps = append(steps, step)
			}
		}
		return steps
	}
	want := map[SetupSteps]bool{}
	for bits := range 1 << 5 {
		steps := append(chosen(bits, SetupTools, SetupKey, SetupSource, SetupAccess, SetupDirectory), SetupEngine, SetupVersion)
		want[NewSetupSteps(steps...)] = true
	}
	for bits := range 1 << 3 {
		want[NewSetupSteps(chosen(bits, SetupAccess, SetupDirectory, SetupVersion)...)] = true
	}
	if len(want) != 40 {
		t.Fatalf("sets that can be pending: got %d in the list of the test, want 40", len(want))
	}

	// Every combination of the ten facts that are true or false, with no
	// account, with root and with another account.
	got := map[SetupSteps]bool{}
	for bits := range 1 << 10 {
		is := func(fact int) bool { return bits&(1<<fact) != 0 }
		for _, account := range []string{"", "root", "deploy"} {
			facts := SetupFacts{
				Tier1: is(0), EngineInstalled: is(1), ConflictingPackage: is(2), ToolsInstalled: is(3), KeyStored: is(4),
				SourceWritten: is(5), GrantAccess: is(6), Account: account, AccountInGroup: is(7), DirectoryReady: is(8), VersionWritten: is(9),
			}
			steps := PendingSetupSteps(facts)
			got[steps] = true
			if !want[steps] {
				t.Errorf("PendingSetupSteps(%+v): got the steps %s, want one of the 40 sets", facts, steps)
			}
		}
	}
	for steps := range want {
		if !got[steps] {
			t.Errorf("steps %s: got no facts that give this set, want it reachable", steps)
		}
	}
}

func TestSetupSteps(t *testing.T) {
	var none SetupSteps
	if !none.Empty() || none.String() != "none" || len(none.List()) != 0 {
		t.Errorf("zero value: got %q with %d steps, want the empty set", none, len(none.List()))
	}
	// A value that is no step is left out.
	if got := NewSetupSteps(0, SetupEngine, 8, -1, SetupTools, SetupEngine); got.String() != "14" || got.Has(0) || got.Has(8) {
		t.Errorf("NewSetupSteps: got %s, want 14", got)
	}
	all := AllSetupSteps()
	want := []SetupStep{SetupTools, SetupKey, SetupSource, SetupEngine, SetupAccess, SetupDirectory, SetupVersion}
	if !slices.Equal(all.List(), want) || all.String() != "1234567" {
		t.Errorf("AllSetupSteps: got %v, want %v", all.List(), want)
	}
	for number, step := range want {
		if int(step) != number+1 || !all.Has(step) {
			t.Errorf("step %d: got the value %d, want the number of HST-047", number+1, step)
		}
	}
	if NewSetupSteps(SetupKey) != NewSetupSteps(SetupKey, SetupKey) {
		t.Errorf("sets of the same steps: got them unequal, want them equal")
	}
}

// shellResult is what a shell left behind in a test of this file.
type shellResult struct {
	status int
	stdout string
	stderr string
}

// runShell starts a program of this machine with an argument list and a
// text on its standard input. It skips the test when the program is not
// installed, and on a machine that cannot stand for a server: the texts
// are those of the setup script, which runs on a server only.
func runShell(t *testing.T, input string, program string, args ...string) shellResult {
	t.Helper()
	scripttest.Require(t)
	path, err := exec.LookPath(program)
	if err != nil {
		t.Skipf("%s is not installed: %v", program, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // The program is a shell or shellcheck, found on the search path, and the arguments are those of the test.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C"}
	cmd.Dir = "/"
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	result := shellResult{stdout: stdout.String(), stderr: stderr.String()}
	var exited *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exited) && exited.ExitCode() >= 0:
		result.status = exited.ExitCode()
	default:
		t.Fatalf("%s: got %v, want it to run to its end", program, err)
	}
	return result
}

// The script is one POSIX shell script: dash and Bash accept the text of
// every set of steps, Bash also as a POSIX shell. Nothing is run.
//
// Spec: HST-045
func TestSetupScript_Syntax(t *testing.T) {
	shells := [][]string{{"dash", "-n"}, {"bash", "-n"}, {"bash", "--posix", "-n"}}
	for _, shell := range shells {
		t.Run(strings.Join(shell, "_"), func(t *testing.T) {
			for _, steps := range everySetupSteps() {
				if got := runShell(t, SetupScript(steps).Text(), shell[0], shell[1:]...); got.status != 0 || got.stderr != "" {
					t.Errorf("script of the steps %s: got status %d and %q, want the text accepted", steps, got.status, got.stderr)
				}
			}
		})
	}
}

// The texts use the POSIX shell language only, so that the script runs
// under the sh of every distribution and under Bash 4.0. The list holds
// the constructs of Bash that a script of this kind could come to use;
// it is a guard, no proof. TestScripts_UseNothingNewer guards the same
// text against the features of later versions of Bash.
//
// Spec: HST-045
func TestSetupScript_PosixShell(t *testing.T) {
	bash := []struct {
		construct string
		pattern   string
		// example is a line that uses the construct.
		example string
	}{
		{"conditional expression", `\[\[|\]\]`, `if [[ -n $value ]]; then`},
		{"local variable", `(^|[;&|]\s*|\b(then|do|else)\s+)(local|declare|typeset)\s`, `local value=$1`},
		{"function keyword", `\bfunction\s+[A-Za-z_]`, `function step {`},
		{"array", `[A-Za-z_][A-Za-z0-9_]*=\(|\$\{[A-Za-z_][A-Za-z0-9_]*\[`, `list=(a b)`},
		{"here string", `<<<`, `read -r value <<<"$text"`},
		{"here document, for which Bash writes a temporary file", `<<-?\s*['"]?[A-Za-z_]`, "cat <<EOF"},
		{"process substitution", `[<>]\(`, `diff <(a) <(b)`},
		{"quoting with a dollar sign", `\$'|\$"`, `value=$'\n'`},
		{"redirection of both outputs", `&>|>&\s*[^0-9\s-]|\|&`, `command &>/dev/null`},
		{"equality with two signs", `\[ [^\]\n]*\s==\s`, `[ "$a" == "$b" ]`},
		{"substring or replacement in an expansion", `\$\{[A-Za-z_][A-Za-z0-9_]*(:\s*[0-9(]|:\s+-|//?|\^|,)`, `echo "${value:0:2}"`},
		{"indirect expansion", `\$\{![A-Za-z_]`, `echo "${!name}"`},
		{"arithmetic command", `\(\(|\blet\s`, `((count++))`},
		{"option of read outside POSIX", `\bread\s+(-r\s+)?-[a-qs-zA-Z]|\bread\s+-r[a-zA-Z]`, `read -r -d '' value`},
		{"option of the shell outside POSIX", `\b(shopt|set -o pipefail|set -[a-zA-Z]*E)\b|pipefail`, `set -o pipefail`},
		{"source", `(^|[;&|]\s*)source\s`, `source /etc/os-release`},
		{"brace expansion", `\{[A-Za-z0-9_./-]+,[A-Za-z0-9_./,-]+\}|\{[0-9]+\.\.[0-9]+\}`, `mkdir -p /a/{b,c}`},
		{"echo with an option", `\becho\s+-[neE]`, `echo -n text`},
		{"signal by its long name or number in trap", `\btrap\b[^\n]*\b(SIG[A-Z]+|ERR|DEBUG|RETURN)\b`, `trap cleanup ERR`},
		{"select or coprocess", `(^|;\s*)(select|coproc)\s`, `select item in a b; do`},
		{"variable of Bash", `\$\{?(BASH[A-Z_]*|RANDOM|SECONDS|FUNCNAME|PIPESTATUS|UID|EUID|HOSTNAME|OSTYPE|LINENO)\b`, `echo "$EUID"`},
	}
	for _, b := range bash {
		if !regexp.MustCompile(b.pattern).MatchString(b.example) {
			t.Errorf("%s: the pattern does not find %q, want it found", b.construct, b.example)
		}
	}
	code := commands(SetupScript(AllSetupSteps()).Text())
	for _, b := range bash {
		if found := regexp.MustCompile(`(?m)` + b.pattern).FindString(code); found != "" {
			t.Errorf("got %q in the commands, want no use of: %s", found, b.construct)
		}
	}
	// The complete script holds every text, so the guard has seen each.
	for _, steps := range everySetupSteps() {
		for _, line := range commandLines(SetupScript(steps).Text()) {
			if !strings.Contains(code, line+"\n") {
				t.Errorf("script of the steps %s: got the line %q, which the complete script does not hold", steps, line)
			}
		}
	}
}

// shellcheck finds nothing in the complete script but its last line,
// which the script of every set of steps shares with the fixed scripts.
// A script without a step leaves a value or a function unused, which is
// no finding for it.
//
// Spec: HST-045
func TestSetupScript_Shellcheck(t *testing.T) {
	sets := []SetupSteps{AllSetupSteps(), NewSetupSteps()}
	for step := SetupTools; step <= SetupVersion; step++ {
		sets = append(sets, NewSetupSteps(step))
	}
	for _, steps := range sets {
		t.Run(steps.String(), func(t *testing.T) {
			t.Parallel()
			// SC2317: the command after "main" is not reached when the
			// script is complete. SC2034 and SC2329: a value or a function
			// that the steps of this script do not use.
			exclude := "SC2317"
			if steps != AllSetupSteps() {
				exclude += ",SC2034,SC2329"
			}
			got := runShell(t, SetupScript(steps).Text(), "shellcheck", "--shell=sh", "--severity=style", "--exclude="+exclude, "-")
			if got.status != 0 {
				t.Errorf("shellcheck: got status %d and the findings\n%s%s\nwant none", got.status, got.stdout, got.stderr)
			}
		})
	}
}

// setupHarness returns a text for a shell that holds the common parts of
// the setup script and a function main with the given body. It holds no
// step, and the tests that use it replace every program that would change
// something by a function.
func setupHarness(body string) string {
	return "name='starshift'\nkey_fingerprint='" + DockerKeyFingerprint + "'\n" +
		setupPrelude + setupPackages + setupTemporary + setupEngine +
		"\nmain() {\n" + body + "\n}\n{ main \"$@\"; exit 70; }\n"
}

// posixShells are the shells under which the functions of the script are
// tested: the sh of Debian and Ubuntu, and Bash.
func posixShells() []string { return []string{"dash", "bash"} }

// The comparison of the version of an engine with the minimum.
//
// Spec: HST-047
func TestSetupScript_EngineVersion(t *testing.T) {
	versions := map[string]string{
		"29.8.2": "yes", "29.8.3": "yes", "29.8.10": "yes", "29.9.0": "yes", "29.10.2": "yes", "29.100.0": "yes",
		"30.0.0": "yes", "100.0.0": "yes", "29.8.2+build.7": "yes", "29.10.0-rc.1": "yes", "29.08.02": "yes",
		"29.8.1": "no", "29.8.0": "no", "29.7.9": "no", "29.4.0": "no", "29.0.4": "no", "28.5.2": "no", "28.10.9": "no",
		"9.99.99": "no", "2.98.2": "no", "29.8.2-rc.1": "no", "29.8.2-beta": "no",
		"29.8": "no", "29": "no", "": "no", "dev": "no", "v29.8.2": "no", "29.8.x": "no", "29..2": "no",
		"29.8.2.1": "yes", "129999.1.1": "no", "29.8.-2": "no", "29 .8.2": "no",
	}
	var arguments []string
	for version := range versions {
		arguments = append(arguments, version)
	}
	slices.Sort(arguments)
	body := "\tfor candidate in \"$@\"; do\n\t\tif engine_version_is_supported \"$candidate\"; then\n\t\t\tprintf '%s=yes\\n' \"$candidate\"\n\t\telse\n\t\t\tprintf '%s=no\\n' \"$candidate\"\n\t\tfi\n\tdone\n\texit 0"
	for _, shell := range posixShells() {
		t.Run(shell, func(t *testing.T) {
			got := runShell(t, setupHarness(body), shell, append([]string{"-s", "--"}, arguments...)...)
			if got.status != 0 || got.stderr != "" {
				t.Fatalf("got status %d and %q, want status 0", got.status, got.stderr)
			}
			lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
			if len(lines) != len(arguments) {
				t.Fatalf("got %d lines, want %d", len(lines), len(arguments))
			}
			for i, version := range arguments {
				if want := version + "=" + versions[version]; lines[i] != want {
					t.Errorf("version %q: got %q, want %q", version, lines[i], want)
				}
			}
		})
	}
}

// The preview: the script reads the simulated transaction, refuses an
// upgrade and a removal before anything is installed, and names every
// package of the transaction with its version for the installation. The
// package manager is a function of the test, which prints a simulation
// and notes the installation.
//
// Spec: HST-047, HST-049
func TestSetupScript_Preview(t *testing.T) {
	const fresh = `Reading package lists...
Building dependency tree...
The following NEW packages will be installed:
  ca-certificates curl libcurl4t64 openssl
0 upgraded, 4 newly installed, 0 to remove and 0 not upgraded.
Inst openssl (3.5.10-1~deb13u1 Debian-Security:13/stable-security [amd64])
Inst ca-certificates (20250419+deb13u1 Debian:13.8/stable, Debian-Security:13/stable-security [all])
Inst libcurl4t64 (8.14.1-2+deb13u7 Debian:13.8/stable [amd64])
Inst curl (8.14.1-2+deb13u7 Debian:13.8/stable [amd64])
Conf openssl (3.5.10-1~deb13u1 Debian-Security:13/stable-security [amd64])
Conf ca-certificates (20250419+deb13u1 Debian:13.8/stable, Debian-Security:13/stable-security [all])
Conf libcurl4t64 (8.14.1-2+deb13u7 Debian:13.8/stable [amd64])
Conf curl (8.14.1-2+deb13u7 Debian:13.8/stable [amd64])
`
	const installing = "installation: --no-install-recommends --no-remove --trivial-only install --"
	const changes = "the installation would change installed packages, which this script never requests."
	tests := []struct {
		name       string
		simulation string
		// failing is the use of the package manager that fails, if any.
		failing string
		status  int
		// stdout and stderr must be part of the outputs.
		stdout string
		stderr string
	}{
		{
			name: "new_packages", simulation: fresh,
			stdout: installing + " openssl=3.5.10-1~deb13u1 ca-certificates=20250419+deb13u1 libcurl4t64=8.14.1-2+deb13u7 curl=8.14.1-2+deb13u7\nfinished\n",
		},
		{
			name:       "package_with_epoch_and_architecture",
			simulation: "Inst docker-ce (5:29.10.2-1~debian.13~trixie Docker:13/trixie [amd64])\nInst libseccomp2:arm64 (2.6.0-2 Debian:13.8/stable [arm64])\n",
			stdout:     installing + " docker-ce=5:29.10.2-1~debian.13~trixie libseccomp2:arm64=2.6.0-2\nfinished\n",
		},
		{name: "package_without_a_source", simulation: "Inst local-package (1.0)\n", stdout: installing + " local-package=1.0\nfinished\n"},
		// The simulation of Ubuntu 26.04 for an image that is not up to date.
		{
			name: "upgrade", status: SetupStatusRefused,
			simulation: "Inst openssl-provider-legacy [3.5.5-1ubuntu3.7] (3.5.5-1ubuntu3.8 Ubuntu:26.04/resolute-updates [amd64])\nConf openssl-provider-legacy (3.5.5-1ubuntu3.8 Ubuntu:26.04/resolute-updates [amd64])\nInst libssl3t64 [3.5.5-1ubuntu3.7] (3.5.5-1ubuntu3.8 Ubuntu:26.04/resolute-updates [amd64])\n" + fresh,
			stdout:     "test: the installation would upgrade: openssl-provider-legacy libssl3t64\n",
			stderr:     "refused: test: " + changes + " To upgrade: openssl-provider-legacy libssl3t64. To remove: none. Nothing was installed\n",
		},
		{
			name: "removal", status: SetupStatusRefused,
			simulation: "Remv containerd [1.7.24~ds1-6]\nRemv runc [1.1.15+ds1-2]\nInst containerd.io (2.4.3-1~debian.13~trixie Docker:13/trixie [amd64])\n",
			stdout:     "test: the installation would remove: containerd runc\n",
			stderr:     "refused: test: " + changes + " To upgrade: none. To remove: containerd runc. Nothing was installed\n",
		},
		{
			name: "removal_with_its_configuration", status: SetupStatusRefused, simulation: "Purg docker.io [26.1.5+dfsg1-9]\n" + fresh,
			stderr: "refused: test: " + changes + " To upgrade: none. To remove: docker.io. Nothing was installed\n",
		},
		{
			name: "upgrade_and_removal", status: SetupStatusRefused,
			simulation: "Remv runc [1.1.15+ds1-2]\nInst libc6 [2.41-12] (2.41-13 Debian:13.8/stable [amd64])\n" + fresh,
			stderr:     "refused: test: " + changes + " To upgrade: libc6. To remove: runc. Nothing was installed\n",
		},
		{
			name: "nothing_to_install", status: SetupStatusFailed, simulation: "Reading package lists...\n0 upgraded, 0 newly installed, 0 to remove and 0 not upgraded.\n",
			stderr: "failed: test: the simulation showed no package to install\n",
		},
		{
			name: "line_without_a_version", status: SetupStatusFailed, simulation: "Inst curl\n",
			stderr: "failed: test: the simulation showed a line that this script cannot read: Inst curl\n",
		},
		{
			name: "version_that_is_no_version", status: SetupStatusFailed, simulation: "Inst curl (1.0;id Debian [amd64])\n",
			stderr: "failed: test: the simulation showed a line that this script cannot read: Inst curl (1.0;id Debian [amd64])\n",
		},
		{
			name: "name_that_is_no_name", status: SetupStatusFailed, simulation: "Inst $(id) (1.0 Debian [amd64])\n",
			stderr: "failed: test: the simulation showed a line that this script cannot read: Inst $(id) (1.0 Debian [amd64])\n",
		},
		{
			name: "simulation_fails", status: SetupStatusFailed, simulation: fresh, failing: "--simulate",
			stderr: "failed: test: the package manager could not simulate the installation\n",
		},
		{
			name: "installation_aborts", status: SetupStatusFailed, simulation: fresh, failing: "--trivial-only",
			stdout: "test: installing: openssl=3.5.10-1~deb13u1",
			stderr: "failed: test: the package manager did not complete the installation. If it aborted because of a removal or because the operation is not trivial, the server changed since the preview: run the script again\n",
		},
	}
	// The function main replaces the package manager: "$1" is the file of
	// the simulation and "$2" the use that fails.
	const body = `	where='test'
	simulation=$1
	failing=$2
	package_manager() {
		case " $* " in
		*" $failing "*) return 100 ;;
		*' --simulate '*)
			[ "$*" = '--simulate --no-install-recommends install -- ca-certificates curl' ] || exit 99
			cat -- "$simulation"
			;;
		*) printf 'installation: %s\n' "$*" ;;
		esac
	}
	install_packages ca-certificates curl
	printf 'finished\n'
	exit 0`
	for _, shell := range posixShells() {
		t.Run(shell, func(t *testing.T) {
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					file := filepath.Join(t.TempDir(), "simulation")
					if err := os.WriteFile(file, []byte(tt.simulation), 0o600); err != nil {
						t.Fatalf("write the simulation: got %v, want no error", err)
					}
					failing := tt.failing
					if failing == "" {
						failing = "--never"
					}
					got := runShell(t, setupHarness(body), shell, "-s", "--", file, failing)
					if got.status != tt.status || !strings.Contains(got.stdout, tt.stdout) || !strings.HasSuffix(got.stderr, tt.stderr) {
						t.Errorf("got status %d, %q and %q, want status %d, %q on standard output and %q at the end of standard error", got.status, got.stdout, got.stderr, tt.status, tt.stdout, tt.stderr)
					}
					if tt.status == SetupStatusRefused && strings.Contains(got.stdout, "installation:") {
						t.Errorf("got an installation after the refusal: %q, want none", got.stdout)
					}
				})
			}
		})
	}
}

// The comparison of the fingerprint of the key, with a function of the
// test in the place of gpg.
//
// Spec: HST-047
func TestSetupScript_Fingerprint(t *testing.T) {
	const sub = "sub:-:4096:1:7EA0A9C3F273FCD8:1487788586::::::s::::::23:\nfpr:::::::::D3306A018370199E527AE7997EA0A9C3F273FCD8:\n"
	key := func(fingerprint string) string {
		return "pub:-:4096:1:8D81803C0EBFCD88:1487788586:::-:::scSC::::::23::0:\nfpr:::::::::" + fingerprint + ":\nuid:-::::1487792064::A:::Docker Release (CE deb) <docker@docker.com>::::::::::0:\n" + sub
	}
	const other = "0123456789ABCDEF0123456789ABCDEF01234567"
	tests := []struct {
		name    string
		listing string
		status  int
		stdout  string
	}{
		{
			"equal", key(DockerKeyFingerprint), 0,
			"test: the key has the fingerprint " + DockerKeyFingerprint + "\ntest: the fingerprint equals the one that starshift knows\naccepted\n",
		},
		{
			"other", key(other), SetupStatusRefused,
			"test: the key has the fingerprint " + other + "\ntest: the expected fingerprint is " + DockerKeyFingerprint + "\n",
		},
		{"two_keys_of_which_one_is_another", key(DockerKeyFingerprint) + key(other), SetupStatusRefused, "test: the key has the fingerprint " + other + "\n"},
		{
			"other_key_with_the_known_key_as_its_subkey", key(other) + "sub:-:4096:1:8D81803C0EBFCD88:1487788586::::::s::::::23:\nfpr:::::::::" + DockerKeyFingerprint + ":\n", SetupStatusRefused,
			"test: the key has the fingerprint " + other + "\n",
		},
		{"no_key", "", SetupStatusRefused, "test: the expected fingerprint is " + DockerKeyFingerprint + "\n"},
		{"fingerprint_that_is_none", key("$(id)"), SetupStatusRefused, "test: the key has the fingerprint unreadable\n"},
		{"fingerprint_in_lower_case", key(strings.ToLower(DockerKeyFingerprint)), SetupStatusRefused, "test: the key has the fingerprint unreadable\n"},
	}
	// "$1" is a temporary directory of the test and "$2" the listing that
	// the stand-in for gpg prints.
	const body = `	where='test'
	temporary=$1
	listing_file=$2
	gpg() {
		cat -- "$listing_file"
	}
	check_fingerprint /dev/null 'the fingerprints differ. The key is not stored'
	printf 'accepted\n'
	exit 0`
	for _, shell := range posixShells() {
		t.Run(shell, func(t *testing.T) {
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					directory := t.TempDir()
					file := filepath.Join(directory, "listing")
					if err := os.WriteFile(file, []byte(tt.listing), 0o600); err != nil {
						t.Fatalf("write the listing: got %v, want no error", err)
					}
					got := runShell(t, setupHarness(body), shell, "-s", "--", directory, file)
					wantStderr := ""
					if tt.status == SetupStatusRefused {
						wantStderr = "refused: test: the fingerprints differ. The key is not stored\n"
					}
					if got.status != tt.status || !strings.Contains(got.stdout, tt.stdout) || got.stderr != wantStderr {
						t.Errorf("got status %d, %q and %q, want status %d, %q on standard output and %q on standard error", got.status, got.stdout, got.stderr, tt.status, tt.stdout, wantStderr)
					}
					if tt.status != 0 && strings.Contains(got.stdout, "accepted") {
						t.Errorf("got the key accepted: %q, want it refused", got.stdout)
					}
				})
			}
		})
	}
}
