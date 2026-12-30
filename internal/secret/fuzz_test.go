package secret

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
)

// replaced returns a text with every known form replaced. It is the rule
// of the filter, stated independently of the filter and on the whole text
// at once: a form that begins inside the part that a Redacted stands for
// belongs to that part, and every other form gets a Redacted of its own.
func replaced(text []byte, forms [][]byte) []byte {
	var out []byte
	// covered is the end of the part that the last Redacted stands for.
	covered := 0
	for i := range text {
		reach := 0
		for _, form := range forms {
			if bytes.HasPrefix(text[i:], form) {
				reach = max(reach, i+len(form))
			}
		}
		switch {
		case reach > 0 && i < covered:
			covered = max(covered, reach)
		case reach > 0:
			out = append(out, Redacted...)
			covered = reach
		}
		if i >= covered {
			out = append(out, text[i])
		}
	}
	return out
}

// fromRedacted reports whether a form can appear in the output without a
// leak, because the text Redacted supplies a part of it: the form has a
// bracket, or it lies inside the word.
func fromRedacted(form []byte) bool {
	return bytes.ContainsAny(form, "[]") || strings.Contains(Redacted, string(form))
}

// checkStream adds the values to a set, writes the text through a filter
// in writes of the given sizes, the rest in one write, and checks the
// output: it is the text with every known form replaced, it holds no
// known form, and a text without a known form is unchanged. It then
// writes the text again while the set grows by values that the text does
// not hold, which changes nothing.
func checkStream(t *testing.T, values [][]byte, text []byte, sizes []int) {
	t.Helper()
	set := &Set{}
	var forms [][]byte
	for i, value := range values {
		set.Add("secret_"+strconv.Itoa(i), New(value))
		own, _ := formsOf(value)
		forms = append(forms, own...)
	}
	want := replaced(text, forms)

	got := written(t, set, text, sizes, nil)
	if !bytes.Equal(got, want) {
		t.Fatalf("values %q, text %q, writes of %v: got %q, want %q", values, text, sizes, got, want)
	}
	clean := true
	for _, form := range forms {
		if bytes.Contains(text, form) {
			clean = false
		}
		if !fromRedacted(form) && bytes.Contains(got, form) {
			t.Fatalf("values %q, text %q, writes of %v: got %q, which holds the known form %q", values, text, sizes, got, form)
		}
	}
	if clean && !bytes.Equal(got, text) {
		t.Fatalf("values %q, text %q without a known form, writes of %v: got %q, want the text unchanged", values, text, sizes, got)
	}

	var later []Value
	for i := range len(sizes) + 1 {
		value := []byte("value-" + strconv.Itoa(i) + "-that-comes-later")
		own, _ := formsOf(value)
		for _, form := range own {
			if bytes.Contains(text, form) {
				return
			}
		}
		later = append(later, New(value))
	}
	if got := written(t, set, text, sizes, later); !bytes.Equal(got, want) {
		t.Fatalf("values %q, text %q, writes of %v, with a value added before each write: got %q, want %q", values, text, sizes, got, want)
	}
}

// written writes a text through a new filter of the set in writes of the
// given sizes, the rest in one write, and returns what arrived. Before
// each write it adds the next of the later values to the set.
func written(t *testing.T, set *Set, text []byte, sizes []int, later []Value) []byte {
	t.Helper()
	var out bytes.Buffer
	filter := NewFilter(&out, set)
	write := func(part []byte) {
		t.Helper()
		if len(later) > 0 {
			set.Add("later_"+strconv.Itoa(len(later)), later[0])
			later = later[1:]
		}
		if n, err := filter.Write(part); err != nil || n != len(part) {
			t.Fatalf("Write of %d bytes: got %d and error %v, want %d and no error", len(part), n, err, len(part))
		}
	}
	rest := text
	for _, size := range sizes {
		size = min(size, len(rest))
		write(rest[:size])
		rest = rest[size:]
	}
	write(rest)
	if err := filter.Close(); err != nil {
		t.Fatalf("Close: got error %v, want none", err)
	}
	return out.Bytes()
}

