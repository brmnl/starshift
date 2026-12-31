package transport

import (
	"encoding/base64"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/brmnl/starshift/internal/exit"
)

// fuzzKey returns the key of the fuzz tests, whose bytes are a pattern.
func fuzzKey(f *testing.F) HostKey {
	f.Helper()
	key, err := ParseHostKey("ssh-ed25519", keyData("ssh-ed25519", pattern(1, 32)))
	if err != nil {
		f.Fatalf("ParseHostKey: got the error %v, want none", err)
	}
	return key
}

// FuzzKnownHosts gives arbitrary text as the content of a known hosts
// file and an arbitrary lookup name. Every line is kept as it stands, the
// validation of the variable agrees with the parser, and a key that is
// recorded is read again as the one record of its name.
//
// Spec: HST-023, HST-028
func FuzzKnownHosts(f *testing.F) {
	key := fuzzKey(f)
	record := recordLine("web1.example.com", key, "web1")
	for _, seed := range []struct{ content, name string }{
		{"", "web1.example.com"},
		{record, "web1.example.com"},
		{record + "\n", "WEB1.example.com"},
		{"# comment\n\n" + record + "\r\n" + record, "[203.0.113.10]:2222"},
		{markerRevoked + " " + record + "\n" + markerAuthority + " *.example.com ssh-ed25519 " + key.Encoded() + "\n", "web1.example.com"},
		{recordLine(hashed("web1.example.com"), key, "") + "\n", "web1.example.com"},
		{recordLine("*.example.com,!web1.example.com", key, "") + "\n", "web1.example.com"},
		{"@unknown " + record + "\nweb1 ssh-ed25519\nweb1 ssh-ed25519 AAAA\n|1|x|y ssh-ed25519 " + key.Encoded(), "*"},
		{"web1.example.com\tssh-ed25519\t" + key.Encoded() + "\t tab \x00\n\xff\n", "web1"},
		{"-----BEGIN OPENSSH PRIVATE KEY-----\n", ""},
		{strings.Repeat("*?", 40) + " ssh-ed25519 " + key.Encoded(), strings.Repeat("a", 80)},
	} {
		f.Add(seed.content, seed.name)
	}
	f.Fuzz(func(t *testing.T, content, name string) {
		lines := parseKnownHosts([]byte(content))

		// Every line is written again as it stands.
		want := content
		if content != "" && !strings.HasSuffix(content, "\n") {
			want += "\n"
		}
		if got := string(formatKnownHosts(lines)); got != want {
			t.Fatalf("formatKnownHosts(parseKnownHosts(%q)): got %q, want %q", content, got, want)
		}
		invalid := 0
		for i, line := range lines {
			if strings.Contains(line.text, "\n") {
				t.Fatalf("line %d of %q: got a line break inside the line %q", i+1, content, line.text)
			}
			// The comparison of names ends for every pattern and name.
			named := line.names(name)
			switch line.kind {
			case lineKey:
				if _, ok := ParseFingerprint(line.key.Fingerprint()); !ok || line.key.IsZero() || !validHostsField(line.hosts) {
					t.Fatalf("line %d of %q: got the key %+v under %q, want a key with a fingerprint under a list of names", i+1, content, line.key, line.hosts)
				}
				if line.marker != "" && line.marker != markerAuthority && line.marker != markerRevoked {
					t.Fatalf("line %d of %q: got the marker %q", i+1, content, line.marker)
				}
			case lineInvalid:
				if line.problem == "" || named {
					t.Fatalf("line %d of %q: got an invalid line without its reason, or one that names %q", i+1, content, name)
				}
				if invalid == 0 {
					invalid = i + 1
				}
			case lineBlank:
				if named || line.isRecord() {
					t.Fatalf("line %d of %q: got a line without a key that is a record or names %q", i+1, content, name)
				}
			}
		}

		// The validation of the variable reports the first line that is
		// none of a known hosts file, by its number.
		err := ValidateKnownHosts(content)
		if (err == nil) != (invalid == 0) {
			t.Fatalf("ValidateKnownHosts(%q): got the error %v, want an error exactly for an invalid line; the first is line %d", content, err, invalid)
		}
		if err != nil {
			var e *exit.StructuredError
			if !errors.As(err, &e) || e.Class != exit.Usage || !strings.Contains(e.Message, "line "+strconv.Itoa(invalid)+" ") {
				t.Fatalf("ValidateKnownHosts(%q): got %v, want a usage error that names line %d", content, err, invalid)
			}
		}

		if !validLookupName(name) {
			return
		}
		// A key that replaces the keys of a name is its one record
		// afterwards, and every other line stays.
		after, _, err := merge(lines, name, []HostKey{key}, "web1", true)
		if err != nil {
			t.Fatalf("merge into %q under %q: got the error %v, want none", content, name, err)
		}
		var held []HostKey
		var kept, wantKept []string
		for _, line := range parseKnownHosts(formatKnownHosts(after)) {
			if line.isRecord() && strings.EqualFold(line.hosts, name) {
				held = append(held, line.key)
				continue
			}
			kept = append(kept, line.text)
		}
		for _, line := range lines {
			if !line.isRecord() || !strings.EqualFold(line.hosts, name) {
				wantKept = append(wantKept, line.text)
			}
		}
		if !slices.Equal(held, []HostKey{key}) {
			t.Fatalf("records of %q after the merge into %q: got %d keys, want the one key", name, content, len(held))
		}
		if !slices.Equal(kept, wantKept) {
			t.Fatalf("other lines after the merge into %q: got %q, want %q", content, kept, wantKept)
		}
	})
}

