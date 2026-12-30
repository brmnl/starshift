package transport

import (
	"path/filepath"
	"strings"
	"testing"
)

// Spec: HST-011, SEC-026
func TestRuntimeDir_Files(t *testing.T) {
	directory := newRuntimeDir(t, environment(t, nil))

	// A file of a client process: private, and extended by every writer.
	file, err := directory.createFile("c1.log")
	if err != nil {
		t.Fatalf("createFile: got the error %v, want none", err)
	}
	path := filepath.Join(directory.Path(), "c1.log")
	if got := mode(t, path); got != 0o600 {
		t.Errorf("mode of the file: got %04o, want 0600", got)
	}
	if _, err := file.WriteString("first\n"); err != nil {
		t.Fatalf("writing: %v", err)
	}
	if other, err := directory.createFile("c1.log"); err == nil {
		t.Errorf("createFile for a name that exists: got a file (closed with %v), want an error", other.Close())
	}
	if !directory.has("c1.log") || directory.has("c2.log") {
		t.Errorf("has: got %t for the file and %t for a name without one, want true and false", directory.has("c1.log"), directory.has("c2.log"))
	}

	if got, err := directory.readFile("c1.log", 1024); err != nil || string(got) != "first\n" {
		t.Errorf("readFile: got %q and the error %v, want the content", got, err)
	}
	if got, err := directory.readFile("c1.log", 3); err != nil || string(got) != "fir" {
		t.Errorf("readFile with a limit of 3 bytes: got %q and the error %v, want \"fir\"", got, err)
	}
	if got, err := directory.readFile("c2.log", 1024); err != nil || got != nil {
		t.Errorf("readFile for a name without a file: got %q and the error %v, want no content and no error", got, err)
	}
	if _, err := directory.readFile("../outside", 1024); err == nil {
		t.Errorf("readFile outside the runtime directory: got no error, want one")
	}

	// A file below the limit is kept. A file beyond it is emptied, and a
	// process that appends continues at the new end.
	if err := directory.trimFile("c1.log", 1024); err != nil || content(t, path) != "first\n" {
		t.Errorf("trimFile below the limit: got the error %v and the content %q, want the file unchanged", err, content(t, path))
	}
	if _, err := file.WriteString(strings.Repeat("x", 2048)); err != nil {
		t.Fatalf("writing: %v", err)
	}
	if err := directory.trimFile("c1.log", 1024); err != nil || content(t, path) != "" {
		t.Errorf("trimFile beyond the limit: got the error %v and %d bytes, want an empty file", err, len(content(t, path)))
	}
	if _, err := file.WriteString("second\n"); err != nil {
		t.Fatalf("writing: %v", err)
	}
	if got := content(t, path); got != "second\n" {
		t.Errorf("content after the file was emptied: got %q, want \"second\\n\"", got)
	}
	if err := directory.trimFile("c2.log", 1024); err != nil {
		t.Errorf("trimFile for a name without a file: got the error %v, want none", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("closing: %v", err)
	}

	if err := directory.removeFile("c1.log"); err != nil || exists(t, path) {
		t.Errorf("removeFile: got the error %v, want the file removed", err)
	}
	if err := directory.removeFile("c1.log"); err != nil {
		t.Errorf("removeFile for a name without a file: got the error %v, want none", err)
	}
}
