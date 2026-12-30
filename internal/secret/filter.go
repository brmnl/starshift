package secret

import (
	"errors"
	"io"
	"sync"
)

// ErrClosed is the error of a write to a filter that is closed.
var ErrClosed = errors.New("secret: the filter is closed")

// Filter is a writer that replaces every known form of a secret value in
// the stream written to it with Redacted and passes everything else on
// unchanged (SCT-028). The result does not depend on how the stream is
// divided into writes.
//
// Forms that overlap in the stream become one Redacted, and forms that
// only touch become one each. A form is known from the moment its value
// is added to the set: bytes that the filter passed on before are not
// looked at again.
//
// The filter holds back only the end of the stream that can still become
// a known form, which is at most as long as the longest form, and writes
// it when the stream goes on or when the filter is closed. A stream that
// is not closed can therefore miss its last bytes. A Filter is safe for
// concurrent use; one stream has one Filter.
type Filter struct {
	mu  sync.Mutex
	out io.Writer
	set *Set

	// m is the matcher that node belongs to, and node is the node of the
	// stream so far.
	m    *matcher
	node int
	// held holds the end of the stream: the bytes from the first place
	// at which a form that is not complete yet can have begun. The
	// places below are counted from its start.
	held []byte
	// done is the number of bytes at the start of held that are dealt
	// with: a Redacted that is written stands for them.
	done int
	// found holds the forms found in held for which no Redacted is
	// written yet, in their order. They do not overlap.
	found []span
	// buffer is the memory in which a write with a Redacted is put
	// together.
	buffer []byte
	// err is the error of the writer below, which ends the filter.
	err    error
	closed bool
}

// span is a part of the stream that a Redacted replaces: the bytes from
// the place from up to the place to.
type span struct{ from, to int }

// NewFilter returns a filter that writes to out and replaces the forms
// that the set holds, also those of values that are added later. The set
// is the one of the invocation; neither argument is nil.
func NewFilter(out io.Writer, set *Set) *Filter {
	return &Filter{out: out, set: set}
}

// Write filters p as the next part of the stream. It returns the length
// of p when the part was taken, also when the end of it is held back.
// After an error of the writer below, every Write returns that error.
func (f *Filter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, ErrClosed
	}
	if f.err != nil {
		return 0, f.err
	}
	data := f.scan(p)
	// A form that begins before the place final has ended or cannot
	// end any more.
	final := len(data) - f.m.depth[f.node]
	if f.err = f.release(data, final); f.err != nil {
		return 0, f.err
	}
	return len(p), nil
}

// Close writes what the filter holds back and ends the filter. It does
// not close the writer below. A second Close does nothing.
func (f *Filter) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	if f.err != nil {
		return f.err
	}
	data := f.scan(nil)
	f.err = f.release(data, len(data))
	return f.err
}

// scan reads p as the next part of the stream and records the forms that
// end in it. It returns what is held, p included.
func (f *Filter) scan(p []byte) []byte {
	start := len(f.held)
	if m := f.set.matcher(); m != f.m {
		// The set has grown. What is held is read again, so that a
		// new form is found in it. The bytes that are dealt with stay
		// dealt with.
		f.m, f.node, f.found, start = m, 0, f.found[:0], 0
	}
	data := p
	if len(f.held) > 0 {
		f.held = append(f.held, p...)
		data = f.held
	}
	m, node := f.m, f.node
	if m.empty() {
		// No form is known: nothing can begin.
		start = len(data)
	}
	for i := start; i < len(data); i++ {
		if node == 0 {
			// No form has begun: pass over the bytes at which none
			// begins. The last byte has no byte after it and is read
			// as a beginning.
			for i+1 < len(data) && !m.begins(data[i], data[i+1]) {
				i++
			}
		}
		node = m.step(node, data[i])
		if length := m.match[node]; length > 0 {
			f.add(span{from: i + 1 - length, to: i + 1})
		}
	}
	f.node = node
	return data
}

// add records a form that ends at the last byte read. It takes in the
// recorded forms that the new one overlaps. A form that overlaps the
// bytes that are dealt with is dealt with as well: the Redacted that is
// written stands for it. Such a form can end before those bytes end,
// when held is read again, and never makes them fewer.
func (f *Filter) add(s span) {
	n := len(f.found)
	for n > 0 && f.found[n-1].to > s.from {
		s.from = min(s.from, f.found[n-1].from)
		n--
	}
	f.found = f.found[:n]
	if s.from < f.done {
		f.done = max(f.done, s.to)
		return
	}
	f.found = append(f.found, s)
}

// release writes the part of data before the place final, with a
// Redacted for each recorded form that begins there, in one write, and
// keeps the rest as held. A form that begins before final can still grow
// at its end, and not at its start.
func (f *Filter) release(data []byte, final int) error {
	count := 0
	for count < len(f.found) && f.found[count].from <= final {
		count++
	}
	var out []byte
	if count == 0 {
		if f.done < final {
			out = data[f.done:final]
			f.done = final
		}
	} else {
		out = f.buffer[:0]
		for _, s := range f.found[:count] {
			out = append(out, data[f.done:s.from]...)
			out = append(out, Redacted...)
			f.done = s.to
		}
		if f.done < final {
			out = append(out, data[f.done:final]...)
			f.done = final
		}
		f.found = f.found[:copy(f.found, f.found[count:])]
		f.buffer = out[:0]
	}
	var err error
	if len(out) > 0 {
		var n int
		n, err = f.out.Write(out)
		if err == nil && n < len(out) {
			err = io.ErrShortWrite
		}
	}
	if final > 0 || len(f.held) == 0 {
		// Otherwise data is held and nothing of it was released.
		f.held = append(f.held[:0], data[final:]...)
	}
	f.done -= final
	for i := range f.found {
		f.found[i].from -= final
		f.found[i].to -= final
	}
	return err
}
