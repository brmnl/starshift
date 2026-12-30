package secret

import (
	"io"
	"strconv"
	"strings"
	"testing"
)

// benchmarkValues returns a set with count values of 40 characters each,
// and the values.
func benchmarkValues(count int) (*Set, []string) {
	g := &generator{state: 40}
	set := &Set{}
	var values []string
	for i := range count {
		value := g.text(40)
		values = append(values, value)
		set.Add("secret_"+strconv.Itoa(i), New([]byte(value)))
	}
	return set, values
}

// benchmarkStream returns about one mebibyte of lines as a build or a
// container writes them, in parts of 4096 bytes. Every line of the lines
// named by each holds one of the values; 0 gives a stream without a
// value.
func benchmarkStream(values []string, each int) (parts [][]byte, size int) {
	g := &generator{state: 4096}
	var stream strings.Builder
	for line := 0; stream.Len() < 1<<20; line++ {
		stream.WriteString("2026-01-01T00:00:00Z step ")
		stream.WriteString(strconv.Itoa(line))
		stream.WriteString(" layer sha256:")
		stream.WriteString(g.text(64))
		stream.WriteString(" pulled from registry.example.test/app/")
		stream.WriteString(g.text(12))
		if each > 0 && line%each == 0 {
			stream.WriteString(" token=")
			stream.WriteString(values[line/each%len(values)])
		}
		stream.WriteString("\n")
	}
	for _, part := range chunks(stream.String(), 4096) {
		parts = append(parts, []byte(part))
	}
	return parts, stream.Len()
}

// run writes the parts through a new filter of the set.
func run(b *testing.B, set *Set, parts [][]byte) {
	b.Helper()
	filter := NewFilter(io.Discard, set)
	for _, part := range parts {
		if _, err := filter.Write(part); err != nil {
			b.Fatalf("Write: got error %v, want none", err)
		}
	}
	if err := filter.Close(); err != nil {
		b.Fatalf("Close: got error %v, want none", err)
	}
}

// BenchmarkFilter measures the filter on a stream that holds no known
// value, for sets of 0, 1, 10 and 100 values: the cost that every relayed
// stream pays.
func BenchmarkFilter(b *testing.B) {
	parts, size := benchmarkStream(nil, 0)
	for _, count := range []int{0, 1, 10, 100} {
		b.Run("values_"+strconv.Itoa(count), func(b *testing.B) {
			set, _ := benchmarkValues(count)
			set.matcher()
			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				run(b, set, parts)
			}
		})
	}
}

// BenchmarkFilter_WithValues measures the filter on a stream in which
// every tenth line holds a known value.
func BenchmarkFilter_WithValues(b *testing.B) {
	for _, count := range []int{1, 10, 100} {
		b.Run("values_"+strconv.Itoa(count), func(b *testing.B) {
			set, values := benchmarkValues(count)
			set.matcher()
			parts, size := benchmarkStream(values, 10)
			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				run(b, set, parts)
			}
		})
	}
}

// BenchmarkSet measures what it costs to make values known: the forms of
// each value and the matcher of the set, which is built again after a
// value was added.
func BenchmarkSet(b *testing.B) {
	tests := []struct {
		name   string
		values func() []string
	}{
		{name: "values_1", values: func() []string { _, values := benchmarkValues(1); return values }},
		{name: "values_10", values: func() []string { _, values := benchmarkValues(10); return values }},
		{name: "values_100", values: func() []string { _, values := benchmarkValues(100); return values }},
		{name: "key_of_27_lines", values: func() []string { return []string{keyOfLines(27)} }},
		{name: "value_of_64_KiB_of_bytes", values: func() []string {
			g := &generator{state: 64}
			return []string{string(g.bytes(64 << 10))}
		}},
		// The largest value that a source gives (SCT-003, SCT-004).
		{name: "value_of_1_MiB_of_bytes", values: func() []string {
			g := &generator{state: 1024}
			return []string{string(g.bytes(1 << 20))}
		}},
	}
	for _, tt := range tests {
		b.Run(tt.name, func(b *testing.B) {
			var held []Value
			for _, value := range tt.values() {
				held = append(held, New([]byte(value)))
			}
			b.ReportAllocs()
			for b.Loop() {
				set := &Set{}
				for i, value := range held {
					set.Add("secret_"+strconv.Itoa(i), value)
				}
				set.matcher()
			}
		})
	}
}
