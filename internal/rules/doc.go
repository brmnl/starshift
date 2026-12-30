// Package rules holds the tests that check the rules of the project on the
// source code of the module. The package has no code of its own: this file
// exists so that the package exists, and everything else is a test file.
//
// The rules are those of CONTRIBUTING.md, sections "Rules specific to this
// project" and "Go", and the requirements of docs/spec/16-security.md that
// can be read from the source. The linter enforces some rules already
// (.golangci.yml); the tests of this package cover what it does not.
//
// # What the tests read
//
// A test parses every Go file of the module that is no test file, whatever
// its build tags, and looks at the syntax only. It reads the packages that
// exist when it runs. Product code is every package except the tools below
// internal/tools and the packages that are test support only, which the
// table testSupport names.
//
// # Exceptions
//
// Where a rule has justified exceptions, a function of the test file of
// the rule returns them as a table, each entry with its reason: the
// functions that start a program, the packages that use a shell, the
// functions that name a file by its path, and so on. A new place fails the
// test until the table lists it. An entry for a function or for a text
// that no longer matches anything in a package that exists fails the test
// as well, so that such a table states what the code does. A table of
// packages may name a package before it exists, so that the rule holds
// from the first file of the package on. The message of a failed test
// names the rule, the document that states it and the table that takes an
// exception.
//
// # Limits
//
// The tests do not resolve types and do not follow a value from one
// function to the next. Each test states in its comment what it cannot
// see. A rule that passes here is therefore still a subject of review.
package rules
