package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// minimal is the minimal configuration of CFG-015: version, project, one
// server and one service that sets no key.
const minimal = "version: 1\nproject: myapp\nservers:\n  web-1:\n    host: 192.0.2.10\nservices:\n  web: {}\n"

// write creates a file below dir, with its parent directories, and returns
// its path.
func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("create the directory of %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// wantSourceError returns err as the error for a configuration file that
// cannot be found or read, for which a command ends with the exit class
// 3.
func wantSourceError(t *testing.T, err error) *SourceError {
	t.Helper()
	var source *SourceError
	if !errors.As(err, &source) {
		t.Fatalf("error: got %v (%T), want a *SourceError", err, err)
	}
	if source.Message == "" || source.Cause == "" || source.Observed == "" || source.Next == "" {
		t.Errorf("error: got %+v, want a message, a cause, an observation and a next action", source)
	}
	if source.Error() != source.Message {
		t.Errorf("Error(): got %q, want the message %q", source.Error(), source.Message)
	}
	return source
}

// Spec: CFG-001
func TestLocate_Candidate(t *testing.T) {
	tests := []struct {
		name     string
		template bool
	}{
		{name: "starshift.yaml"},
		{name: "starshift.yml"},
		{name: "starshift.yaml.tmpl", template: true},
		{name: "starshift.yml.tmpl", template: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, tt.name, minimal)
			// Files that are no candidates are not considered.
			write(t, dir, "starshift.production.yaml", minimal)
			write(t, dir, "compose.yaml", "services: {}\n")
			got, err := Locate(dir, "")
			if err != nil {
				t.Fatalf("Locate: got error %v, want none", err)
			}
			want := Source{Name: tt.name, Path: filepath.Join(dir, tt.name), Root: dir, Template: tt.template}
			if got != want {
				t.Errorf("Locate:\n got %+v\nwant %+v", got, want)
			}
		})
	}
}

// Spec: CFG-001
func TestLocate_NoCandidate(t *testing.T) {
	tests := []struct {
		name string
		// files are created below a temporary directory; the command runs
		// in its folder "project/app".
		files []string
		// hint is the file of a parent directory that the error names.
		hint string
	}{
		{name: "empty_directory"},
		{name: "file_in_the_parent_directory", files: []string{"project/starshift.yaml"}, hint: "project/starshift.yaml"},
		{name: "template_file_two_levels_up", files: []string{"starshift.yml.tmpl"}, hint: "starshift.yml.tmpl"},
		{
			name:  "nearest_parent_directory_is_named",
			files: []string{"starshift.yaml", "project/starshift.yml"}, hint: "project/starshift.yml",
		},
		{name: "file_in_a_subdirectory", files: []string{"project/app/deploy/starshift.yaml"}},
		{name: "file_with_another_name", files: []string{"project/app/starshift.json", "project/app/config.yaml"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, "project", "app")
			if err := os.MkdirAll(dir, 0o750); err != nil {
				t.Fatalf("create the directory: %v", err)
			}
			for _, file := range tt.files {
				write(t, base, file, minimal)
			}
			_, err := Locate(dir, "")
			source := wantSourceError(t, err)
			if !strings.Contains(source.Message, dir) {
				t.Errorf("message: got %q, want it to name the directory %s", source.Message, dir)
			}
			for _, candidate := range []string{"starshift.yaml", "starshift.yml", "starshift.yaml.tmpl", "starshift.yml.tmpl"} {
				if !strings.Contains(source.Cause, candidate) {
					t.Errorf("cause: got %q, want it to name %s", source.Cause, candidate)
				}
			}
			if tt.hint == "" {
				return
			}
			if hint := filepath.Join(base, tt.hint); !strings.Contains(source.Observed, hint) {
				t.Errorf("observation: got %q, want it to name %s as a hint", source.Observed, hint)
			}
			// The file of a parent directory is not used.
			cfg, err := Load(t.Context(), Options{Dir: dir})
			if cfg != nil {
				t.Errorf("Load: got a configuration, want none")
			}
			if loaded := wantSourceError(t, err); loaded.Message != source.Message {
				t.Errorf("Load: got the message %q, want that of Locate, %q", loaded.Message, source.Message)
			}
		})
	}
}

