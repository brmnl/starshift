package cli

import (
	"cmp"
	"reflect"
	"slices"

	"github.com/brmnl/starshift/internal/output"
)

// errorDocument declares the document of a failure before the document of
// a command can be constructed. Every command can end with it.
func errorDocument() output.Declaration {
	return output.Declaration{
		Schema:      output.SchemaError,
		Description: "A failure before the document of a command can be constructed.",
		Type:        reflect.TypeFor[output.Document](),
	}
}

// documents returns the declaration of every kind of JSON document that
// this version of starshift writes, in ascending order of the schema
// identifiers: the kind error and the kinds that the commands declare. A
// kind that several commands write is declared by each and listed once.
// The schema files, the list of schemas of the command version and the
// tests read this one declaration.
func documents() []output.Declaration {
	declared := []output.Declaration{errorDocument()}
	for _, cmd := range commands() {
		declared = append(declared, cmd.documents...)
	}
	slices.SortStableFunc(declared, func(a, b output.Declaration) int {
		return cmp.Compare(a.Schema, b.Schema)
	})
	return slices.CompactFunc(declared, func(a, b output.Declaration) bool {
		return a.Schema == b.Schema
	})
}

// schemas returns the schema identifiers of the JSON documents that this
// version writes, in ascending order.
func schemas() []output.Schema {
	declared := documents()
	identifiers := make([]output.Schema, 0, len(declared))
	for _, declaration := range declared {
		identifiers = append(identifiers, declaration.Schema)
	}
	return identifiers
}
