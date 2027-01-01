package transport

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// newRuntime returns a runtime directory of the test, which is removed
// with the test.
func newRuntime(t *testing.T) *RuntimeDir {
	t.Helper()
	runtime, err := NewRuntimeDir(environment(t, nil))
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	t.Cleanup(func() {
		if err := runtime.Remove(); err != nil {
			t.Errorf("Remove: got the error %v, want none", err)
		}
	})
	return runtime
}

// systemFiles returns the system-wide known hosts files of the trust
// sources of a test: two paths of a temporary directory of the test, so
// that the test names no file of the machine. The files do not exist.
func systemFiles(t *testing.T) []string {
	t.Helper()
	folder := t.TempDir()
	return []string{filepath.Join(folder, "ssh_known_hosts"), filepath.Join(folder, "ssh_known_hosts2")}
}

// Spec: HST-010, HST-022, HST-023, HST-028
func TestTrust_Arguments(t *testing.T) {
	// The project root holds every character that the client could
	// interpret in the value of an option.
	root := filepath.Join(t.TempDir(), `my "project" \ 100% ${HOME} ~ #1 'x'`)
	if err := os.Mkdir(root, 0o750); err != nil {
		t.Fatalf("creating the project root: %v", err)
	}
	project, err := NewProjectTrust(root)
	if err != nil {
		t.Fatalf("NewProjectTrust: got the error %v, want none", err)
	}
	quotedRoot := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(root)
	line := exampleLine(t, "web1.example.com", 1) + "\n"

	tests := []struct {
		name       string
		profile    Profile
		project    *ProjectTrust
		knownHosts string
		// operator holds the global known hosts files of the operator for
		// the server, where they are not the system-wide files, and
		// noOperator states that the operator names none.
		operator   []string
		noOperator bool
		// want holds the files of the option GlobalKnownHostsFile; the
		// placeholder stands for the runtime directory.
		want      []string
		consulted []string
	}{
		{
			name:    "isolated_with_nothing",
			profile: ProfileIsolated,
			want:    nil,
		},
		{
			name:      "isolated_with_project",
			profile:   ProfileIsolated,
			project:   project,
			want:      []string{`"` + quotedRoot + `/.starshift/known_hosts"`},
			consulted: []string{sourceProject},
		},
		{
			name:       "isolated_with_variable",
			profile:    ProfileIsolated,
			knownHosts: line,
			want:       []string{`"` + placeholder + `/known_hosts"`},
			consulted:  []string{sourceVariable},
		},
		{
			name:       "isolated_with_project_and_variable",
			profile:    ProfileIsolated,
			project:    project,
			knownHosts: line,
			want:       []string{`"` + quotedRoot + `/.starshift/known_hosts"`, `"` + placeholder + `/known_hosts"`},
			consulted:  []string{sourceProject, sourceVariable},
		},
		{
			name:      "operator_with_nothing",
			profile:   ProfileOperator,
			want:      []string{`"` + systemPlaceholder + `/ssh_known_hosts"`, `"` + systemPlaceholder + `/ssh_known_hosts2"`},
			consulted: []string{sourceOperator},
		},
		{
			name:       "operator_with_project_and_variable",
			profile:    ProfileOperator,
			project:    project,
			knownHosts: line,
			want:       []string{`"` + quotedRoot + `/.starshift/known_hosts"`, `"` + placeholder + `/known_hosts"`, `"` + systemPlaceholder + `/ssh_known_hosts"`, `"` + systemPlaceholder + `/ssh_known_hosts2"`},
			consulted:  []string{sourceProject, sourceVariable, sourceOperator},
		},
		{
			// Case HST-023-8: the global files that the configuration of
			// the operator names follow the files of starshift, and the
			// system-wide files, which that configuration replaced, are
			// not read.
			name:       "operator_with_global_files_of_its_own",
			profile:    ProfileOperator,
			project:    project,
			knownHosts: line,
			operator:   []string{"/etc/company/known hosts", "/etc/company/known_hosts2"},
			want:       []string{`"` + quotedRoot + `/.starshift/known_hosts"`, `"` + placeholder + `/known_hosts"`, `"/etc/company/known hosts"`, `"/etc/company/known_hosts2"`},
			consulted:  []string{sourceProject, sourceVariable, sourceOperator},
		},
		{
			name:       "operator_that_names_no_global_file",
			profile:    ProfileOperator,
			project:    project,
			noOperator: true,
			want:       []string{`"` + quotedRoot + `/.starshift/known_hosts"`},
			consulted:  []string{sourceProject, sourceOperator},
		},
		{
			// A file that both lists hold is given once.
			name:      "operator_that_names_the_project_file",
			profile:   ProfileOperator,
			project:   project,
			operator:  []string{project.File(), "/etc/company/known_hosts"},
			want:      []string{`"` + quotedRoot + `/.starshift/known_hosts"`, `"/etc/company/known_hosts"`},
			consulted: []string{sourceProject, sourceOperator},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime := newRuntime(t)
			system := systemFiles(t)
			trust, err := NewTrust(test.project, test.knownHosts, system, runtime)
			if err != nil {
				t.Fatalf("NewTrust: got the error %v, want none", err)
			}
			global := "GlobalKnownHostsFile=none"
			if len(test.want) > 0 {
				global = "GlobalKnownHostsFile=" + strings.NewReplacer(placeholder, runtime.Path(), systemPlaceholder, filepath.Dir(system[0])).Replace(strings.Join(test.want, " "))
			}
			want := []string{"-o", global}
			// The global files of the operator for the server are the
			// system-wide files where the operator names no others.
			var operator []string
			switch {
			case test.profile == ProfileIsolated:
				// The isolated profile reads no known hosts file of the
				// operator.
				want = append([]string{"-o", "UserKnownHostsFile=none"}, want...)
			case test.noOperator:
			case test.operator != nil:
				operator = test.operator
			default:
				operator = system
			}
			got := commandLine(trust.options(test.profile, operator))
			if !slices.Equal(got, want) {
				t.Errorf("arguments: got\n%q\nwant\n%q", got, want)
			}
			// The value of the option is read by the client as the files
			// that were meant.
			files, err := splitArguments(strings.TrimPrefix(got[len(got)-1], "GlobalKnownHostsFile="))
			if err != nil {
				t.Fatalf("value of GlobalKnownHostsFile: %v", err)
			}
			wantFiles := trust.files()
			for _, file := range operator {
				if !slices.Contains(wantFiles, file) {
					wantFiles = append(wantFiles, file)
				}
			}
			if len(wantFiles) == 0 {
				wantFiles = []string{"none"}
			}
			if !slices.Equal(files, wantFiles) {
				t.Errorf("files that the client reads: got %q, want %q", files, wantFiles)
			}
			if got := trust.consulted(test.profile); !slices.Equal(got, test.consulted) {
				t.Errorf("consulted: got %q, want %q", got, test.consulted)
			}
		})
	}
}