// Spec: CFG-002
func TestLocate_ExplicitPath(t *testing.T) {
	dir := t.TempDir()
	elsewhere := t.TempDir()
	write(t, dir, "starshift.yaml", minimal)
	write(t, dir, "starshift.yml", minimal)
	write(t, dir, "deploy/staging.yaml", minimal)
	write(t, dir, "deploy/staging.yaml.tmpl", minimal)
	write(t, dir, "deploy/configuration.txt", minimal)
	outside := write(t, elsewhere, "app.yaml", minimal)
	relative, err := filepath.Rel(dir, outside)
	if err != nil {
		t.Fatalf("relative path of %s: %v", outside, err)
	}
	deploy := filepath.Join(dir, "deploy")
	tests := []struct {
		name     string
		explicit string
		want     Source
	}{
		{
			name:     "relative_path_is_resolved_against_the_working_directory",
			explicit: "deploy/staging.yaml",
			want:     Source{Name: "deploy/staging.yaml", Path: filepath.Join(deploy, "staging.yaml"), Root: deploy},
		},
		{
			name:     "relative_path_is_shown_in_its_shortest_form",
			explicit: "./deploy/../deploy/staging.yaml",
			want:     Source{Name: "deploy/staging.yaml", Path: filepath.Join(deploy, "staging.yaml"), Root: deploy},
		},
		{
			name:     "absolute_path_below_the_working_directory",
			explicit: filepath.Join(deploy, "staging.yaml"),
			want:     Source{Name: "deploy/staging.yaml", Path: filepath.Join(deploy, "staging.yaml"), Root: deploy},
		},
		{
			name:     "absolute_path_outside_the_working_directory",
			explicit: outside,
			want:     Source{Name: relative, Path: outside, Root: elsewhere},
		},
		{
			name:     "name_that_ends_in_tmpl_is_a_template_file",
			explicit: "deploy/staging.yaml.tmpl",
			want:     Source{Name: "deploy/staging.yaml.tmpl", Path: filepath.Join(deploy, "staging.yaml.tmpl"), Root: deploy, Template: true},
		},
		{
			name:     "any_other_name_is_a_plain_file",
			explicit: "deploy/configuration.txt",
			want:     Source{Name: "deploy/configuration.txt", Path: filepath.Join(deploy, "configuration.txt"), Root: deploy},
		},
		{
			name:     "no_candidate_is_considered",
			explicit: "starshift.yml",
			want:     Source{Name: "starshift.yml", Path: filepath.Join(dir, "starshift.yml"), Root: dir},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Locate(dir, tt.explicit)
			if err != nil {
				t.Fatalf("Locate: got error %v, want none", err)
			}
			if got != tt.want {
				t.Errorf("Locate:\n got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// Spec: CFG-002
func TestLoad_ExplicitPathThatCannotBeUsed(t *testing.T) {
	dir := t.TempDir()
	elsewhere := t.TempDir()
	write(t, dir, "starshift.yaml", minimal)
	write(t, dir, "deploy/staging.yaml", minimal)
	unreadable := write(t, dir, "unreadable.yaml", minimal)
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatalf("change the mode of %s: %v", unreadable, err)
	}
	if err := os.Symlink(write(t, elsewhere, "shared.yaml", minimal), filepath.Join(dir, "linked.yaml")); err != nil {
		t.Fatalf("create a symbolic link: %v", err)
	}
	tests := []struct {
		name     string
		explicit string
		// skip is true when the case cannot be set up.
		skip bool
	}{
		{name: "path_that_does_not_exist", explicit: "missing.yaml"},
		{name: "path_below_a_directory_that_does_not_exist", explicit: "nowhere/missing.yaml"},
		{name: "directory", explicit: "deploy"},
		{name: "working_directory", explicit: "."},
		{name: "file_that_cannot_be_read", explicit: "unreadable.yaml", skip: os.Geteuid() == 0},
		{name: "symbolic_link_that_leaves_the_project_root", explicit: "linked.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.skip {
				t.Skip("the case needs a user whom file modes restrict")
			}
			cfg, err := Load(t.Context(), Options{Dir: dir, Path: tt.explicit})
			if cfg != nil {
				t.Errorf("Load: got a configuration, want none")
			}
			source := wantSourceError(t, err)
			if !strings.Contains(source.Message, tt.explicit) {
				t.Errorf("message: got %q, want it to name the path %s", source.Message, tt.explicit)
			}
		})
	}
}

// Spec: CFG-003
func TestLocate_Ambiguous(t *testing.T) {
	all := []string{"starshift.yaml", "starshift.yml", "starshift.yaml.tmpl", "starshift.yml.tmpl"}
	tests := []struct {
		name    string
		present []string
	}{
		{name: "plain_file_and_template_file", present: []string{"starshift.yaml", "starshift.yaml.tmpl"}},
		{name: "both_plain_files", present: []string{"starshift.yaml", "starshift.yml"}},
		{name: "both_template_files", present: []string{"starshift.yaml.tmpl", "starshift.yml.tmpl"}},
		{name: "plain_file_and_the_other_template_file", present: []string{"starshift.yml", "starshift.yaml.tmpl"}},
		{name: "all_four", present: all},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range tt.present {
				write(t, dir, name, minimal)
			}
			cfg, err := Load(t.Context(), Options{Dir: dir})
			if cfg != nil {
				t.Errorf("Load: got a configuration, want none")
			}
			source := wantSourceError(t, err)
			for _, name := range all {
				want := false
				for _, present := range tt.present {
					want = want || present == name
				}
				// A name is followed by a comma, by " and" or by the end of
				// the message; this tells starshift.yaml from
				// starshift.yaml.tmpl.
				got := false
				for _, end := range []string{name + ",", name + " and"} {
					got = got || strings.Contains(source.Message, " "+end)
				}
				got = got || strings.HasSuffix(source.Message, " "+name)
				if got != want {
					t.Errorf("message %q names %s: got %t, want %t", source.Message, name, got, want)
				}
			}
		})
	}
}

