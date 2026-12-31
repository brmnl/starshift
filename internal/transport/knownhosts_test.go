package transport

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // The test writes a hashed name as OpenSSH writes it, with HMAC-SHA1.
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// keyData returns the data of a public key of the given type with the
// given fields, in base64. No test holds a key of a host: the fields of
// the keys of the tests are patterns of bytes.
func keyData(keyType string, fields ...[]byte) string {
	var blob []byte
	for _, field := range append([][]byte{[]byte(keyType)}, fields...) {
		blob = binary.BigEndian.AppendUint32(blob, uint32(len(field))) //nolint:gosec // The fields of a test are short.
		blob = append(blob, field...)
	}
	return base64.StdEncoding.EncodeToString(blob)
}

// pattern returns n bytes that count up from the seed.
func pattern(seed, n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte((seed + i) % 256) //nolint:gosec // The remainder lies in the range of a byte.
	}
	return data
}

// exampleKey returns a key of the type ssh-ed25519 whose 32 bytes are a
// pattern. Two seeds give two keys.
func exampleKey(t *testing.T, seed int) HostKey {
	t.Helper()
	key, err := ParseHostKey("ssh-ed25519", keyData("ssh-ed25519", pattern(seed, 32)))
	if err != nil {
		t.Fatalf("ParseHostKey: got the error %v, want none", err)
	}
	return key
}

// exampleRSAKey returns a key of the type ssh-rsa whose numbers are
// patterns.
func exampleRSAKey(t *testing.T, seed int) HostKey {
	t.Helper()
	key, err := ParseHostKey("ssh-rsa", keyData("ssh-rsa", []byte{1, 0, 1}, pattern(seed, 257)))
	if err != nil {
		t.Fatalf("ParseHostKey: got the error %v, want none", err)
	}
	return key
}

// exampleLine returns the line that records the example key with the
// seed under the name.
func exampleLine(t *testing.T, name string, seed int) string {
	t.Helper()
	return recordLine(name, exampleKey(t, seed), "")
}