// FuzzParseHostKey gives arbitrary text as a key type and a key. A key
// that is accepted has a fingerprint in the form of OpenSSH, and its text
// is the one form of its data.
//
// Spec: HST-028
func FuzzParseHostKey(f *testing.F) {
	for _, seed := range []struct{ keyType, encoded string }{
		{"ssh-ed25519", keyData("ssh-ed25519", pattern(1, 32))},
		{"ssh-rsa", keyData("ssh-rsa", []byte{1, 0, 1}, pattern(1, 257))},
		{"ssh-rsa", keyData("ssh-ed25519", pattern(1, 32))},
		{"ssh-ed25519", "AAAAC3NzaC1lZDI1NTE5"},
		{"", ""},
		{"ssh-ed25519", "AAAA!"},
		{"ssh-ed25519", "AAAAC3NzaC1lZDI1NTE5\nAAAAIAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8g"},
		{"ssh ed25519", "\x00\xff"},
	} {
		f.Add(seed.keyType, seed.encoded)
	}
	f.Fuzz(func(t *testing.T, keyType, encoded string) {
		key, err := ParseHostKey(keyType, encoded)
		if err != nil {
			if !key.IsZero() {
				t.Fatalf("ParseHostKey(%q, %q): got the key %+v with the error %v", keyType, encoded, key, err)
			}
			return
		}
		fingerprint, ok := ParseFingerprint(key.Fingerprint())
		if !ok || !key.Matches(fingerprint) || key.Type() != keyType || key.Encoded() != encoded {
			t.Fatalf("ParseHostKey(%q, %q): got %+v, want the type and the key as given, with a fingerprint", keyType, encoded, key)
		}
		blob, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || base64.StdEncoding.EncodeToString(blob) != encoded {
			t.Fatalf("ParseHostKey(%q, %q): got a key whose text is not the one form of its data", keyType, encoded)
		}
		// The key is read again from the line that records it.
		line := parseKnownHostsLine(recordLine("web1.example.com", key, "web1"))
		if !line.isRecord() || line.key != key {
			t.Fatalf("line of the key (%q, %q): got %+v, want a record with the key", keyType, encoded, line)
		}
	})
}

// FuzzClientHostKey gives arbitrary text as the log of a client that
// checked a host key. What is read from it is safe to show and to use: a
// fingerprint in its form, a lookup name without a pattern, a port in its
// range.
//
// Spec: HST-025, HST-026
func FuzzClientHostKey(f *testing.F) {
	key := fuzzKey(f)
	for _, seed := range []string{
		"",
		unknownLog(key),
		unknownLogWithUserFile(key),
		changedLog(key, "/project/.starshift/known_hosts", 3),
		revokedLog(key),
		acceptedLog(key, "/project/.starshift/known_hosts", 1),
		fetchLog("/run/user/1000/starshift/A/no-program", "[203.0.113.10]:2222", key),
		noKeyTypeLog,
		"debug1: Server host key: \x1b[31m SHA256:\r\ndebug1: Authenticating to :0 as '\r\nOffending  key in :\r\nHost key for  has changed and you have requested strict checking.\r\n",
		"debug3: subprocess: KnownHostsCommand-HOSTNAME command \"\" running as \r\ndebug1: Found key in :1\r\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, log string) {
		text := parseClientText([]byte(log))
		presented, ok := text.presentedKey()
		if _, valid := ParseFingerprint(presented.Fingerprint); ok != valid || ok != validKeyType(presented.Type) {
			t.Fatalf("presentedKey of %q: got %+v and %t", log, presented, ok)
		}
		host, port := text.endpoint()
		if number, err := strconv.Atoi(port); (host == "") != (port == "") || (host != "" && (!validHost(host) || err != nil || number < 1 || number > maxPort)) {
			t.Fatalf("endpoint of %q: got %q and %q", log, host, port)
		}
		if name, ok := text.changedName(); ok && !validLookupName(name) {
			t.Fatalf("changedName of %q: got %q", log, name)
		}
		places, files := text.offending()
		for _, found := range places {
			if found.line < 1 || !slices.Contains(files, found.file) {
				t.Fatalf("offending of %q: got %+v with the files %q", log, found, files)
			}
		}
		for _, file := range files {
			if !filepath.IsAbs(file) {
				t.Fatalf("offending of %q: got the file %q, want absolute paths only", log, file)
			}
		}
		if fetched, ok := text.fetchedKey(); ok && (fetched.key.IsZero() || !validLookupName(fetched.name) || fetched.key.Fingerprint() != presented.Fingerprint) {
			t.Fatalf("fetchedKey of %q: got %+v", log, fetched)
		}
		if verified, found, ok := text.verifiedKey(); ok && (verified != presented || found.line < 0) {
			t.Fatalf("verifiedKey of %q: got %+v and %+v", log, verified, found)
		}
		// The error of every failure of the host key check has every part
		// and no control character.
		for _, code := range []exit.Code{exit.SSHHostKeyUnknown, exit.SSHHostKeyChanged, exit.SSHHostKeyRevoked} {
			report := &hostKeyReport{profile: ProfileIsolated, presented: presented, host: host, port: port}
			e := failure{code: code, cause: "x", report: report}.structured("web1", 1)
			if e.Message == "" || e.Cause == "" || e.Observed == "" || len(e.Next) == 0 || strings.ContainsFunc(e.Cause, unicode.IsControl) {
				t.Fatalf("error of %s for %q: got %+v", code, log, e)
			}
		}
	})
}
