package output

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// accessWrite asks whether the user may create entries in a directory:
// permission to write to it and to search it.
const accessWrite = 0x2 | 0x1

// LogDirectoryState is what a look at the directory of the local log
// files finds. Nothing is created or changed for it.
type LogDirectoryState struct {
	// Path is the directory of the local log files. It is empty when no
	// variable names one.
	Path string
	// Exists states that the directory exists.
	Exists bool
	// Problem states why a log file cannot be written to the directory.
	// It is empty when one can: the directory exists as a private folder
	// that the user can write to, or it can be created.
	Problem string
}

// InspectDirectory looks at the directory of the local log files as a
// command that writes a log file would find it, without creating it: the
// base directory of the operator, and the folders of starshift below it.
// A folder that is missing can be created when the directory that would
// hold it can be written to. A folder of starshift that exists is a
// directory without access for the group or for others, and the directory
// of the log files can be written to.
func (e LogEnvironment) InspectDirectory() LogDirectoryState {
	location, ok := e.location()
	if !ok {
		return LogDirectoryState{Problem: "no variable names a directory: " + variableLogDir + ", " + variableStateHome + " and " + variableHome + " hold no absolute path"}
	}
	state := LogDirectoryState{Path: location.path()}
	path := location.base
	for _, folder := range append([]string{""}, location.folders...) {
		parent := path
		if folder != "" {
			path = filepath.Join(path, folder)
		}
		// The base is a directory of the operator and may be a link. A
		// folder of starshift is none.
		info, err := logFolderInfo(path, folder == "")
		switch {
		case errors.Is(err, fs.ErrNotExist) && folder == "":
			// The base is created with every directory that leads to it.
			state.Problem = cannotCreate(existing(path), path)
			return state
		case errors.Is(err, fs.ErrNotExist):
			state.Problem = cannotCreate(parent, path)
			return state
		case err != nil:
			state.Problem = fmt.Sprintf("%s cannot be looked at: %s", path, reasonOf(err))
			return state
		case !info.IsDir():
			state.Problem = path + " is not a directory"
			return state
		case folder != "" && info.Mode().Perm()&othersMask != 0:
			state.Problem = fmt.Sprintf("the folder %s has the mode %04o, which grants access to the group or to others; it must have the mode %04o",
				path, info.Mode().Perm(), logDirMode)
			return state
		}
	}
	state.Exists = true
	if err := syscall.Access(path, accessWrite); err != nil {
		state.Problem = fmt.Sprintf("the directory %s cannot be written to: %s", path, reasonOf(err))
	}
	return state
}

// logFolderInfo returns the kind and the mode of a directory on the way
// to the local log files, by its absolute path. With follow, a symbolic
// link is followed. Nothing is opened.
func logFolderInfo(path string, follow bool) (fs.FileInfo, error) {
	if follow {
		return os.Stat(path)
	}
	return os.Lstat(path)
}

// existing returns the nearest directory on the way to path that exists:
// path itself, or the first of its parents that does.
func existing(path string) string {
	for {
		if _, err := logFolderInfo(path, true); !errors.Is(err, fs.ErrNotExist) {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			return path
		}
		path = parent
	}
}

// cannotCreate states why a missing folder cannot be created below the
// directory that would hold it, or returns the empty string when it can.
func cannotCreate(parent, folder string) string {
	info, err := logFolderInfo(parent, true)
	switch {
	case err != nil:
		return fmt.Sprintf("%s does not exist and cannot be created: %s cannot be looked at: %s", folder, parent, reasonOf(err))
	case !info.IsDir():
		return fmt.Sprintf("%s does not exist and cannot be created: %s is not a directory", folder, parent)
	}
	if err := syscall.Access(parent, accessWrite); err != nil {
		return fmt.Sprintf("%s does not exist and cannot be created: the directory %s cannot be written to: %s", folder, parent, reasonOf(err))
	}
	return ""
}

// reasonOf returns the message of the operating system without the path,
// which the caller names.
func reasonOf(err error) string {
	var pathError *fs.PathError
	if errors.As(err, &pathError) {
		return pathError.Err.Error()
	}
	return err.Error()
}
