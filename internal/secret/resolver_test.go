package secret

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// counted returns the definition of a secret whose command appends a
// line with the name of the secret to the file that COUNT names, and
// then runs the given text.
func counted(name, text string) Definition {
	return Definition{
		Name: name, Kind: SourceCommand, Source: `echo ` + name + ` >>"$COUNT"; ` + text,
		PassEnvironment: []string{"COUNT"},
	}
}

// SCT-011-1 and SCT-011-2 at the level of the resolver: a secret that is
// needed is read once, whoever needs it and however often, and a secret
// that is not needed is not read.
//
// Spec: SCT-011, SCT-012
func TestResolve_OnNeedAndOnce(t *testing.T) {
	p := newProject(t)
	count := filepath.Join(p.home, "count")
	p.set("COUNT", count)
	p.set("NEEDED_VARIABLE", "value-of-the-needed-variable")
	p.set("OTHER_VARIABLE", "value-of-the-other-variable")
	p.write("needed", []byte("value-of-the-needed-file\n"), 0o600)
	// The sources of the secrets that are not needed would all fail.
	p.write("open-to-all", []byte("value-of-a-file-that-is-refused"), 0o644)
	r := p.resolver(
		counted("a", "date +%s%N"),
		counted("b", "exit 1"),
		Definition{Name: "v", Kind: SourceEnvironment, Source: "NEEDED_VARIABLE"},
		Definition{Name: "w", Kind: SourceEnvironment, Source: "OTHER_VARIABLE"},
		Definition{Name: "unset", Kind: SourceEnvironment, Source: "NOT_SET_ANYWHERE"},
		Definition{Name: "f", Kind: SourceFile, Source: "needed"},
		Definition{Name: "refused", Kind: SourceFile, Source: "open-to-all"},
		Definition{Name: "missing", Kind: SourceFile, Source: "does-not-exist"},
	)
	if ran := lines(t, count); len(ran) != 0 || len(p.lookedUp()) != 0 {
		t.Fatalf("before Resolve: got the commands %v and the lookups %v, want none", ran, p.lookedUp())
	}

	first := map[string][]byte{}
	for round := range 3 {
		report, err := r.Resolve(t.Context(), "a", "v", "f", "a", "f")
		if err != nil || len(report.Failures) != 0 {
			t.Fatalf("Resolve, round %d: got %+v, %v, want no failure", round, report.Failures, err)
		}
		for _, name := range []string{"a", "v", "f"} {
			value, resolved := r.Value(name)
			if !resolved {
				t.Fatalf("Value(%s), round %d: got none, want a value", name, round)
			}
			if round == 0 {
				first[name] = value.Reveal()
			} else if !bytes.Equal(value.Reveal(), first[name]) {
				t.Errorf("Value(%s), round %d: got another value than in the first round, want the same for every consumer", name, round)
			}
		}
		// The sources would give other values by now.
		p.set("NEEDED_VARIABLE", "changed-value-of-the-variable")
		p.write("needed", []byte("changed-value-of-the-file\n"), 0o600)
	}

	if ran := lines(t, count); !slices.Equal(ran, []string{"a"}) {
		t.Errorf("commands that ran: got %v, want the command of a exactly once", ran)
	}
	if string(first["v"]) != "value-of-the-needed-variable" || string(first["f"]) != "value-of-the-needed-file" {
		t.Errorf("values: got other values than the sources held at the first resolution")
	}
	for _, name := range p.lookedUp() {
		if slices.Contains([]string{"OTHER_VARIABLE", "NOT_SET_ANYWHERE"}, name) {
			t.Errorf("lookups: got one of %s, want none: its secret is not needed", name)
		}
	}
	if got := countOf(p.lookedUp(), "NEEDED_VARIABLE"); got != 1 {
		t.Errorf("lookups of NEEDED_VARIABLE as a source: got %d, want 1", got)
	}
	for _, name := range []string{"b", "w", "unset", "refused", "missing", "not_defined"} {
		if _, resolved := r.Value(name); resolved {
			t.Errorf("Value(%s): got a value, want none: the secret was not needed", name)
		}
	}
}

// countOf returns how often a name occurs.
func countOf(names []string, name string) int {
	count := 0
	for _, other := range names {
		if other == name {
			count++
		}
	}
	return count
}