// decode turns the input of the fuzz test into values, a text and sizes
// of writes.
//
// The values lie one after the other, each after a byte that holds its
// length, and at most eight are taken. In the layout, a zero byte and the
// byte after it stand for one known form, so that the text holds values
// in every place and next to each other; every other byte stands for
// itself. Each byte of cuts is the size of one write.
func decode(packed, layout, cuts []byte) (values [][]byte, text []byte, sizes []int) {
	for len(packed) > 0 && len(values) < 8 {
		length := min(int(packed[0])%48, len(packed)-1)
		values = append(values, packed[1:1+length])
		packed = packed[1+length:]
	}
	var forms [][]byte
	for _, value := range values {
		own, _ := formsOf(value)
		forms = append(forms, own...)
	}
	for i := 0; i < len(layout); i++ {
		if layout[i] == 0 && i+1 < len(layout) && len(forms) > 0 {
			i++
			text = append(text, forms[int(layout[i])%len(forms)]...)
			continue
		}
		text = append(text, layout[i])
	}
	for _, cut := range cuts {
		sizes = append(sizes, int(cut)%40)
	}
	return values, text, sizes
}

// Spec: SCT-028
func FuzzFilter(f *testing.F) {
	seeds := []struct{ packed, layout, cuts string }{
		{"", "text without a value", ""},
		{"\x0dmade-up-value", "token=\x00\x00 sent", "\x05\x05\x05"},
		{"\x0dmade-up-value", "\x00\x00\x00\x00\x00\x01 \x00\x02\x00\x03", "\x01\x01\x01\x01\x01\x01\x01\x01"},
		{"\x0dmade-up-value", "made-up-valu made-up-value made-up-", "\x07\x00\x03"},
		{"\x06aaaaaa", "aaaaaaaaaaaaaaaaaaaaab", "\x06\x06\x01"},
		{"\x09abcabcabc\x06bcabca", "abcabcabcabcabcab", "\x04"},
		{"\x08abcdefgh\x08efghijkl", "x abcdefghijkl y", "\x03\x03\x03\x03"},
		{"\x07made-up\x12made-up-value-long", "x made-up-value-lon made-up-value-long", "\x09\x09"},
		{"\x0ainner-part\x16outer-inner-part-outer", "outer-inner-part-oute\x00\x00outer-inner-part-outer", "\x0b"},
		{"\x17first-line\nsecond-line\nxy", "\x00\x07 second-line xy \x00\x00", "\x02\x0d"},
		{"\x0ba?b>c~d/e f", "\x00\x01\x00\x02\x00\x03\x00\x04\x00\x05\x00\x06", "\x10"},
		{"\x04\xff\xfe\x00\x01\x09\xff\xfe\x00made-up", "\xff\xfe\x00made-u\xff\xfe\x00made-up\x00", "\x01\x02\x03"},
		{"\x08redacted\x06d]made", "\x00\x00 [redacted]made \x00\x01", "\x04\x04"},
		{"\x04\x31\x32\x33\x34", "port 1234", "\x05"},
		{"\x06012345\x13zzzzzzzzzz012345678\x0689ABCD\x1a0123456789ABCDEFGHIJKLMNOP", "zzzzzzzzzz0123456789ABCDxy", "\x18"},
	}
	for _, seed := range seeds {
		f.Add([]byte(seed.packed), []byte(seed.layout), []byte(seed.cuts))
	}
	f.Fuzz(func(t *testing.T, packed, layout, cuts []byte) {
		values, text, sizes := decode(packed, layout, cuts)
		checkStream(t, values, text, sizes)
	})
}

// The same check on texts that a generator makes from few characters, so
// that values overlap themselves and each other and begin and end each
// other often. It runs with every run of the tests.
//
// Spec: SCT-028
func TestFilter_MadeUpStreams(t *testing.T) {
	g := &generator{state: 2026}
	pick := func(alphabet string, n int) []byte {
		out := make([]byte, n)
		for i := range out {
			out[i] = alphabet[g.next()%uint64(len(alphabet))]
		}
		return out
	}
	number := func(below uint64) int {
		return int(g.next() % below) //nolint:gosec // The remainder is small.
	}
	for _, alphabet := range []string{"ab", "abc", "ab\n", "a+/=", "ab\"\\ ", "red[]act"} {
		t.Run(strconv.Quote(alphabet), func(t *testing.T) {
			for range 1500 {
				var values [][]byte
				var forms [][]byte
				for range 1 + number(4) {
					value := pick(alphabet, 1+number(14))
					values = append(values, value)
					own, _ := formsOf(value)
					forms = append(forms, own...)
				}
				var text []byte
				for range number(8) {
					text = append(text, pick(alphabet, number(10))...)
					if len(forms) > 0 && number(3) > 0 {
						form := forms[number(uint64(len(forms)))]
						// A form, whole or without its end.
						text = append(text, form[:len(form)-number(2)*number(3)]...)
					}
				}
				var sizes []int
				for range number(6) {
					sizes = append(sizes, number(12))
				}
				checkStream(t, values, text, sizes)
			}
		})
	}
}