// Spec: HST-028, SEC-026
func TestNewTrust_Variable(t *testing.T) {
	project, root := newProject(t)
	runtime := newRuntime(t)
	value := "# keys of the job\n" + exampleLine(t, "web1.example.com", 1) + " web1\n" + markerRevoked + " " + exampleLine(t, "*", 2)
	trust, err := NewTrust(project, value, systemFiles(t), runtime)
	if err != nil {
		t.Fatalf("NewTrust: got the error %v, want none", err)
	}

	// The value lies in the runtime directory, in a private file, exactly
	// as it was given.
	file := filepath.Join(runtime.Path(), "known_hosts")
	if trust.variable != file {
		t.Errorf("file of the variable: got %s, want %s", trust.variable, file)
	}
	content, err := os.ReadFile(file) //nolint:gosec // The file lies in a temporary directory of the test.
	if err != nil || string(content) != value {
		t.Errorf("file of the variable: got %q and the error %v, want the value of the variable", content, err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode of the file of the variable: got %v and the error %v, want 0600", info.Mode().Perm(), err)
	}
	// Nothing is written into the project.
	if found, err := os.ReadDir(root); err != nil || len(found) != 0 {
		t.Errorf("project root: got %d entries and the error %v, want none", len(found), err)
	}
	if got := trust.source(file); got != sourceVariable {
		t.Errorf("source of the file of the variable: got %q, want %q", got, sourceVariable)
	}
	if got := trust.source(project.File()); got != sourceProject {
		t.Errorf("source of the project file: got %q, want %q", got, sourceProject)
	}
	if got := trust.source("/home/operator/.ssh/known_hosts"); got != `the file "/home/operator/.ssh/known_hosts"` {
		t.Errorf("source of a file of the operator: got %q, want the file by its path", got)
	}

	t.Run("not_set", func(t *testing.T) {
		runtime := newRuntime(t)
		trust, err := NewTrust(nil, "", systemFiles(t), runtime)
		if err != nil {
			t.Fatalf("NewTrust: got the error %v, want none", err)
		}
		if trust.variable != "" || runtime.has("known_hosts") || len(trust.files()) != 0 {
			t.Errorf("trust without the variable: got the file %q, want none", trust.variable)
		}
	})

	t.Run("no_runtime_directory", func(t *testing.T) {
		if trust, err := NewTrust(nil, "", systemFiles(t), nil); err == nil || trust != nil {
			t.Errorf("NewTrust without a runtime directory: got %v and the error %v, want an error", trust, err)
		}
	})

	t.Run("system_file_without_an_absolute_path", func(t *testing.T) {
		if trust, err := NewTrust(nil, "", []string{"ssh_known_hosts"}, newRuntime(t)); err == nil || trust != nil {
			t.Errorf("NewTrust with a relative system-wide file: got %v and the error %v, want an error", trust, err)
		}
	})

	t.Run("no_system_file", func(t *testing.T) {
		trust, err := NewTrust(nil, "", nil, newRuntime(t))
		if err != nil {
			t.Fatalf("NewTrust: got the error %v, want none", err)
		}
		// Without a system-wide file the client of the operator profile is
		// given no global known hosts file.
		want := []string{"-o", "GlobalKnownHostsFile=none"}
		if got := commandLine(trust.options(ProfileOperator, nil)); !slices.Equal(got, want) {
			t.Errorf("arguments: got %q, want %q", got, want)
		}
	})

	t.Run("invalid_line_stops_before_anything_is_written", func(t *testing.T) {
		project, root := newProject(t)
		runtime := newRuntime(t)
		secret := "this-is-no-key"
		value := exampleLine(t, "web1.example.com", 1) + "\nweb2.example.com ssh-ed25519 " + secret + "\n"
		trust, err := NewTrust(project, value, systemFiles(t), runtime)
		if trust != nil {
			t.Errorf("NewTrust: got trust sources, want none")
		}
		e := structured(t, err)
		if e.Code != exit.UsageInvalidEnvironmentVariable || e.Class != exit.Usage {
			t.Errorf("error: got the code %s and the class %d, want %s and %d", e.Code, e.Class, exit.UsageInvalidEnvironmentVariable, exit.Usage)
		}
		if !strings.Contains(e.Message, "STARSHIFT_KNOWN_HOSTS") || !strings.Contains(e.Message, "line 2") {
			t.Errorf("message: got %q, want the variable and line 2", e.Message)
		}
		if all := e.Message + e.Cause + e.Observed + e.Next[0].Action; strings.Contains(all, secret) || strings.Contains(all, "web2.example.com") {
			t.Errorf("error: got %q, want no part of the line repeated", all)
		}
		if strings.Contains(e.Next[0].Action, "keyscan") {
			t.Errorf("next action: got %q, want no advice to read keys over the network", e.Next[0].Action)
		}
		if runtime.has("known_hosts") {
			t.Errorf("runtime directory: got a file for the variable, want none")
		}
		if found, err := os.ReadDir(root); err != nil || len(found) != 0 {
			t.Errorf("project root: got %d entries and the error %v, want none", len(found), err)
		}
	})
}

// Spec: HST-028
func TestValidateKnownHosts(t *testing.T) {
	key := exampleKey(t, 1)
	good := recordLine("web1.example.com", key, "")
	tests := []struct {
		name string
		text string
		// line is the number of the line that is reported, 0 for a valid
		// value.
		line int
	}{
		{name: "one_line", text: good},
		{name: "one_line_with_line_break", text: good + "\n"},
		{name: "several_lines_comments_and_empty_lines", text: "# keys\n\n" + good + "\n   \n" + recordLine("[203.0.113.10]:2222", exampleRSAKey(t, 2), "web2") + "\n"},
		{name: "carriage_returns", text: good + "\r\n" + good + "\r\n"},
		{name: "markers", text: markerAuthority + " " + recordLine("*.example.com", key, "") + "\n" + markerRevoked + " " + recordLine("*", key, "")},
		{name: "hashed_name_and_patterns", text: recordLine(hashed("web1.example.com"), key, "") + "\n" + recordLine("*.example.com,!old.example.com", key, "")},
		{name: "tabs_between_the_fields", text: "web1.example.com\tssh-ed25519\t" + key.Encoded() + "\tcomment"},
		{name: "second_line_is_text", text: good + "\nnot a known hosts line\n", line: 2},
		{name: "first_line_without_a_key", text: "web1.example.com ssh-ed25519\n" + good, line: 1},
		{name: "line_without_names", text: good + "\n\n" + "ssh-ed25519 " + key.Encoded(), line: 3},
		{name: "key_that_is_not_base64", text: "web1.example.com ssh-ed25519 AAAA!", line: 1},
		{name: "key_cut_short", text: "web1.example.com ssh-ed25519 " + key.Encoded()[:24], line: 1},
		{name: "key_of_another_type", text: "web1.example.com ssh-rsa " + key.Encoded(), line: 1},
		{name: "unknown_marker", text: "@trusted " + good, line: 1},
		{name: "marker_only", text: markerRevoked, line: 1},
		{name: "hashed_name_that_is_broken", text: "|1|salt " + "ssh-ed25519 " + key.Encoded(), line: 1},
		{name: "empty_name_in_the_list", text: "web1.example.com,, ssh-ed25519 " + key.Encoded(), line: 1},
		{name: "private_key", text: "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXk\n", line: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateKnownHosts(test.text)
			if test.line == 0 {
				if err != nil {
					t.Errorf("ValidateKnownHosts: got the error %v, want none", err)
				}
				return
			}
			e := structured(t, err)
			if e.Code != exit.UsageInvalidEnvironmentVariable || e.Class != exit.Usage || !strings.Contains(e.Message, "line "+strconv.Itoa(test.line)+" ") {
				t.Errorf("error: got %+v, want a usage error that names line %d", e, test.line)
			}
		})
	}
}

