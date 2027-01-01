// Package line states what a build of starshift fixes about the image of
// the ingress (docs/spec/06-ingress.md, ING-002): the lines of images
// that it supports, the repository of the image of the project, and the
// minimum supported version of Caddy. A build holds no version and no
// digest of an image.
//
// The package imports nothing, so that the command version, which
// contacts nothing, can state these values.
package line

// The values of this build.
const (
	// Current is the line of the switch module that this build writes
	// its configuration for: the highest line that it supports.
	Current = 1
	// MinimumCaddy is the minimum supported version of Caddy.
	MinimumCaddy = "2.11.9"
	// Repository is the repository of the image of the project
	// (docs/spec/17-distribution-and-compatibility.md, DST-043).
	Repository = "ghcr.io/brmnl/starshift-ingress"
)

// Supported returns the lines that this build supports, in ascending
// order.
func Supported() []int { return []int{Current} }
