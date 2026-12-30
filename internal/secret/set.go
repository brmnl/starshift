package secret

import (
	"bytes"
	"slices"
	"sync"
	"sync/atomic"
)

// Set holds the known forms of the secret values that one invocation
// resolved (SCT-028). The filters of the invocation share one Set, and a
// value that is added later is known to all of them from then on. The
// zero Set is empty and ready for use. A Set is safe for concurrent use
// and is not copied after its first use.
type Set struct {
	mu sync.Mutex
	// forms holds the forms of every value that was added.
	forms [][]byte
	// warned holds the names of the secrets for which Add reported a
	// part that is too short.
	warned map[string]bool
	// built is the matcher of forms, and nil when forms changed after
	// the matcher was built.
	built atomic.Pointer[matcher]
}

// Add makes the forms of the value of a secret known to the set: the
// value, its encodings and its lines, as SCT-028 lists them. The zero
// Value adds nothing.
//
// It reports whether the warning of SCT-028 is due for the secret: the
// value, or a line of it, is shorter than MinLength and is therefore not
// filtered. It reports true once for a name, so that the caller warns
// once per such secret, by name.
func (s *Set) Add(name string, v Value) bool {
	forms, short := formsOf(v.bytes())
	if len(forms) == 0 && !short {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(forms) > 0 {
		s.forms = append(s.forms, forms...)
		s.built.Store(nil)
	}
	if !short || s.warned[name] {
		return false
	}
	if s.warned == nil {
		s.warned = map[string]bool{}
	}
	s.warned[name] = true
	return true
}

// matcher returns the matcher of the forms that the set holds now. The
// result is another one after every Add that brought a form.
func (s *Set) matcher() *matcher {
	if m := s.built.Load(); m != nil {
		return m
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.built.Load(); m != nil {
		return m
	}
	slices.SortFunc(s.forms, bytes.Compare)
	s.forms = slices.CompactFunc(s.forms, bytes.Equal)
	m := newMatcher(s.forms)
	s.built.Store(m)
	return m
}