// SCT-011-3 at the level of the resolver: another invocation reads the
// sources again.
//
// Spec: SCT-011
func TestResolve_EveryInvocationReadsAgain(t *testing.T) {
	p := newProject(t)
	count := filepath.Join(p.home, "count")
	p.set("COUNT", count)
	definition := counted("a", "printf value")
	for range 2 {
		wantValue(t, p.resolver(definition), "a", []byte("value"))
	}
	if ran := lines(t, count); len(ran) != 2 {
		t.Errorf("runs of the command in two invocations: got %d, want 2", len(ran))
	}
}

// A failure is final: the source is not read again, and every call that
// names the secret reports it.
//
// Spec: SCT-011, SCT-014
func TestResolve_FailureIsFinal(t *testing.T) {
	p := newProject(t)
	count := filepath.Join(p.home, "count")
	p.set("COUNT", count)
	r := p.resolver(
		counted("failing", "exit 4"),
		Definition{Name: "unset", Kind: SourceEnvironment, Source: "LATER_SET"},
		Definition{Name: "missing", Kind: SourceFile, Source: "later-written"},
	)
	for round := range 2 {
		report, err := r.Resolve(t.Context(), "missing", "failing", "unset")
		if err != nil {
			t.Fatalf("Resolve, round %d: got error %v, want none", round, err)
		}
		var codes []exit.Code
		for _, failure := range report.Failures {
			codes = append(codes, failure.Err.Code)
		}
		want := []exit.Code{exit.SecretCommandFailed, exit.SecretSourceMissing, exit.SecretSourceMissing}
		if !slices.Equal(codes, want) {
			t.Errorf("failures, round %d: got %v, want %v", round, codes, want)
		}
		// The sources would succeed by now.
		p.set("LATER_SET", "value-that-comes-too-late")
		p.write("later-written", []byte("value-that-comes-too-late"), 0o600)
	}
	if ran := lines(t, count); len(ran) != 1 {
		t.Errorf("runs of the failing command: got %d, want 1", len(ran))
	}
}

