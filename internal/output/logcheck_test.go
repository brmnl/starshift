package output

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The directory of the local log files is looked at as a command that
// writes a log file would find it, and nothing is created or changed.
//
// Spec: OPR-024, CLI-034
func TestLogEnvironment_InspectDirectory(t *testing.T) {
	tests := []struct {
		name string
		// prepare creates what the test needs below the folder and
		// returns the environment.
		prepare     func(t *testing.T, folder string) LogEnvironment
		wantPath    string
		wantExists  bool
		wantProblem string
	}{
		{
			name: "state_directory_with_private_folders",
			prepare: func(t *testing.T, folder string) LogEnvironment {
				t.Helper()
				makeDirectory(t, filepath.Join(folder, "state", "starshift", "logs"), 0o700)
				return LogEnvironment{StateHome: filepath.Join(folder, "state")}
			},
			wantPath:   "state/starshift/logs",
			wantExists: true,
		},
		{
			name: "home_directory_without_the_folders",
			prepare: func(_ *testing.T, folder string) LogEnvironment {
				return LogEnvironment{Home: folder}
			},
			wantPath: ".local/state/starshift/logs",
		},
		{
			name: "state_directory_without_the_folder_of_log_files",
			prepare: func(t *testing.T, folder string) LogEnvironment {
				t.Helper()
				makeDirectory(t, filepath.Join(folder, "state", "starshift"), 0o700)
				return LogEnvironment{StateHome: filepath.Join(folder, "state")}
			},
			wantPath: "state/starshift/logs",
		},
		{
			name: "named_directory",
			prepare: func(t *testing.T, folder string) LogEnvironment {
				t.Helper()
				makeDirectory(t, filepath.Join(folder, "logs"), 0o700)
				return LogEnvironment{Dir: filepath.Join(folder, "logs"), StateHome: filepath.Join(folder, "state")}
			},
			wantPath:   "logs",
			wantExists: true,
		},
		{
			name: "folder_of_starshift_with_access_for_the_group",
			prepare: func(t *testing.T, folder string) LogEnvironment {
				t.Helper()
				makeDirectory(t, filepath.Join(folder, "state", "starshift", "logs"), 0o700)
				makeDirectory(t, filepath.Join(folder, "state", "starshift"), 0o750)
				return LogEnvironment{StateHome: filepath.Join(folder, "state")}
			},
			wantPath:    "state/starshift/logs",
			wantProblem: "state/starshift has the mode 0750, which grants access to the group or to others; it must have the mode 0700",
		},
		{
			name: "folder_of_log_files_with_access_for_others",
			prepare: func(t *testing.T, folder string) LogEnvironment {
				t.Helper()
				makeDirectory(t, filepath.Join(folder, "logs"), 0o705)
				return LogEnvironment{Dir: filepath.Join(folder, "logs")}
			},
			wantPath:    "logs",
			wantProblem: "logs has the mode 0705, which grants access to the group or to others; it must have the mode 0700",
		},
		{
			name: "folder_of_starshift_that_is_a_file",
			prepare: func(t *testing.T, folder string) LogEnvironment {
				t.Helper()
				makeDirectory(t, filepath.Join(folder, "state"), 0o700)
				if err := os.WriteFile(filepath.Join(folder, "state", "starshift"), nil, 0o600); err != nil {
					t.Fatalf("write the file: got error %v, want none", err)
				}
				return LogEnvironment{StateHome: filepath.Join(folder, "state")}
			},
			wantPath:    "state/starshift/logs",
			wantProblem: "state/starshift is not a directory",
		},
		{
			name: "folder_of_log_files_that_is_a_link",
			prepare: func(t *testing.T, folder string) LogEnvironment {
				t.Helper()
				makeDirectory(t, filepath.Join(folder, "state", "starshift"), 0o700)
				makeDirectory(t, filepath.Join(folder, "elsewhere"), 0o700)
				if err := os.Symlink(filepath.Join(folder, "elsewhere"), filepath.Join(folder, "state", "starshift", "logs")); err != nil {
					t.Fatalf("create the link: got error %v, want none", err)
				}
				return LogEnvironment{StateHome: filepath.Join(folder, "state")}
			},
			wantPath:    "state/starshift/logs",
			wantProblem: "state/starshift/logs is not a directory",
		},
		{
			name: "no_variable_names_a_directory",
			prepare: func(_ *testing.T, _ string) LogEnvironment {
				return LogEnvironment{Dir: "logs", StateHome: "state", Home: ""}
			},
			wantProblem: "no variable names a directory: STARSHIFT_LOG_DIR, XDG_STATE_HOME and HOME hold no absolute path",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			folder := t.TempDir()
			env := tt.prepare(t, folder)
			before := treeOf(t, folder)
			got := env.InspectDirectory()

			wantPath := ""
			if tt.wantPath != "" {
				wantPath = filepath.Join(folder, filepath.FromSlash(tt.wantPath))
			}
			if got.Path != wantPath || got.Exists != tt.wantExists {
				t.Errorf("directory: got %q, existing %t, want %q, existing %t", got.Path, got.Exists, wantPath, tt.wantExists)
			}
			if (tt.wantProblem == "") != (got.Problem == "") || !strings.HasSuffix(got.Problem, tt.wantProblem) {
				t.Errorf("problem: got %q, want one that ends with %q", got.Problem, tt.wantProblem)
			}
			if after := treeOf(t, folder); after != before {
				t.Errorf("files after the look:\n got %s\nwant them unchanged, %s", after, before)
			}
		})
	}
}

// A directory that the user cannot write to takes no log file, whether
// it is the directory of the log files or the one that would hold a
// folder that is missing.
//
// Spec: OPR-024
func TestLogEnvironment_InspectDirectory_NotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser can write to every directory")
	}
	t.Run("directory_of_the_log_files", func(t *testing.T) {
		folder := t.TempDir()
		makeDirectory(t, filepath.Join(folder, "logs"), 0o500)
		got := LogEnvironment{Dir: filepath.Join(folder, "logs")}.InspectDirectory()
		if !got.Exists || !strings.Contains(got.Problem, "logs cannot be written to: permission denied") {
			t.Errorf("state: got %+v, want the directory with the problem that it cannot be written to", got)
		}
	})
	t.Run("directory_that_would_hold_the_folder", func(t *testing.T) {
		folder := t.TempDir()
		makeDirectory(t, filepath.Join(folder, "state"), 0o500)
		got := LogEnvironment{StateHome: filepath.Join(folder, "state")}.InspectDirectory()
		if got.Exists || !strings.Contains(got.Problem, "starshift does not exist and cannot be created: the directory "+filepath.Join(folder, "state")+" cannot be written to: permission denied") {
			t.Errorf("state: got %+v, want the problem that the folder cannot be created", got)
		}
	})
	t.Run("base_that_does_not_exist_below_such_a_directory", func(t *testing.T) {
		folder := t.TempDir()
		makeDirectory(t, filepath.Join(folder, "home"), 0o500)
		got := LogEnvironment{Home: filepath.Join(folder, "home")}.InspectDirectory()
		if got.Exists || !strings.Contains(got.Problem, "the directory "+filepath.Join(folder, "home")+" cannot be written to: permission denied") {
			t.Errorf("state: got %+v, want the problem that the base cannot be created", got)
		}
	})
}

// treeOf returns the names and the modes of everything below a folder,
// in the order of a walk.
func treeOf(t *testing.T, folder string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(folder, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		b.WriteString(path + " " + info.Mode().String() + "\n")
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: got error %v, want none", folder, err)
	}
	return b.String()
}
