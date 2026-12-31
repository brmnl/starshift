package hook

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// shellCharacters holds the characters to which the shell gives a
// meaning. A command string that holds one of them is more than the path
// of a file.
const shellCharacters = "$`\"'\\;&|<>()*?[]{}!#~="

// FileProblem is a local hook entry whose command string is the path of
// a file that the shell cannot start.
type FileProblem struct {
	// Point is the hook point of the entry, and Entry its identifier.
	Point Point
	Entry string
	// Path is the command string of the entry: the path as the
	// configuration writes it.
	Path string
	// Problem states what was found, in words that follow the path: that
	// the file does not exist, is no regular file or is not executable.
	Problem string
}

// InspectFiles looks at the file of every entry that runs on the operator
// machine and whose command string is one word that contains "/": the
// path of a program or script. It returns the entries whose file does not
// exist, is no regular file or is not executable, in the order of the
// hook points and of their lists. A relative path is resolved against
// root, the folder of the configuration file, which is the working
// directory of a local entry (HKS-005).
//
// Every other command string is not inspected: a string with several
// words, a word without "/", which the shell looks up through its search
// path, and a word with a character to which the shell gives a meaning.
// Nothing is opened and nothing runs.
func InspectFiles(root string, declared map[Point][]Entry) []FileProblem {
	var problems []FileProblem
	for _, point := range Points() {
		for _, entry := range declared[point] {
			if entry.In != InLocal {
				continue
			}
			word, isPath := pathWord(entry.Run)
			if !isPath {
				continue
			}
			if problem := fileProblem(root, word); problem != "" {
				problems = append(problems, FileProblem{Point: point, Entry: entry.ID, Path: word, Problem: problem})
			}
		}
	}
	return problems
}

// pathWord returns the command string as the path of a file, and false
// for a command string that is more or less than one such path.
func pathWord(run string) (string, bool) {
	words := strings.Fields(run)
	if len(words) != 1 {
		return "", false
	}
	word := words[0]
	if !strings.Contains(word, "/") || strings.ContainsAny(word, shellCharacters) {
		return "", false
	}
	return word, true
}

// fileProblem states why the shell cannot start the file with the given
// path, or returns the empty string for a file that it can start.
func fileProblem(root, word string) string {
	name := filepath.FromSlash(word)
	if !filepath.IsAbs(name) {
		name = filepath.Join(root, name)
	}
	info, err := os.Stat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "does not exist"
	case err != nil:
		return "cannot be looked at"
	case info.IsDir():
		return "is a directory"
	case !info.Mode().IsRegular():
		return "is no regular file"
	case info.Mode().Perm()&0o111 == 0:
		return "is not executable"
	}
	return ""
}
