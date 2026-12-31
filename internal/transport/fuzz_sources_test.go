package transport

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// FuzzKnownHostsEntries gives arbitrary text as one list of known hosts
// files of the effective configuration that the client prints. A list
// that is read holds only absolute paths without a space and without a
// control character, at most as many as the client accepts, and these
// are exactly the text; "none" alone is the one list without a file.
// Every other text is refused with a reason that is safe to show, and
// nothing of it is read as a file.
//
// Spec: HST-023
func FuzzKnownHostsEntries(f *testing.F) {
	for _, seed := range []string{
		"",
		"none",
		"NONE",
		"/etc/ssh/ssh_known_hosts /etc/ssh/ssh_known_hosts2",
		"/home/operator/.ssh/known_hosts /home/operator/.ssh/known_hosts2",
		// What OpenSSH 10.2 printed for files of the user with "~", tokens
		// and a variable, a relative path and a path with a space.
		"/home/operator/kh1 /home/operator/kh2 /fakehome/kh3 /abs/real.example.com-22-operator-a-alias1-operator-1000-host-host-f0d8442f3afa0eec3430c46a214d5c9de80cdc43-% rel/file /with space/x",
		// What it printed for global files, which it takes as written.
		"~/g1 %d/g2 ${HOME}/g3 /g/%h rel/g /g space/x",
		"/with\"quote/x /back\\slash/y /tab\tin/z /hash#/w",
		"/a  /b",
		"none /a",
		"/a none",
		" /a",
		"/a\x00b /c\xff",
		strings.Repeat("/a ", maxKnownHostsFiles) + "/a",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		entries, reason, ok := knownHostsEntries(value)
		if !ok {
			if entries != nil || reason == "" || !utf8.ValidString(reason) || strings.ContainsFunc(reason, unicode.IsControl) {
				t.Fatalf("knownHostsEntries(%q): got the entries %q and the reason %q, want no entry and a reason without a control character", value, entries, reason)
			}
			return
		}
		if reason != "" {
			t.Fatalf("knownHostsEntries(%q): got the reason %q for a list that was read, want none", value, reason)
		}
		if entries == nil {
			if !strings.EqualFold(value, noKnownHosts) {
				t.Fatalf("knownHostsEntries(%q): got no file, want that for \"none\" alone", value)
			}
			return
		}
		if len(entries) > maxKnownHostsFiles || strings.Join(entries, " ") != value {
			t.Fatalf("knownHostsEntries(%q): got %q, want at most %d entries that are the text", value, entries, maxKnownHostsFiles)
		}
		for _, entry := range entries {
			if !filepath.IsAbs(entry) || !utf8.ValidString(entry) || strings.ContainsFunc(entry, func(r rune) bool { return r == ' ' || unicode.IsControl(r) }) {
				t.Fatalf("knownHostsEntries(%q): got the entry %q, want an absolute path without a space and without a control character", value, entry)
			}
		}
	})
}