// hashed returns a name in the hashed form of OpenSSH, with a salt that
// is a pattern.
func hashed(name string) string {
	salt := pattern(7, sha1.Size)
	mac := hmac.New(sha1.New, salt)
	mac.Write([]byte(name))
	return hashedStart + base64.StdEncoding.EncodeToString(salt) + "|" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// exampleKnownHosts returns the content of a known hosts file with every
// kind of line. The last line has no line break.
func exampleKnownHosts(t *testing.T) string {
	t.Helper()
	first, second, third := exampleKey(t, 1), exampleKey(t, 2), exampleKey(t, 3)
	return strings.Join([]string{
		"# Host keys of the project.",
		"",
		recordLine("web1.example.com", first, "web1"),
		recordLine("[203.0.113.10]:2222", second, "web2"),
		recordLine("web1.example.com", exampleRSAKey(t, 4), "web1"),
		recordLine("db1.example.com", third, "a comment of several words"),
		recordLine("2001:db8::20", third, ""),
		recordLine(hashed("hidden.example.com"), second, ""),
		recordLine("*.example.org,!old.example.org", first, "pattern"),
		recordLine("alias,web9.example.com", first, "two names"),
		markerAuthority + " " + recordLine("*.example.com", third, "authority"),
		markerRevoked + " " + recordLine("*", second, "revoked"),
		"@unknown " + recordLine("web4.example.com", first, ""),
		"web5.example.com ssh-ed25519",
		"web6.example.com ssh-ed25519 not-base64!",
		"web7.example.com ssh-rsa " + first.Encoded(),
		"web8.example.com ssh-ed25519 " + first.Encoded()[:20],
		"|1|broken ssh-ed25519 " + first.Encoded(),
		"   # an indented comment",
		recordLine("last.example.com", second, "no line break"),
	}, "\n")
}

// spacedKnownHosts returns lines of a known hosts file with white space
// that an editor or another system leaves: spaces and tabs before the
// first field and between the fields, and a carriage return at the end
// of a line. They are no part of a golden file, which holds none of it.
func spacedKnownHosts(t *testing.T) string {
	t.Helper()
	key := exampleKey(t, 6)
	return strings.Join([]string{
		"   \t" + recordLine("indented.example.com", key, "indented"),
		"tabs.example.com\t\tssh-ed25519 \t" + key.Encoded() + "\t a comment  of several\twords ",
		recordLine("return.example.com", key, "carriage return") + "\r",
		"\t# an indented comment\r",
		markerRevoked + "\t" + recordLine("*", key, "") + "\r",
	}, "\n")
}

// describe writes the lines of a known hosts file as the parser read
// them, one line for each.
func describe(lines []knownHostsLine) []byte {
	var b strings.Builder
	for i, line := range lines {
		switch line.kind {
		case lineBlank:
			fmt.Fprintf(&b, "%2d blank\n", i+1)
		case lineInvalid:
			fmt.Fprintf(&b, "%2d invalid: %s\n", i+1, line.problem)
		case lineKey:
			kind := "key"
			if line.isRecord() {
				kind = "record"
			}
			fmt.Fprintf(&b, "%2d %s marker=%q names=%q type=%s fingerprint=%s comment=%q\n", i+1, kind, line.marker, line.hosts, line.key.Type(), line.key.Fingerprint(), line.comment)
		}
	}
	return []byte(b.String())
}

// Spec: HST-023, HST-028
func TestParseKnownHosts_Golden(t *testing.T) {
	content := exampleKnownHosts(t)
	lines := parseKnownHosts([]byte(content))
	golden(t, "knownhosts/input.golden", []byte(content))
	golden(t, "knownhosts/parsed.golden", describe(lines))

	// Every line is kept as it stands, and each ends with a line break.
	if got := string(formatKnownHosts(lines)); got != content+"\n" {
		t.Errorf("formatKnownHosts: got\n%q\nwant the content with a line break at its end,\n%q", got, content+"\n")
	}
	if got := parseKnownHosts(nil); got != nil {
		t.Errorf("parseKnownHosts of an empty file: got %v, want no line", got)
	}
	if got := parseKnownHosts([]byte("\n\n")); len(got) != 2 {
		t.Errorf("parseKnownHosts of two empty lines: got %d lines, want 2", len(got))
	}
}

// Spec: HST-023, HST-028
func TestParseKnownHosts_WhiteSpace(t *testing.T) {
	key := exampleKey(t, 6)
	content := spacedKnownHosts(t)
	lines := parseKnownHosts([]byte(content))
	want := []struct {
		record  bool
		kind    lineKind
		marker  string
		hosts   string
		comment string
	}{
		{record: true, kind: lineKey, hosts: "indented.example.com", comment: "indented"},
		{record: true, kind: lineKey, hosts: "tabs.example.com", comment: "a comment  of several\twords "},
		{record: true, kind: lineKey, hosts: "return.example.com", comment: "carriage return"},
		{kind: lineBlank},
		{kind: lineKey, marker: markerRevoked, hosts: "*"},
	}
	if len(lines) != len(want) {
		t.Fatalf("parseKnownHosts: got %d lines, want %d", len(lines), len(want))
	}
	for i, line := range lines {
		w := want[i]
		if line.kind != w.kind || line.isRecord() != w.record || line.marker != w.marker || line.hosts != w.hosts || line.comment != w.comment {
			t.Errorf("line %d: got %+v, want the kind %d, the marker %q, the names %q and the comment %q", i+1, line, w.kind, w.marker, w.hosts, w.comment)
		}
		if w.kind == lineKey && line.key != key {
			t.Errorf("line %d: got the key %+v, want the key of the line", i+1, line.key)
		}
	}
	// Every line is kept with its white space.
	if got := string(formatKnownHosts(lines)); got != content+"\n" {
		t.Errorf("formatKnownHosts: got %q, want every line as it stands, %q", got, content+"\n")
	}
	if err := ValidateKnownHosts(content); err != nil {
		t.Errorf("ValidateKnownHosts: got the error %v, want none", err)
	}
}

// Spec: HST-023, HST-026
func TestMerge_Golden(t *testing.T) {
	first, second, fifth := exampleKey(t, 1), exampleKey(t, 2), exampleKey(t, 5)
	tests := []struct {
		name    string
		host    string
		keys    []HostKey
		comment string
		replace bool
		// changed states whether the file differs afterwards.
		changed bool
	}{
		{name: "added_new_host", host: "[2001:db8::30]:2200", keys: []HostKey{fifth, exampleRSAKey(t, 6)}, comment: "db2", changed: true},
		{name: "added_key_that_is_recorded", host: "[203.0.113.10]:2222", keys: []HostKey{second}, comment: "web2"},
		{name: "added_key_under_a_name_in_another_case", host: "WEB1.example.com", keys: []HostKey{first, exampleRSAKey(t, 4)}, comment: "web1"},
		{name: "replaced_keys_of_one_host", host: "web1.example.com", keys: []HostKey{fifth}, comment: "web1", replace: true, changed: true},
		{name: "replaced_one_key_and_kept_one", host: "web1.example.com", keys: []HostKey{first, fifth}, comment: "web1", replace: true, changed: true},
		{name: "replaced_with_the_recorded_keys", host: "[203.0.113.10]:2222", keys: []HostKey{second}, comment: "web2", replace: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			before := parseKnownHosts([]byte(exampleKnownHosts(t)))
			after, changed, err := merge(before, test.host, test.keys, test.comment, test.replace)
			if err != nil {
				t.Fatalf("merge: got the error %v, want none", err)
			}
			if changed != test.changed {
				t.Errorf("merge: got changed %t, want %t", changed, test.changed)
			}
			golden(t, "knownhosts/"+test.name+".golden", formatKnownHosts(after))

			// Every line that is no record of the host is kept, in its place
			// among the others.
			var want, got []string
			for _, line := range before {
				if !line.isRecord() || !strings.EqualFold(line.hosts, test.host) {
					want = append(want, line.text)
				}
			}
			for _, line := range after {
				if !line.isRecord() || !strings.EqualFold(line.hosts, test.host) {
					got = append(got, line.text)
				}
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("lines of other hosts: got\n%s\nwant them unchanged,\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			// The host has exactly the given keys afterwards.
			var held []HostKey
			for _, record := range records(after) {
				if strings.EqualFold(record.Name, test.host) {
					held = append(held, record.Key)
				}
			}
			if len(held) != len(test.keys) {
				t.Errorf("keys of the host: got %d, want %d", len(held), len(test.keys))
			}
			for _, key := range test.keys {
				found := false
				for _, other := range held {
					found = found || other == key
				}
				if !found {
					t.Errorf("keys of the host: got none with the fingerprint %s, want it recorded", key.Fingerprint())
				}
			}
		})
	}

	t.Run("other_keys_are_not_added_to", func(t *testing.T) {
		before := parseKnownHosts([]byte(exampleKnownHosts(t)))
		after, changed, err := merge(before, "web1.example.com", []HostKey{fifth}, "web1", false)
		var conflict *RecordedKeysError
		if !errors.As(err, &conflict) || after != nil || changed {
			t.Fatalf("merge: got %v, changed %t and the error %v, want no lines and a RecordedKeysError", after, changed, err)
		}
		if conflict.Name != "web1.example.com" || len(conflict.Recorded) != 2 || conflict.Recorded[0].Line != 3 || conflict.Recorded[1].Line != 5 || conflict.Recorded[0].Key != first {
			t.Errorf("RecordedKeysError: got %+v, want the two records of web1.example.com in the lines 3 and 5", conflict)
		}
	})
}

// Spec: HST-023
func TestRecordLine(t *testing.T) {
	key := exampleKey(t, 1)
	tests := []struct {
		name    string
		host    string
		comment string
		want    string
	}{
		{name: "port_22", host: "web1.example.com", comment: "web1", want: "web1.example.com ssh-ed25519 " + key.Encoded() + " web1"},
		{name: "another_port", host: "[203.0.113.10]:2222", comment: "web2", want: "[203.0.113.10]:2222 ssh-ed25519 " + key.Encoded() + " web2"},
		{name: "ipv6_with_port", host: "[2001:db8::20]:2222", comment: "db1", want: "[2001:db8::20]:2222 ssh-ed25519 " + key.Encoded() + " db1"},
		{name: "no_comment", host: "web1.example.com", want: "web1.example.com ssh-ed25519 " + key.Encoded()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := recordLine(test.host, key, test.comment)
			if got != test.want {
				t.Errorf("recordLine: got %q, want %q", got, test.want)
			}
			// The line is read as the record that was written.
			line := parseKnownHostsLine(got)
			if !line.isRecord() || line.hosts != test.host || line.key != key || line.comment != test.comment {
				t.Errorf("line read again: got %+v, want a record of %s with the key and the comment %q", line, test.host, test.comment)
			}
		})
	}
}

// Spec: HST-028
func TestParseHostKey(t *testing.T) {
	ed25519 := keyData("ssh-ed25519", pattern(1, 32))
	tests := []struct {
		name    string
		keyType string
		encoded string
		valid   bool
	}{
		{name: "ed25519", keyType: "ssh-ed25519", encoded: ed25519, valid: true},
		{name: "rsa", keyType: "ssh-rsa", encoded: keyData("ssh-rsa", []byte{1, 0, 1}, pattern(1, 257)), valid: true},
		{name: "ecdsa", keyType: "ecdsa-sha2-nistp256", encoded: keyData("ecdsa-sha2-nistp256", []byte("nistp256"), pattern(4, 65)), valid: true},
		{name: "key_of_a_hardware_token", keyType: "sk-ssh-ed25519@openssh.com", encoded: keyData("sk-ssh-ed25519@openssh.com", pattern(1, 32), []byte("ssh:")), valid: true},
		{name: "type_of_another_key", keyType: "ssh-rsa", encoded: ed25519},
		{name: "type_only", keyType: "ssh-ed25519", encoded: keyData("ssh-ed25519")},
		{name: "empty_key", keyType: "ssh-ed25519", encoded: ""},
		{name: "empty_type", keyType: "", encoded: ed25519},
		{name: "type_with_a_space", keyType: "ssh ed25519", encoded: ed25519},
		{name: "not_base64", keyType: "ssh-ed25519", encoded: "not-base64!"},
		{name: "line_feed_in_the_key", keyType: "ssh-ed25519", encoded: ed25519[:20] + "\n" + ed25519[20:]},
		{name: "carriage_return_after_the_key", keyType: "ssh-ed25519", encoded: ed25519 + "\r"},
		{name: "base64_without_padding", keyType: "ssh-ed25519", encoded: strings.TrimRight(keyData("ssh-ed25519", pattern(1, 31)), "=")},
		{name: "key_cut_short", keyType: "ssh-ed25519", encoded: ed25519[:40]},
		{name: "field_longer_than_the_data", keyType: "ssh-ed25519", encoded: base64.StdEncoding.EncodeToString(append([]byte{0, 0, 0, 11}, []byte("ssh-ed25519\x00\x00\x00\x40short")...))},
		{name: "length_cut_short", keyType: "ssh-ed25519", encoded: base64.StdEncoding.EncodeToString(append([]byte{0, 0, 0, 11}, []byte("ssh-ed25519\x00\x00")...))},
		{name: "too_long", keyType: "ssh-rsa", encoded: keyData("ssh-rsa", []byte{1, 0, 1}, pattern(1, maxEncodedKeyLength))},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			key, err := ParseHostKey(test.keyType, test.encoded)
			if (err == nil) != test.valid {
				t.Fatalf("ParseHostKey: got the error %v, want valid %t", err, test.valid)
			}
			if !test.valid {
				if !key.IsZero() {
					t.Errorf("ParseHostKey: got the key %+v with an error, want no key", key)
				}
				return
			}
			if key.Type() != test.keyType || key.Encoded() != test.encoded || key.IsZero() {
				t.Errorf("ParseHostKey: got %+v, want the type %s and the key as given", key, test.keyType)
			}
			blob, err := base64.StdEncoding.DecodeString(test.encoded)
			if err != nil {
				t.Fatalf("decoding the key: %v", err)
			}
			digest := sha256.Sum256(blob)
			want := "SHA256:" + strings.TrimRight(base64.StdEncoding.EncodeToString(digest[:]), "=")
			if key.Fingerprint() != want || len(key.Fingerprint()) != len(fingerprintStart)+fingerprintLength {
				t.Errorf("Fingerprint: got %s, want %s", key.Fingerprint(), want)
			}
		})
	}
}