// SCT-013-2 at the level of the resolver: every failure of a call is
// reported, not only the first, in the order of the configuration, and
// the secrets that did not fail have their values.
//
// Spec: SCT-013, SCT-014
func TestResolve_ReportsEveryFailure(t *testing.T) {
	p := newProject(t)
	p.set("EMPTY", "")
	p.set("GOOD", "value-of-a-good-variable")
	p.write("open", []byte("content-of-an-open-file"), 0o640)
	p.write("folder/placeholder", []byte("x"), 0o600)
	p.write("large", bytes.Repeat([]byte("x"), maxContent+1), 0o600)
	p.write("document.json", []byte(`{"port":5432,"name":"db"}`), 0o600)
	slow := commandOf("times_out", "exec sleep 30")
	slow.Timeout = 400 * time.Millisecond
	r := p.resolver(
		Definition{Name: "unset", Kind: SourceEnvironment, Source: "NOT_SET_ANYWHERE"},
		Definition{Name: "good", Kind: SourceEnvironment, Source: "GOOD"},
		Definition{Name: "kind", Kind: SourceFile, Source: "folder"},
		Definition{Name: "mode", Kind: SourceFile, Source: "open"},
		commandOf("fails", "exit 7"),
		slow,
		Definition{Name: "large", Kind: SourceFile, Source: "large", Format: FormatBinary},
		commandOf("no_text", `printf '\377'`),
		Definition{Name: "no_field", Kind: SourceFile, Source: "document.json", Format: FormatJSON, Field: "/password"},
		Definition{Name: "number", Kind: SourceFile, Source: "document.json", Format: FormatJSON, Field: "/port"},
		Definition{Name: "name", Kind: SourceFile, Source: "document.json", Format: FormatJSON, Field: "/name"},
		Definition{Name: "empty", Kind: SourceEnvironment, Source: "EMPTY"},
		Definition{Name: "no_source"},
	)
	names := []string{"empty", "number", "no_field", "no_text", "large", "times_out", "fails", "mode", "kind", "good", "unset", "name", "no_source"}
	report, err := r.Resolve(t.Context(), names...)
	if err != nil {
		t.Fatalf("Resolve: got error %v, want none", err)
	}
	want := []struct {
		secret string
		code   exit.Code
		source string
	}{
		{secret: "unset", code: exit.SecretSourceMissing, source: "the environment variable NOT_SET_ANYWHERE"},
		{secret: "kind", code: exit.SecretSourceInvalid, source: "the file folder"},
		{secret: "mode", code: exit.SecretFilePermissions, source: "the file open"},
		{secret: "fails", code: exit.SecretCommandFailed, source: "the command exit 7"},
		{secret: "times_out", code: exit.SecretCommandTimeout, source: "the command exec sleep 30"},
		{secret: "large", code: exit.SecretTooLarge, source: "the file large"},
		{secret: "no_text", code: exit.SecretValueInvalid, source: "the command printf"},
		{secret: "no_field", code: exit.SecretFieldMissing, source: "the file document.json"},
		{secret: "number", code: exit.SecretFieldNotString, source: "the file document.json"},
		{secret: "empty", code: exit.SecretEmpty, source: "the environment variable EMPTY"},
		{secret: "no_source", code: exit.SecretSourceInvalid, source: "no source"},
	}
	if len(report.Failures) != len(want) {
		t.Fatalf("failures: got %d (%+v), want %d", len(report.Failures), report.Failures, len(want))
	}
	seen := map[exit.Code]bool{}
	for i, failure := range report.Failures {
		if !slices.Equal(failure.Secrets, []string{want[i].secret}) {
			t.Errorf("failure %d: got the secrets %v, want %s", i, failure.Secrets, want[i].secret)
			continue
		}
		checkFailure(t, failure.Err, want[i].code, "the secret "+want[i].secret, want[i].source)
		seen[failure.Err.Code] = true
	}
	// Every code of the table of SCT-014 that a resolution reports.
	// secret.not_deliverable is the code of a consumer of a value
	// (SCT-016), and secret.not_given that of the check of a release
	// record (SCT-026): no read of a source reports either.
	for _, declared := range exit.Codes() {
		if strings.HasPrefix(string(declared.Code), "secret.") && declared.Code != exit.SecretNotDeliverable && declared.Code != exit.SecretNotGiven && !seen[declared.Code] {
			t.Errorf("code %s: got no failure with it, want one in this test", declared.Code)
		}
	}
	for _, name := range []string{"good", "name"} {
		if _, resolved := r.Value(name); !resolved {
			t.Errorf("Value(%s): got none, want its value: the failures of other secrets do not concern it", name)
		}
	}
}

// SCT-008-1 and SCT-008-2: secrets with identical sources share one
// read, each through its own field.
//
// Spec: SCT-008
func TestResolve_OneReadForSeveralSecrets(t *testing.T) {
	const document = `printf '{"data":{"username":"app","password":"p4ss-of-the-app"}}'`
	field := func(name, pointer string, change func(*Definition)) Definition {
		definition := counted(name, document)
		// The command string is the same for every secret.
		definition.Source = `echo run >>"$COUNT"; ` + document
		definition.Format, definition.Field = FormatJSON, pointer
		if change != nil {
			change(&definition)
		}
		return definition
	}
	tests := []struct {
		name   string
		second func(*Definition)
		runs   int
	}{
		{name: "identical_declarations", runs: 1},
		{name: "timeout_written_as_the_default", second: func(d *Definition) { d.Timeout = DefaultTimeout }, runs: 1},
		{name: "other_pass_environment", second: func(d *Definition) { d.PassEnvironment = []string{"COUNT", "OTHER"} }, runs: 2},
		{name: "pass_environment_in_another_order", second: func(d *Definition) { d.PassEnvironment = []string{"OTHER", "COUNT"} }, runs: 2},
		{name: "other_timeout", second: func(d *Definition) { d.Timeout = 2 * DefaultTimeout }, runs: 2},
		{name: "other_command", second: func(d *Definition) { d.Source += " " }, runs: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			count := filepath.Join(p.home, "count")
			p.set("COUNT", count)
			first := field("db_user", "/data/username", func(d *Definition) {
				if tt.name == "pass_environment_in_another_order" {
					d.PassEnvironment = []string{"COUNT", "OTHER"}
				}
			})
			r := p.resolver(first, field("db_password", "/data/password", tt.second))
			report, err := r.Resolve(t.Context(), "db_password", "db_user")
			if err != nil || len(report.Failures) != 0 {
				t.Fatalf("Resolve: got %+v, %v, want no failure", report.Failures, err)
			}
			if ran := lines(t, count); len(ran) != tt.runs {
				t.Errorf("runs of the command: got %d, want %d", len(ran), tt.runs)
			}
			for name, want := range map[string]string{"db_user": "app", "db_password": "p4ss-of-the-app"} {
				if value, resolved := r.Value(name); !resolved || string(value.Reveal()) != want {
					t.Errorf("Value(%s): got resolved %t, want the field of the secret", name, resolved)
				}
			}
		})
	}
}