// Spec: HST-023, CFG-004
func TestNewTrust_ProjectFile(t *testing.T) {
	t.Run("project_without_a_folder", func(t *testing.T) {
		project, root := newProject(t)
		trust, err := NewTrust(project, "", systemFiles(t), newRuntime(t))
		if err != nil {
			t.Fatalf("NewTrust: got the error %v, want none", err)
		}
		// The client is given the path of the file, which a later change
		// creates. Nothing is created here.
		if got := trust.files(); !slices.Equal(got, []string{filepath.Join(root, ".starshift", "known_hosts")}) {
			t.Errorf("files: got %q, want the project file", got)
		}
		if found, err := os.ReadDir(root); err != nil || len(found) != 0 {
			t.Errorf("project root: got %d entries and the error %v, want none", len(found), err)
		}
	})

	t.Run("file_that_leads_outside_the_project", func(t *testing.T) {
		project, root := newProject(t)
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "known_hosts"), []byte(exampleLine(t, "web1.example.com", 1)+"\n"), 0o600); err != nil {
			t.Fatalf("writing a file outside the project: %v", err)
		}
		if err := os.Symlink(outside, filepath.Join(root, ".starshift")); err != nil {
			t.Fatalf("creating the link: %v", err)
		}
		trust, err := NewTrust(project, "", systemFiles(t), newRuntime(t))
		if e := structured(t, err); e.Code != exit.TrustFile || e.Class != exit.Refused || trust != nil {
			t.Errorf("NewTrust: got %v and the error %+v, want no trust sources and the code %s", trust, e, exit.TrustFile)
		}
	})

	t.Run("file_that_is_a_folder", func(t *testing.T) {
		project, root := newProject(t)
		if err := os.MkdirAll(filepath.Join(root, ".starshift", "known_hosts"), 0o750); err != nil {
			t.Fatalf("creating the folder: %v", err)
		}
		trust, err := NewTrust(project, "", systemFiles(t), newRuntime(t))
		if e := structured(t, err); e.Code != exit.TrustFile || trust != nil {
			t.Errorf("NewTrust: got %v and the error %+v, want no trust sources and the code %s", trust, e, exit.TrustFile)
		}
	})
}