// Spec: HST-030
func TestParseFingerprint(t *testing.T) {
	key := exampleKey(t, 1)
	other := exampleKey(t, 2)
	tests := []struct {
		name  string
		text  string
		valid bool
	}{
		{name: "sha256", text: key.Fingerprint(), valid: true},
		{name: "md5", text: "MD5:16:27:ac:a5:76:28:2d:36:63:1b:56:4d:eb:df:a6:48"},
		{name: "without_the_name_of_the_hash", text: strings.TrimPrefix(key.Fingerprint(), "SHA256:")},
		{name: "name_of_the_hash_in_lower_case", text: "sha256:" + strings.TrimPrefix(key.Fingerprint(), "SHA256:")},
		{name: "with_padding", text: key.Fingerprint() + "="},
		{name: "one_character_short", text: key.Fingerprint()[:len(key.Fingerprint())-1]},
		{name: "one_character_long", text: key.Fingerprint() + "A"},
		{name: "character_outside_base64", text: "SHA256:" + strings.Repeat("!", 43)},
		{name: "space_at_the_end", text: key.Fingerprint()[:len(key.Fingerprint())-1] + " "},
		{name: "empty", text: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fingerprint, ok := ParseFingerprint(test.text)
			if ok != test.valid {
				t.Fatalf("ParseFingerprint(%q): got %t, want %t", test.text, ok, test.valid)
			}
			if !ok {
				if key.Matches(fingerprint) {
					t.Errorf("Matches: got true for a text that is no fingerprint, want false")
				}
				return
			}
			if fingerprint.String() != test.text || !key.Matches(fingerprint) || other.Matches(fingerprint) {
				t.Errorf("Matches: got %t for the key and %t for another key, want true and false", key.Matches(fingerprint), other.Matches(fingerprint))
			}
		})
	}
	if (HostKey{}).Matches(Fingerprint{}) {
		t.Errorf("Matches of no key and no fingerprint: got true, want false")
	}
}

