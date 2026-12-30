package definition

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// fuzzed returns a definition whose values come from the input of a fuzz
// test. The names of its variables, the targets of its mounts and the
// names of its networks differ from each other, as in every definition of
// a valid configuration.
func fuzzed(a, b, c string, n int64, flag bool) Definition {
	return Definition{
		ImageDigest: testDigest,
		Entrypoint:  []string{a, b},
		Command:     []string{b, c, a},
		WorkingDir:  "/" + a,
		Environment: []Variable{{Name: "A" + a, Value: b}, {Name: "B" + b, Secret: c}, {Name: "C" + c, Value: a}},
		User:        c,
		Hostname:    b,
		Labels:      map[string]string{"a" + a: b, "b" + b: c, "c" + c: a},
		Init:        flag,
		Health: Health{
			Command: []string{c}, Shell: flag, Disable: !flag, Retries: int(n % 20),
			Interval: Duration(n % 1000 * 1_000_000), ReadinessTimeout: Duration(n % 3_600_000 * 1_000_000),
		},
		Restart:   Restart{Policy: a, Retries: int(n % 100)},
		Stop:      Stop{Signal: b, Timeout: Duration(n % 3600 * 1_000_000_000)},
		Resources: Resources{Memory: n, NanoCPUs: n / 2, PidsLimit: n % 4096},
		Safety:    Safety{NoNewPrivileges: flag, CapDrop: []string{a, b, c}, CapAdd: []string{c, a}, ReadOnly: !flag, PID: a, Exceptions: []string{b, a}},
		Logging:   Logging{Driver: c, Options: map[string]string{"x" + a: a, "y" + b: b}},
		Networks: []Network{
			{Name: "a" + a, Aliases: []string{a, b, c}, GatewayPriority: PriorityDefault},
			{Name: "b" + b, Aliases: []string{c}},
			{Name: "c" + c, Aliases: []string{b, a}},
		},
		Mounts: []Mount{
			{Type: MountVolume, Source: a, Target: "/a" + a, Shared: flag},
			{Type: MountBind, Source: b, Target: "/b" + b, ReadOnly: flag},
			{Type: MountTmpfs, Target: "/c" + c, Size: n},
		},
	}
}

// reordered returns the definition with every list whose order decides
// nothing in the reverse order, and with its maps filled in another
// order. It describes the same container.
func reordered(d Definition) Definition {
	r := d
	backwards := func(list []string) []string {
		reversed := slices.Clone(list)
		slices.Reverse(reversed)
		return reversed
	}
	refilled := func(values map[string]string) map[string]string {
		keys := make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		slices.Reverse(keys)
		filled := map[string]string{}
		for _, key := range keys {
			filled[key] = values[key]
		}
		return filled
	}
	r.Environment = slices.Clone(d.Environment)
	slices.Reverse(r.Environment)
	r.Labels = refilled(d.Labels)
	r.Logging.Options = refilled(d.Logging.Options)
	r.Safety.CapDrop = backwards(d.Safety.CapDrop)
	r.Safety.CapAdd = backwards(d.Safety.CapAdd)
	r.Safety.Exceptions = backwards(d.Safety.Exceptions)
	r.Networks = slices.Clone(d.Networks)
	slices.Reverse(r.Networks)
	for i := range r.Networks {
		r.Networks[i].Aliases = backwards(r.Networks[i].Aliases)
	}
	r.Mounts = slices.Clone(d.Mounts)
	slices.Reverse(r.Mounts)
	return r
}