// A shared read is done once also when its secrets are needed at
// different times, and a variable that two secrets name is read once.
//
// Spec: SCT-008, SCT-011
func TestResolve_SharedReadAcrossCalls(t *testing.T) {
	p := newProject(t)
	count := filepath.Join(p.home, "count")
	p.set("COUNT", count)
	p.set("DOCUMENT", `{"a":"value-a","b":"value-b"}`)
	document := `printf '{"u":"user-of-the-app","p":"pass-of-the-app"}'`
	user, pass := counted("user", document), counted("pass", document)
	user.Source, pass.Source = `echo run >>"$COUNT"; `+document, `echo run >>"$COUNT"; `+document
	user.Format, user.Field = FormatJSON, "/u"
	pass.Format, pass.Field = FormatJSON, "/p"
	r := p.resolver(user, pass,
		Definition{Name: "a", Kind: SourceEnvironment, Source: "DOCUMENT", Format: FormatJSON, Field: "/a"},
		Definition{Name: "b", Kind: SourceEnvironment, Source: "DOCUMENT", Format: FormatJSON, Field: "/b"},
	)
	wantValue(t, r, "user", []byte("user-of-the-app"))
	wantValue(t, r, "a", []byte("value-a"))
	if _, resolved := r.Value("pass"); resolved {
		t.Errorf("Value(pass) before it is needed: got a value, want none")
	}
	p.set("DOCUMENT", `{"a":"changed","b":"changed"}`)
	wantValue(t, r, "pass", []byte("pass-of-the-app"))
	wantValue(t, r, "b", []byte("value-b"))
	if ran := lines(t, count); len(ran) != 1 {
		t.Errorf("runs of the shared command: got %d, want 1", len(ran))
	}
	if got := countOf(p.lookedUp(), "DOCUMENT"); got != 1 {
		t.Errorf("lookups of the shared variable: got %d, want 1", got)
	}
}

// The failure of a shared read is reported once and applies to every
// needed secret that uses it; a secret whose own field fails is reported
// on its own.
//
// Spec: SCT-008, SCT-014
func TestResolve_SharedFailure(t *testing.T) {
	p := newProject(t)
	count := filepath.Join(p.home, "count")
	p.set("COUNT", count)
	shared := func(name, pointer string) Definition {
		definition := counted(name, "exit 9")
		definition.Source = `echo run >>"$COUNT"; exit 9`
		definition.Format, definition.Field = FormatJSON, pointer
		return definition
	}
	p.write("document.json", []byte(`{"a":"value-a","n":1}`), 0o600)
	file := func(name, pointer string) Definition {
		return Definition{Name: name, Kind: SourceFile, Source: "document.json", Format: FormatJSON, Field: pointer}
	}
	r := p.resolver(shared("user", "/u"), file("a", "/a"), shared("pass", "/p"), shared("unused", "/x"), file("n", "/n"), file("m", "/m"))

	report, err := r.Resolve(t.Context(), "pass", "a", "n", "m", "user")
	if err != nil {
		t.Fatalf("Resolve: got error %v, want none", err)
	}
	if len(report.Failures) != 3 {
		t.Fatalf("failures: got %d (%+v), want 3", len(report.Failures), report.Failures)
	}
	if got := report.Failures[0]; !slices.Equal(got.Secrets, []string{"user", "pass"}) {
		t.Errorf("failure of the shared read: got the secrets %v, want user and pass", got.Secrets)
	} else {
		checkFailure(t, got.Err, exit.SecretCommandFailed, "the secrets user and pass", "exit status 9", "secrets check --show-command-output user pass")
	}
	checkFailure(t, report.Failures[1].Err, exit.SecretFieldNotString, "the secret n ")
	checkFailure(t, report.Failures[2].Err, exit.SecretFieldMissing, "the secret m ")
	wantValue(t, r, "a", []byte("value-a"))
	if ran := lines(t, count); len(ran) != 1 {
		t.Errorf("runs of the shared command: got %d, want 1", len(ran))
	}

	// A later call that needs another secret of the read reports the
	// failure for the secrets that it names.
	later, err := r.Resolve(t.Context(), "unused", "user")
	if err != nil || len(later.Failures) != 1 || !slices.Equal(later.Failures[0].Secrets, []string{"user", "unused"}) {
		t.Errorf("later call: got %+v, %v, want one failure for user and unused", later.Failures, err)
	}
	if ran := lines(t, count); len(ran) != 1 {
		t.Errorf("runs of the shared command after the later call: got %d, want 1", len(ran))
	}
}

