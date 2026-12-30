package config

// The limits on the size and the structure of a configuration file. They
// are fixed and cannot be configured.
const (
	// maxSize is the largest size of a configuration file in bytes: 1 MiB.
	maxSize = 1 << 20
	// maxDepth is the deepest nesting of maps and lists after the expansion
	// of aliases. The top-level map is level 1.
	maxDepth = 32
	// maxAnchors is the largest number of anchors in a document.
	maxAnchors = 100
	// maxAliases is the largest number of alias references in a document,
	// those of merge keys included.
	maxAliases = 1000
	// maxValues is the largest number of scalars, maps and lists in a
	// document after the expansion of aliases and merge keys. A key is no
	// value.
	maxValues = 100000
)
