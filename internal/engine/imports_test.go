package engine

import (
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The module, the directory of this package below its root, and the
// packages that only tests may use.
const (
	modulePath   = "github.com/brmnl/starshift"
	engineDir    = "internal/engine"
	modelPackage = "internal/engine/model"
	faultPackage = "internal/engine/fault"
	// caddyPackage is the model of the program of the ingress image, which
	// scripts the processes of the model server in tests.
	caddyPackage  = "internal/ingress/caddymodel"
	moduleFile    = "go.mod"
	testSuffix    = "_test.go"
	sourceSuffix  = ".go"
	testdataDir   = "testdata"
	maxParentDirs = 8
)

// sourceFile is one Go file of the module: its path below the root of the
// module, with slashes, and the paths it imports.
type sourceFile struct {
	path    string
	imports []string
}

// dockerClient reports whether an import path belongs to a client library
// of Docker Engine: the modules of the Moby project and of Docker.
func dockerClient(importPath string) bool {
	for _, prefix := range []string{"github.com/moby/moby", "github.com/docker/"} {
		if importPath == prefix || strings.HasPrefix(importPath, strings.TrimSuffix(prefix, "/")+"/") {
			return true
		}
	}
	return false
}

// testSupport reports whether a directory of the module holds a package
// that stands for a server in tests.
func testSupport(dir string) bool {
	return dir == modelPackage || dir == faultPackage || dir == caddyPackage
}

// checkImports returns one line for every import that breaks a rule:
//
//  1. Only the package of the engine interface and the packages below it
//     that implement the interface import a client library of Docker
//     Engine. The model server and the fault-injection wrapper are no such
//     implementation.
//  2. The model server and the fault-injection wrapper are imported by
//     test files and by each other only: no product code depends on them.
func checkImports(files []sourceFile) []string {
	var problems []string
	for _, file := range files {
		dir := path.Dir(file.path)
		inEngine := dir == engineDir || strings.HasPrefix(dir, engineDir+"/")
		isTest := strings.HasSuffix(file.path, testSuffix)
		for _, imported := range file.imports {
			if dockerClient(imported) && (!inEngine || testSupport(dir)) {
				problems = append(problems, file.path+" imports "+imported+
					": only an implementation of the interface in "+engineDir+" talks to Docker Engine")
			}
			local, ok := strings.CutPrefix(imported, modulePath+"/")
			if ok && testSupport(local) && !isTest && !testSupport(dir) {
				problems = append(problems, file.path+" imports "+imported+
					": the package is test support and no product code depends on it")
			}
		}
	}
	return problems
}

// moduleRoot returns the directory that holds the file go.mod of the
// module, searched upwards from the directory of the test.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: got %v, want no error", err)
	}
	for range maxParentDirs {
		if _, err := os.Stat(filepath.Join(dir, moduleFile)); err == nil {
			return dir
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("look for %s: got %v, want no error", moduleFile, err)
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("look for %s: got none above the working directory, want one", moduleFile)
	return ""
}

// moduleFiles returns every Go file of the module with its imports. It
// leaves out hidden directories, test data and directories that are
// modules of their own.
func moduleFiles(t *testing.T, root string) []sourceFile {
	t.Helper()
	var files []sourceFile
	err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if file == root {
				return nil
			}
			if strings.HasPrefix(name, ".") || name == testdataDir {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(file, moduleFile)); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, sourceSuffix) {
			return nil
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		source := sourceFile{path: filepath.ToSlash(relative)}
		for _, spec := range parsed.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			source.imports = append(source.imports, imported)
		}
		files = append(files, source)
		return nil
	})
	if err != nil {
		t.Fatalf("read the files of the module: got %v, want no error", err)
	}
	return files
}

// The rules of the imports hold for every file of the module, test files
// and files with a build tag included.
func TestImports_Module(t *testing.T) {
	root := moduleRoot(t)
	files := moduleFiles(t, root)
	found := slices.ContainsFunc(files, func(file sourceFile) bool {
		return file.path == engineDir+"/imports_test.go"
	})
	if !found {
		t.Fatalf("files of the module: got none at %s, want this file among them", engineDir+"/imports_test.go")
	}
	for _, problem := range checkImports(files) {
		t.Errorf("imports: got %q, want no import that breaks a rule", problem)
	}
}

// The check finds each kind of import that breaks a rule and accepts the
// imports that the rules allow.
func TestImports_Rules(t *testing.T) {
	const (
		client = "github.com/moby/moby/client"
		model  = modulePath + "/" + modelPackage
		fault  = modulePath + "/" + faultPackage
	)
	tests := []struct {
		name string
		file sourceFile
		want int
	}{
		{"client_in_the_engine_package", sourceFile{"internal/engine/client.go", []string{client}}, 0},
		{"client_below_the_engine_package", sourceFile{"internal/engine/stream/stream.go", []string{client}}, 0},
		{"client_in_a_test_of_the_engine_package", sourceFile{"internal/engine/client_test.go", []string{client}}, 0},
		{"client_in_another_package", sourceFile{"internal/deploy/deploy.go", []string{client}}, 1},
		{"client_in_a_test_of_another_package", sourceFile{"internal/deploy/deploy_test.go", []string{client}}, 1},
		{"client_in_the_command", sourceFile{"cmd/starshift/main.go", []string{"github.com/docker/docker/client"}}, 1},
		{"api_types_in_another_package", sourceFile{"internal/planner/plan.go", []string{"github.com/moby/moby/api/types/container"}}, 1},
		{"client_in_the_model", sourceFile{"internal/engine/model/server.go", []string{client}}, 1},
		{"client_in_the_wrapper", sourceFile{"internal/engine/fault/engine.go", []string{client}}, 1},
		{"client_in_a_package_with_a_similar_name", sourceFile{"internal/enginex/x.go", []string{client}}, 1},
		{"module_with_a_similar_name", sourceFile{"internal/deploy/deploy.go", []string{"github.com/moby/mobyx/client"}}, 0},
		{"model_in_product_code", sourceFile{"internal/deploy/deploy.go", []string{model}}, 1},
		{"wrapper_in_product_code", sourceFile{"internal/deploy/deploy.go", []string{fault}}, 1},
		{"model_in_the_engine_package", sourceFile{"internal/engine/engine.go", []string{model}}, 1},
		{"model_in_a_test", sourceFile{"internal/deploy/deploy_test.go", []string{model, fault}}, 0},
		{"model_in_the_wrapper", sourceFile{"internal/engine/fault/scenario.go", []string{model}}, 0},
		{"wrapper_in_the_model", sourceFile{"internal/engine/model/server.go", []string{fault}}, 0},
		{"interface_in_product_code", sourceFile{"internal/deploy/deploy.go", []string{modulePath + "/" + engineDir}}, 0},
		{"standard_library", sourceFile{"internal/deploy/deploy.go", []string{"context", "os/exec"}}, 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := checkImports([]sourceFile{test.file})
			if len(got) != test.want {
				t.Errorf("checkImports(%v): got %d problems %q, want %d", test.file, len(got), got, test.want)
			}
		})
	}
}