// The warning for a value that is too short to be filtered is returned
// to the caller, once for each secret, and nothing is printed.
//
// Spec: SCT-028
func TestResolve_ReportsShortValues(t *testing.T) {
	p := newProject(t)
	p.set("PIN", "1234")
	p.set("LONG", "a-value-that-is-long-enough")
	p.set("LINES", "end\na-second-line-that-is-long")
	// A short last line is the rest of an encoded body in most key
	// files, and it causes no warning.
	p.set("REST", "a-first-line-that-is-long\nQ==\n")
	p.set("EXACT", "123456")
	definitions := []Definition{
		{Name: "pin", Kind: SourceEnvironment, Source: "PIN"},
		{Name: "long", Kind: SourceEnvironment, Source: "LONG"},
		{Name: "lines", Kind: SourceEnvironment, Source: "LINES"},
		{Name: "exact", Kind: SourceEnvironment, Source: "EXACT"},
		{Name: "rest", Kind: SourceEnvironment, Source: "REST"},
		{Name: "same_pin", Kind: SourceEnvironment, Source: "PIN"},
	}
	r := p.resolver(definitions...)
	report, err := r.Resolve(t.Context(), "same_pin", "lines", "long", "pin", "exact", "rest")
	if err != nil || len(report.Failures) != 0 {
		t.Fatalf("Resolve: got %+v, %v, want no failure", report.Failures, err)
	}
	if want := []string{"pin", "lines", "same_pin"}; !slices.Equal(report.Unfiltered, want) {
		t.Errorf("secrets that are not filtered: got %v, want %v", report.Unfiltered, want)
	}
	again, err := r.Resolve(t.Context(), "pin", "lines", "same_pin")
	if err != nil || len(again.Unfiltered) != 0 {
		t.Errorf("second call: got the warnings %v, %v, want none: a warning is due once", again.Unfiltered, err)
	}
}

// Every resolved value is in the set of known values when Value returns
// it, so that a filter of the invocation replaces it.
//
// Spec: SCT-028
func TestResolve_AddsValuesToTheKnownSet(t *testing.T) {
	p := newProject(t)
	p.set("API_KEY", "value-of-the-variable-4be1")
	p.write("key", []byte("value-of-the-file-77f0\nsecond-line-of-the-file\n"), 0o600)
	options := p.options(
		Definition{Name: "v", Kind: SourceEnvironment, Source: "API_KEY"},
		Definition{Name: "f", Kind: SourceFile, Source: "key"},
		commandOf("c", "printf value-of-the-command-c0de"),
		commandOf("unneeded", "printf value-that-nobody-needs"),
	)
	r := NewResolver(options)
	var relayed bytes.Buffer
	filter := NewFilter(&relayed, options.Known)
	const text = "v=value-of-the-variable-4be1 f=value-of-the-file-77f0 second-line-of-the-file c=value-of-the-command-c0de unneeded=value-that-nobody-needs\n"
	if _, err := filter.Write([]byte(text)); err != nil {
		t.Fatalf("write before the resolution: got error %v, want none", err)
	}
	if report, err := r.Resolve(t.Context(), "v", "f", "c"); err != nil || len(report.Failures) != 0 {
		t.Fatalf("Resolve: got %+v, %v, want no failure", report.Failures, err)
	}
	if _, err := filter.Write([]byte(text)); err != nil {
		t.Fatalf("write after the resolution: got error %v, want none", err)
	}
	if err := filter.Close(); err != nil {
		t.Fatalf("close the filter: got error %v, want none", err)
	}
	want := text + "v=[redacted] f=[redacted] [redacted] c=[redacted] unneeded=value-that-nobody-needs\n"
	if relayed.String() != want {
		t.Errorf("relayed output:\n got %q\nwant %q", relayed.String(), want)
	}
}