// FuzzDefinition checks that the canonical form and the hash of a
// definition are deterministic, that neither depends on the order of a
// map or of a list whose order decides nothing, that a recorded
// definition has the hash of the definition it was written from, and
// that a changed value changes the hash.
//
// Spec: REL-002
func FuzzDefinition(f *testing.F) {
	f.Add("", "", "", int64(0), false)
	f.Add("web", "worker", "db", int64(4096), true)
	f.Add("a b", "quote\"d", "back\\slash", int64(-1), false)
	f.Add("é ✓", "line\nfeed", "\x00\x01\x1f", int64(1<<62), true)
	f.Add("same", "same", "same", int64(7), false)
	f.Add("\xff\xfe", "<&>", " ", int64(123456789), true)
	f.Fuzz(func(t *testing.T, a, b, c string, n int64, flag bool) {
		if n < 0 {
			n = -(n + 1)
		}
		d := fuzzed(a, b, c, n, flag)
		canonical, hash := d.Canonical(), d.Hash()
		if again := d.Canonical(); !bytes.Equal(again, canonical) {
			t.Fatalf("canonical form a second time:\n got %s\nwant %s", again, canonical)
		}
		if again := d.Hash(); again != hash {
			t.Fatalf("hash a second time: got %s, want %s", again, hash)
		}
		if parsed, ok := ParseHash(hash); !ok || parsed.Scheme != Scheme {
			t.Fatalf("hash: got %q, want a hash of scheme %d", hash, Scheme)
		}
		if !json.Valid(canonical) {
			t.Fatalf("canonical form: got %s, want JSON", canonical)
		}
		if bytes.ContainsAny(canonical, "\n\t\r") {
			t.Fatalf("canonical form: got a control character in %q, want none", canonical)
		}

		other := reordered(d)
		if got := other.Canonical(); !bytes.Equal(got, canonical) {
			t.Fatalf("canonical form of the definition in another order:\n got %s\nwant %s", got, canonical)
		}
		if got := other.Hash(); got != hash {
			t.Fatalf("hash of the definition in another order: got %s, want %s", got, hash)
		}

		// A recorded definition is read back with the same hash. JSON
		// holds no text that is not UTF-8, and no valid configuration
		// gives one.
		if utf8.ValidString(a) && utf8.ValidString(b) && utf8.ValidString(c) {
			encoded, err := d.Encode()
			if err != nil {
				t.Fatalf("Encode: got error %v, want the JSON form", err)
			}
			decoded, err := Decode(encoded)
			if err != nil {
				t.Fatalf("Decode: got error %v, want the definition", err)
			}
			if got := decoded.Hash(); got != hash {
				t.Fatalf("hash of the recorded definition: got %s, want %s\nrecorded: %s", got, hash, encoded)
			}
			if !reflect.DeepEqual(decoded, d.normal()) {
				t.Fatalf("recorded definition:\n got %+v\nwant %+v", decoded, d.normal())
			}
		}

		changes := map[string]func(*Definition){
			"working directory": func(d *Definition) { d.WorkingDir += "x" },
			"command":           func(d *Definition) { d.Command = append(slices.Clone(d.Command), "x") },
			"entry point":       func(d *Definition) { d.Entrypoint = nil },
			"variable": func(d *Definition) {
				d.Environment = append(slices.Clone(d.Environment), Variable{Name: "D", Value: "x"})
			},
			"label":        func(d *Definition) { d.Labels = map[string]string{} },
			"stop timeout": func(d *Definition) { d.Stop.Timeout += 1_000_000 },
			"memory":       func(d *Definition) { d.Resources.Memory++ },
			"flag":         func(d *Definition) { d.Safety.Privileged = !d.Safety.Privileged },
			"image":        func(d *Definition) { d.ImageDigest = otherDigest },
		}
		for name, change := range changes {
			changed := d
			change(&changed)
			if changed.Hash() == hash {
				t.Fatalf("hash after a change of the %s: got the hash of the unchanged definition, want another", name)
			}
		}
	})
}

// FuzzDecode checks that the reading of a recorded definition never
// fails in another way than with an error, and that a definition that
// was read is written and read again as the same definition, with the
// same hash.
func FuzzDecode(f *testing.F) {
	// The recorded definitions of the golden files are seeds.
	for _, name := range []string{"minimal", "process", "environment_with_a_secret", "resources_and_safety", "storage_and_networks"} {
		text, err := fs.ReadFile(os.DirFS("testdata"), "definition/"+name+".golden.json")
		if err != nil {
			f.Fatalf("read the golden file: got %v; run the tests with -update to create it", err)
		}
		var stored struct{ Definition json.RawMessage }
		if err := json.Unmarshal(text, &stored); err != nil {
			f.Fatalf("read the golden file %s: got %v, want no error", name, err)
		}
		f.Add([]byte(stored.Definition))
	}
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"entrypoint":[],"command":[],"health":{"command":[]},"labels":null}`))
	f.Add([]byte(`{"stop":{"timeout":"1h30m15s500ms"},"later":[1,2,3]}`))
	f.Add([]byte(`{"stop":{"timeout":30}}`))
	f.Add([]byte(`[`))
	f.Fuzz(func(t *testing.T, data []byte) {
		d, err := Decode(data)
		if err != nil {
			return
		}
		hash := d.Hash()
		encoded, err := d.Encode()
		if err != nil {
			t.Fatalf("Encode of a definition that was read: got error %v, want the JSON form", err)
		}
		again, err := Decode(encoded)
		if err != nil {
			t.Fatalf("Decode of %s: got error %v, want the definition", encoded, err)
		}
		if !reflect.DeepEqual(again, d) {
			t.Fatalf("definition read back:\n got %+v\nwant %+v", again, d)
		}
		if got := again.Hash(); got != hash {
			t.Fatalf("hash of the definition read back: got %s, want %s", got, hash)
		}
	})
}

// FuzzParseHash checks that a text which is read as a definition hash is
// written again as the same text.
func FuzzParseHash(f *testing.F) {
	for _, seed := range []string{"", "1:", ":", "1:" + strings.Repeat("ab", 32), "02:" + strings.Repeat("0", 64), "9999999999:" + strings.Repeat("f", 64)} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		hash, ok := ParseHash(text)
		if !ok {
			return
		}
		if hash.String() != text || hash.Scheme < 1 || len(hash.Digest) != 64 {
			t.Errorf("ParseHash(%q): got %+v, want a hash that is written as the text", text, hash)
		}
	})
}