// Spec: CFG-003
func TestLoad_ExplicitPathAmongSeveralCandidates(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "starshift.yaml", "version: 1\nproject: from-yaml\n")
	write(t, dir, "starshift.yml", "version: 1\nproject: from-yml\n")
	cfg, err := Load(t.Context(), Options{Dir: dir, Path: "starshift.yml", ToolVersion: "1.4.0"})
	if err != nil {
		t.Fatalf("Load: got error %v, want none", err)
	}
	if cfg.Project != "from-yml" || cfg.Source.Name != "starshift.yml" {
		t.Errorf("Load: got project %q from %s, want from-yml from starshift.yml", cfg.Project, cfg.Source.Name)
	}
}

// Spec: CFG-004
func TestLoad_ProjectRootAndFolder(t *testing.T) {
	t.Run("root_is_the_directory_of_the_file", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "deploy/staging.yaml", minimal)
		cfg, err := Load(t.Context(), Options{Dir: dir, Path: "deploy/staging.yaml", ToolVersion: "1.4.0"})
		if err != nil {
			t.Fatalf("Load: got error %v, want none", err)
		}
		if want := filepath.Join(dir, "deploy"); cfg.Source.Root != want {
			t.Errorf("project root: got %s, want %s", cfg.Source.Root, want)
		}
	})
	t.Run("project_without_the_folder", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "starshift.yaml", minimal)
		cfg, err := Load(t.Context(), Options{Dir: dir, ToolVersion: "1.4.0"})
		if err != nil {
			t.Fatalf("Load: got error %v, want none", err)
		}
		if len(cfg.Warnings) != 0 {
			t.Errorf("warnings: got %v, want none", cfg.Warnings)
		}
	})
	t.Run("file_in_the_folder_is_no_candidate", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, ".starshift/starshift.yaml", minimal)
		_, err := Load(t.Context(), Options{Dir: dir, ToolVersion: "1.4.0"})
		source := wantSourceError(t, err)
		if !strings.Contains(source.Message, "no configuration file was found") {
			t.Errorf("message: got %q, want it to say that no configuration file was found", source.Message)
		}
	})
	t.Run("files_in_the_folder_are_not_loaded_as_configuration", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "starshift.yaml", minimal)
		write(t, dir, ".starshift/starshift.yaml", "version: 2\nproject: Other\n")
		write(t, dir, ".starshift/starshift.yml", "not: [valid\n")
		write(t, dir, ".starshift/hooks/migrate.sh", "#!/bin/sh\nexit 1\n")
		cfg, err := Load(t.Context(), Options{Dir: dir, ToolVersion: "1.4.0"})
		if err != nil {
			t.Fatalf("Load: got error %v, want none", err)
		}
		if cfg.Project != "myapp" || len(cfg.Warnings) != 0 {
			t.Errorf("Load: got project %q and warnings %v, want myapp and none", cfg.Project, cfg.Warnings)
		}
	})
}