// Without a set of the caller the resolver has one of its own.
func TestNewResolver_WithoutAKnownSet(t *testing.T) {
	p := newProject(t)
	p.set("API_KEY", "value-of-the-variable")
	options := p.options(Definition{Name: "v", Kind: SourceEnvironment, Source: "API_KEY"})
	options.Known = nil
	wantValue(t, NewResolver(options), "v", []byte("value-of-the-variable"))
}

// SCT-015 at the level of the resolver: a name is all that a call gives.
// A name that the configuration does not define is refused before
// anything is read, whatever it looks like, and nothing of it is run,
// opened or looked up.
//
// Spec: SCT-015
func TestResolve_NameThatIsNotDefined(t *testing.T) {
	p := newProject(t)
	count := filepath.Join(p.home, "count")
	marker := filepath.Join(p.home, "marker")
	p.set("COUNT", count)
	p.set("FROM_A_RECORD", "value-of-a-variable-of-the-machine")
	outside := writeFile(t, filepath.Join(p.home, "private"), []byte("content-of-a-private-file"), 0o600)
	r := p.resolver(counted("db_password", "printf value-of-the-local-source"))
	tests := []struct {
		name   string
		secret string
	}{
		{name: "command", secret: "touch " + marker},
		{name: "substitution", secret: "$(touch " + marker + ")"},
		{name: "absolute_path", secret: outside},
		{name: "relative_path", secret: "../home/private"},
		{name: "variable", secret: "FROM_A_RECORD"},
		{name: "empty", secret: ""},
		{name: "other_letter_case", secret: "DB_PASSWORD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report, err := r.Resolve(t.Context(), "db_password", tt.secret)
			var undefined *UndefinedError
			if !errors.As(err, &undefined) || undefined.Name != tt.secret {
				t.Fatalf("Resolve: got error %v, want an *UndefinedError for %q", err, tt.secret)
			}
			if len(report.Failures) != 0 || len(report.Unfiltered) != 0 {
				t.Errorf("report: got %+v, want an empty one", report)
			}
			if r.Defined(tt.secret) {
				t.Errorf("Defined(%q): got true, want false", tt.secret)
			}
			if _, resolved := r.Value(tt.secret); resolved {
				t.Errorf("Value(%q): got a value, want none", tt.secret)
			}
		})
	}
	if ran := lines(t, count); len(ran) != 0 {
		t.Errorf("runs of the command of db_password: got %d, want none: a call with a name that is not defined reads nothing", len(ran))
	}
	if created := lines(t, marker); created != nil {
		t.Errorf("marker file: got one, want none: a name is never run")
	}
	if slices.Contains(p.lookedUp(), "FROM_A_RECORD") {
		t.Errorf("lookups: got one of FROM_A_RECORD, want none: a name is never looked up as a variable")
	}
	if !r.Defined("db_password") {
		t.Errorf("Defined(db_password): got false, want true")
	}
	// The source is the one of the local configuration.
	wantValue(t, r, "db_password", []byte("value-of-the-local-source"))
}