// Spec: HST-026
func TestTrust_Recorded(t *testing.T) {
	project, root := newProject(t)
	first, second, third, fourth := exampleKey(t, 1), exampleRSAKey(t, 2), exampleKey(t, 3), exampleKey(t, 4)
	writeProjectFile(t, root, strings.Join([]string{
		"# keys",
		recordLine("[203.0.113.10]:2222", first, "web1"),
		recordLine("[203.0.113.10]:2200", third, "another port"),
		recordLine("[203.0.113.10]:2222", second, "web1"),
		markerRevoked + " " + recordLine("*", fourth, ""),
		markerAuthority + " " + recordLine("[203.0.113.10]:2222", fourth, ""),
		"[203.0.113.10]:2222 ssh-ed25519 broken",
	}, "\n")+"\n")
	// A file of the operator, with the name in hashed form.
	operator := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(operator, []byte(recordLine(hashed("[203.0.113.10]:2222"), third, "")+"\n"), 0o600); err != nil {
		t.Fatalf("writing the file of the operator: %v", err)
	}
	variable := recordLine("*.example.com", first, "") + "\n" + recordLine("[203.0.113.*]:2222", fourth, "") + "\n"
	trust, err := NewTrust(project, variable, systemFiles(t), newRuntime(t))
	if err != nil {
		t.Fatalf("NewTrust: got the error %v, want none", err)
	}

	missing := filepath.Join(t.TempDir(), "missing")
	got := trust.recorded("[203.0.113.10]:2222", []string{operator, missing, project.File(), "relative"})
	want := []RecordedKey{
		{Type: "ssh-ed25519", Fingerprint: first.Fingerprint(), Source: sourceProject, Line: 2},
		{Type: "ssh-rsa", Fingerprint: second.Fingerprint(), Source: sourceProject, Line: 4},
		{Type: "ssh-ed25519", Fingerprint: fourth.Fingerprint(), Source: sourceVariable, Line: 2},
		{Type: "ssh-ed25519", Fingerprint: third.Fingerprint(), Source: "the file " + strconv.Quote(operator), Line: 1},
	}
	if !slices.Equal(got, want) {
		t.Errorf("recorded: got\n%+v\nwant\n%+v", got, want)
	}
	if got := trust.recorded("web9.example.org", nil); len(got) != 0 {
		t.Errorf("recorded for a host without a key: got %+v, want none", got)
	}

	if got, ok := trust.lineKey(project.File(), 4); !ok || got != want[1] {
		t.Errorf("lineKey of line 4: got %+v and %t, want %+v", got, ok, want[1])
	}
	for _, number := range []int{0, 1, 7, 8, 99} {
		if got, ok := trust.lineKey(project.File(), number); ok {
			t.Errorf("lineKey of line %d: got %+v, want no key", number, got)
		}
	}
	if _, ok := trust.lineKey(missing, 1); ok {
		t.Errorf("lineKey of a file that does not exist: got a key, want none")
	}
}

