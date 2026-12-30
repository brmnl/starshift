package definition

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
)

// A container matches a definition when its definition hash and its image
// digest are those of the definition. Hashes of different schemes are not
// compared as they are.
//
// Spec: REL-002
func TestContainer_Compare(t *testing.T) {
	wanted := one(t, "    command: [bin/worker]\n")
	other := one(t, "    command: [bin/other]\n")
	later := "2:" + strings.Repeat("ab", 32)
	tests := []struct {
		name     string
		image    string
		hash     string
		recorded *Definition
		want     Comparison
		matches  bool
	}{
		{"same", testImage, wanted.Hash, nil, Comparison{}, true},
		// The repository of the image does not count, the digest does.
		{"same_digest_from_another_repository", "127.0.0.1:15050/shop@" + testDigest, wanted.Hash, nil, Comparison{}, true},
		{"other_digest", "registry.example.com/shop@" + otherDigest, wanted.Hash, nil, Comparison{ImageDiffers: true}, false},
		{"image_by_tag", "registry.example.com/shop:1.4.0", wanted.Hash, nil, Comparison{ImageDiffers: true}, false},
		{"other_definition", testImage, other.Hash, nil, Comparison{DefinitionDiffers: true}, false},
		{"other_definition_and_digest", "registry.example.com/shop@" + otherDigest, other.Hash, nil, Comparison{ImageDiffers: true, DefinitionDiffers: true}, false},
		{"no_hash", testImage, "", nil, Comparison{DefinitionDiffers: true}, false},
		{"hash_that_cannot_be_read", testImage, "sha256:" + strings.Repeat("ab", 32), nil, Comparison{DefinitionDiffers: true}, false},
		// A later scheme: rendered by another version, and treated as
		// changed.
		{"later_scheme", testImage, later, nil, Comparison{DefinitionDiffers: true, OtherVersion: true}, false},
		{"later_scheme_with_a_record", testImage, later, &wanted.Definition, Comparison{DefinitionDiffers: true, OtherVersion: true}, false},
		// A record is not read for a hash of the scheme of this version.
		{"record_of_another_definition_is_not_read", testImage, wanted.Hash, &other.Definition, Comparison{}, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			observed := engine.Container{Image: test.image, Labels: map[string]string{}}
			if test.hash != "" {
				observed.Labels[LabelHash] = test.hash
			}
			got := wanted.Compare(observed, test.recorded)
			if got != test.want {
				t.Errorf("comparison: got %+v, want %+v", got, test.want)
			}
			if got.Matches() != test.matches {
				t.Errorf("matches: got %t, want %t", got.Matches(), test.matches)
			}
		})
	}
}

// A version of starshift with a later hashing scheme meets containers that
// carry hashes of scheme 1. It computes the hash again from the recorded
// definition, with its own scheme, so that the new version alone never
// makes a container count as changed (REL-002-8). The later version is
// stood in for by a comparer with scheme 2 and another canonical form.
//
// Spec: REL-002
func TestComparer_EarlierScheme(t *testing.T) {
	wanted := one(t, "    command: [bin/worker]\n")
	other := one(t, "    command: [bin/other]\n")
	next := comparer{scheme: 2, hash: func(d Definition) string {
		sum := sha256.Sum256(append([]byte("scheme 2\n"), d.Canonical()...))
		return Hash{Scheme: 2, Digest: hex.EncodeToString(sum[:])}.String()
	}}
	if next.hash(wanted.Definition) == wanted.Hash {
		t.Fatalf("hash of scheme 2: got the hash of scheme 1, want another")
	}
	tests := []struct {
		name     string
		hash     string
		recorded *Definition
		want     Comparison
		matches  bool
	}{
		{"same_definition_by_its_record", wanted.Hash, &wanted.Definition, Comparison{Recomputed: true}, true},
		{"other_definition_by_its_record", other.Hash, &other.Definition, Comparison{Recomputed: true, DefinitionDiffers: true}, false},
		// The label alone decides nothing: the hashes of two schemes are
		// not compared as they are.
		{"no_record", wanted.Hash, nil, Comparison{Undecided: true}, false},
		{"hash_of_its_own_scheme", next.hash(wanted.Definition), nil, Comparison{}, true},
		{"hash_of_its_own_scheme_of_another_definition", next.hash(other.Definition), nil, Comparison{DefinitionDiffers: true}, false},
		{"hash_of_a_scheme_after_its_own", "3:" + strings.Repeat("ab", 32), &wanted.Definition, Comparison{DefinitionDiffers: true, OtherVersion: true}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			observed := engine.Container{Image: testImage, Labels: map[string]string{LabelHash: test.hash}}
			got := next.compare(wanted.Definition, observed, test.recorded)
			if got != test.want {
				t.Errorf("comparison: got %+v, want %+v", got, test.want)
			}
			if got.Matches() != test.matches {
				t.Errorf("matches: got %t, want %t", got.Matches(), test.matches)
			}
		})
	}
}

// The comparison reads the label and the image of a container and
// nothing else: a setting that was changed on the container outside
// starshift does not make it count as changed (REL-002-1).
//
// Spec: REL-002
func TestContainer_Compare_IgnoresTheInspectedSettings(t *testing.T) {
	wanted := one(t, "    mem_limit: 512MiB\n")
	observed := engine.Container{
		Image:         testImage,
		Labels:        map[string]string{LabelHash: wanted.Hash},
		Resources:     engine.Resources{Memory: 64 << 20},
		Command:       []string{"another", "command"},
		RestartPolicy: engine.RestartNo,
		Environment:   []engine.Variable{{Name: "ADDED", Value: "by hand"}},
	}
	if got := wanted.Compare(observed, nil); !got.Matches() {
		t.Errorf("comparison with a container whose settings were changed by hand: got %+v, want a match", got)
	}
	// The hash in the field of the container is not what is compared: it
	// is the hash of the definition.
	stale := wanted
	stale.Hash = "1:" + strings.Repeat("0", 64)
	if got := stale.Compare(observed, nil); !got.Matches() {
		t.Errorf("comparison through a container with a stale field Hash: got %+v, want a match by the hash of the definition", got)
	}
}