// Of two definitions with the same name the first counts, and a change
// of the definitions of the caller after NewResolver changes nothing.
//
// Spec: SCT-015
func TestNewResolver_KeepsItsDefinitions(t *testing.T) {
	p := newProject(t)
	p.set("FIRST", "value-of-the-first-definition")
	p.set("SECOND", "value-of-the-second-definition")
	passed := []string{"FIRST"}
	definitions := []Definition{
		{Name: "a", Kind: SourceEnvironment, Source: "FIRST"},
		{Name: "a", Kind: SourceEnvironment, Source: "SECOND"},
		{Name: "c", Kind: SourceCommand, Source: "env", PassEnvironment: passed},
	}
	r := p.resolver(definitions...)
	definitions[0].Source = "SECOND"
	passed[0] = "SECOND"
	wantValue(t, r, "a", []byte("value-of-the-first-definition"))
	if got := r.secrets[r.positions["c"]].definition.PassEnvironment; !slices.Equal(got, []string{"FIRST"}) {
		t.Errorf("pass_environment of c: got %v, want the selections that NewResolver received", got)
	}
}

// Many calls at the same time resolve each secret once, and every call
// sees the same values.
//
// Spec: SCT-011
func TestResolve_Concurrent(t *testing.T) {
	p := newProject(t)
	count := filepath.Join(p.home, "count")
	p.set("COUNT", count)
	var definitions []Definition
	var names []string
	for i := range 4 {
		letter := string(rune('a' + i))
		p.set("VARIABLE_"+letter, "value-of-the-variable-"+letter)
		p.write("file_"+letter, []byte("value-of-the-file-"+letter+"\n"), 0o600)
		definitions = append(definitions,
			counted("command_"+letter, "printf value-of-the-command-"+letter),
			Definition{Name: "variable_" + letter, Kind: SourceEnvironment, Source: "VARIABLE_" + letter},
			Definition{Name: "file_" + letter, Kind: SourceFile, Source: "file_" + letter},
		)
		names = append(names, "command_"+letter, "variable_"+letter, "file_"+letter)
	}
	definitions = append(definitions, counted("failing", "exit 1"), Definition{Name: "unset", Kind: SourceEnvironment, Source: "NOT_SET_ANYWHERE"})
	r := p.resolver(definitions...)

	var calls sync.WaitGroup
	for i := range 16 {
		calls.Go(func() {
			// Every call needs another part of the secrets, in another
			// order.
			var needed []string
			for j := range names {
				if (i+j)%4 != 0 {
					needed = append(needed, names[(j*7+i)%len(names)])
				}
			}
			needed = append(needed, "failing", "unset")
			report, err := r.Resolve(t.Context(), needed...)
			if err != nil {
				t.Errorf("Resolve: got error %v, want none", err)
				return
			}
			if len(report.Failures) != 2 || report.Failures[0].Err.Code != exit.SecretCommandFailed || report.Failures[1].Err.Code != exit.SecretSourceMissing {
				t.Errorf("failures: got %+v, want those of failing and unset", report.Failures)
			}
			for _, name := range needed[:len(needed)-2] {
				kind, letter, _ := strings.Cut(name, "_")
				value, resolved := r.Value(name)
				if want := "value-of-the-" + kind + "-" + letter; !resolved || string(value.Reveal()) != want {
					t.Errorf("Value(%s): got resolved %t, want the value of its source", name, resolved)
				}
			}
		})
	}
	calls.Wait()

	ran := lines(t, count)
	slices.Sort(ran)
	if want := []string{"command_a", "command_b", "command_c", "command_d", "failing"}; !slices.Equal(ran, want) {
		t.Errorf("commands that ran: got %v, want each of %v once", ran, want)
	}
	for _, letter := range []string{"a", "b", "c", "d"} {
		if got := countOf(p.lookedUp(), "VARIABLE_"+letter); got != 1 {
			t.Errorf("lookups of VARIABLE_%s: got %d, want 1", letter, got)
		}
	}
}

func TestSourceKind_String(t *testing.T) {
	tests := []struct {
		kind SourceKind
		want string
	}{
		{kind: SourceCommand, want: "command"},
		{kind: SourceEnvironment, want: "environment"},
		{kind: SourceFile, want: "file"},
		{kind: 0, want: "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := tt.kind.String(); got != tt.want {
				t.Errorf("String: got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestFormat_String(t *testing.T) {
	tests := []struct {
		format Format
		want   string
	}{
		{format: FormatText, want: "text"},
		{format: FormatBinary, want: "binary"},
		{format: FormatJSON, want: "json"},
		{format: 9, want: "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := tt.format.String(); got != tt.want {
				t.Errorf("String: got %s, want %s", got, tt.want)
			}
		})
	}
}