// Spec: HST-023, HST-029, HST-031
func TestTrust_RecordedOfTheSources(t *testing.T) {
	project, root := newProject(t)
	first, second, third := exampleKey(t, 1), exampleRSAKey(t, 2), exampleKey(t, 3)
	writeProjectFile(t, root, recordLine("web1.example.com", first, "web1")+"\n")
	// The home directory of the account is a folder of the test. Its
	// second known hosts file does not exist.
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatalf("creating the folder of the operator: %v", err)
	}
	file := filepath.Join(home, ".ssh", "known_hosts")
	if err := os.WriteFile(file, []byte(recordLine("web1.example.com,203.0.113.10", third, "")+"\n"), 0o600); err != nil {
		t.Fatalf("writing the file of the operator: %v", err)
	}
	trust, err := NewTrust(project, recordLine("web1.example.com", second, "")+"\n", systemFiles(t), newRuntime(t))
	if err != nil {
		t.Fatalf("NewTrust: got the error %v, want none", err)
	}

	// The files of the operator are given as the effective configuration
	// of the client names them. The files of the system are left out here,
	// so that the test reads no file of the machine.
	ofOperator := []string{file, filepath.Join(home, ".ssh", "known_hosts2")}
	tests := []struct {
		name  string
		files []string
		want  []RecordedKey
	}{
		{
			name:  "operator_profile",
			files: ofOperator,
			want: []RecordedKey{
				{Type: "ssh-ed25519", Fingerprint: first.Fingerprint(), Source: sourceProject, Line: 1},
				{Type: "ssh-rsa", Fingerprint: second.Fingerprint(), Source: sourceVariable, Line: 1},
				{Type: "ssh-ed25519", Fingerprint: third.Fingerprint(), Source: "the file " + strconv.Quote(file), Line: 1},
			},
		},
		{
			name: "isolated_profile",
			want: []RecordedKey{
				{Type: "ssh-ed25519", Fingerprint: first.Fingerprint(), Source: sourceProject, Line: 1},
				{Type: "ssh-rsa", Fingerprint: second.Fingerprint(), Source: sourceVariable, Line: 1},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			found, err := trust.held("WEB1.example.com", test.files)
			got := found.keys
			if err != nil || !slices.Equal(got, test.want) || len(found.authorities)+len(found.revoked)+len(found.problems) != 0 {
				t.Fatalf("held: got\n%+v\nand the error %v, want the keys\n%+v\nand nothing else", found, err, test.want)
			}
			// The keys of a message are the same keys.
			if listed := trust.recorded("WEB1.example.com", test.files); !slices.Equal(listed, test.want) {
				t.Errorf("recorded: got\n%+v\nwant\n%+v", listed, test.want)
			}
			for i, key := range got {
				if inProject := key.InProjectFile(); inProject != (i == 0) {
					t.Errorf("InProjectFile of %+v: got %t, want it true for the key of the project file only", key, inProject)
				}
			}
			if !got[0].Holds(first) || got[0].Holds(third) || got[0].Holds(second) || got[0].Holds(HostKey{}) {
				t.Errorf("Holds of %+v: want it true for the recorded key and for no other", got[0])
			}
		})
	}
	if found, err := trust.held("203.0.113.10", ofOperator); err != nil || len(found.keys) != 1 || found.keys[0].Fingerprint != third.Fingerprint() {
		t.Errorf("held for the address: got %+v and the error %v, want the one key of the file of the operator", found, err)
	}
}