// Spec: HST-026
func TestKnownHostsLine_Names(t *testing.T) {
	key := exampleKey(t, 1)
	tests := []struct {
		name   string
		hosts  string
		lookup string
		want   bool
	}{
		{name: "equal", hosts: "web1.example.com", lookup: "web1.example.com", want: true},
		{name: "another_name", hosts: "web1.example.com", lookup: "web2.example.com"},
		{name: "longer_name", hosts: "web1.example.com", lookup: "web1.example.com.evil.example"},
		{name: "upper_case_in_the_file", hosts: "Web1.Example.COM", lookup: "web1.example.com", want: true},
		{name: "address_with_port", hosts: "[203.0.113.10]:2222", lookup: "[203.0.113.10]:2222", want: true},
		{name: "address_with_another_port", hosts: "[203.0.113.10]:2222", lookup: "[203.0.113.10]:2200"},
		{name: "address_without_port", hosts: "203.0.113.10", lookup: "[203.0.113.10]:2222"},
		{name: "second_of_two_names", hosts: "alias,web1.example.com", lookup: "web1.example.com", want: true},
		{name: "star", hosts: "*.example.com", lookup: "web1.example.com", want: true},
		{name: "star_for_nothing", hosts: "web1*.example.com", lookup: "web1.example.com", want: true},
		{name: "star_that_does_not_match", hosts: "*.example.org", lookup: "web1.example.com"},
		{name: "two_stars", hosts: "*b1*com", lookup: "web1.example.com", want: true},
		{name: "question_mark", hosts: "web?.example.com", lookup: "web1.example.com", want: true},
		{name: "question_mark_for_nothing", hosts: "web1?.example.com", lookup: "web1.example.com"},
		{name: "every_name", hosts: "*", lookup: "[203.0.113.10]:2222", want: true},
		{name: "excluded", hosts: "*.example.com,!web1.example.com", lookup: "web1.example.com"},
		{name: "excluded_before_the_pattern", hosts: "!web1.example.com,*.example.com", lookup: "web1.example.com"},
		{name: "another_name_excluded", hosts: "*.example.com,!old.example.com", lookup: "web1.example.com", want: true},
		{name: "exclusion_only", hosts: "!old.example.com", lookup: "web1.example.com"},
		{name: "hashed", hosts: hashed("web1.example.com"), lookup: "web1.example.com", want: true},
		{name: "hashed_with_port", hosts: hashed("[203.0.113.10]:2222"), lookup: "[203.0.113.10]:2222", want: true},
		{name: "hashed_name_of_another_host", hosts: hashed("web1.example.com"), lookup: "web2.example.com"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			line := parseKnownHostsLine(recordLine(test.hosts, key, ""))
			if line.kind != lineKey {
				t.Fatalf("line: got the kind %d (%s), want a key line", line.kind, line.problem)
			}
			if got := line.names(test.lookup); got != test.want {
				t.Errorf("names(%q) of %q: got %t, want %t", test.lookup, test.hosts, got, test.want)
			}
		})
	}
	if (knownHostsLine{}).names("") || parseKnownHostsLine("# web1.example.com").names("web1.example.com") {
		t.Errorf("names of a line without a key: got true, want false")
	}
}

// Spec: HST-023
func TestValidLookupName(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{name: "web1.example.com", want: true},
		{name: "203.0.113.10", want: true},
		{name: "2001:db8::20", want: true},
		{name: "[203.0.113.10]:2222", want: true},
		{name: "[2001:db8::20]:2222", want: true},
		{name: "[web1.example.com]:65535", want: true},
		{name: "bastion.example.com_22__10.0.2.15_2222", want: true},
		{name: ""},
		{name: "[203.0.113.10]"},
		{name: "[203.0.113.10]:"},
		{name: "[203.0.113.10]:0"},
		{name: "[203.0.113.10]:65536"},
		{name: "[203.0.113.10]:022"},
		{name: "[203.0.113.10]:22x"},
		{name: "[]:22"},
		{name: "web1.example.com,web2.example.com"},
		{name: "*.example.com"},
		{name: "!web1.example.com"},
		{name: "|1|c2FsdA==|aGFzaA=="},
		{name: "web1 example"},
		{name: "@revoked"},
		{name: "-web1"},
		{name: "web1\n"},
	}
	for _, test := range tests {
		if got := validLookupName(test.name); got != test.want {
			t.Errorf("validLookupName(%q): got %t, want %t", test.name, got, test.want)
		}
	}
}
