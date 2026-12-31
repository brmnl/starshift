package transport

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// FuzzParseEffective gives arbitrary text as the effective configuration
// that the client prints. Every entry that is read stands on a line of
// its own in the text, an address and a port that are read are valid, and
// the entries that count as added never hold the identity file of the
// server or an entry that names no file.
//
// Spec: HST-020
func FuzzParseEffective(f *testing.F) {
	for _, seed := range []string{
		"",
		"host 203.0.113.10\nuser deploy\nhostname 203.0.113.10\nport 2222\nidentityfile /keys/deploy\n",
		"identityfile ~/keys/deploy key 100%%\nidentityfile ~/.ssh/other\nidentityfile none\ncertificatefile ~/.ssh/other-cert.pub\n",
		"identityfile %d/.ssh/tok_%h\nidentityfile /keys/deploy%\ncanonicalizePermittedcnames none\n",
		"IdentityFile /keys/deploy\nidentityfile\nidentityfile \nidentityfile  \n",
		"hostname -oProxyCommand=id\nport 0\nport 99999999999999999999\n",
		"identityfile /keys/deploy\r\nidentityfile /keys/a\x00b",
		"knownhostscommand /bin/prog %H %t\nglobalknownhostsfile ~/g1 %d/g2 ${HOME}/g3 /g/%h rel/g /g space/x\nuserknownhostsfile /home/operator/kh1 /with space/x\n",
		"globalknownhostsfile none\nuserknownhostsfile none\nknownhostscommand none\nKnownHostsCommand NONE \n",
	} {
		f.Add(seed, "/keys/deploy", "/home/operator")
	}
	f.Add("identityfile ~/keys/deploy\nidentityfile /home/operator/keys/deploy\n", "~/keys/deploy", "/home/operator")
	f.Fuzz(func(t *testing.T, output, file, home string) {
		got := parseEffective(output)
		lines := strings.Split(output, "\n")
		for _, entry := range got.identityFiles {
			if entry == "" || !containsLine(lines, keywordIdentityFile, entry) {
				t.Fatalf("parseEffective(%q): got the identity file %q, want a value of a line of the text", output, entry)
			}
		}
		for _, entry := range got.certificateFiles {
			if entry == "" || !containsLine(lines, keywordCertificateFile, entry) {
				t.Fatalf("parseEffective(%q): got the certificate file %q, want a value of a line of the text", output, entry)
			}
		}
		for _, value := range got.userKnownHosts {
			if value == "" || !containsLine(lines, keywordUserKnownHosts, value) {
				t.Fatalf("parseEffective(%q): got the known hosts files of the user %q, want a value of a line of the text", output, value)
			}
		}
		for _, value := range got.globalKnownHosts {
			if value == "" || !containsLine(lines, keywordGlobalKnownHosts, value) {
				t.Fatalf("parseEffective(%q): got the global known hosts files %q, want a value of a line of the text", output, value)
			}
		}
		// A program for known host keys is read exactly when a line names
		// one, so that none is passed over.
		named := slices.ContainsFunc(lines, func(line string) bool {
			first, rest, found := strings.Cut(line, " ")
			return found && strings.ToLower(first) == keywordKnownHostsCommand && rest != "" && !strings.EqualFold(rest, noKnownHosts)
		})
		if got.knownHostsCommand != named {
			t.Fatalf("parseEffective(%q): got a program for known host keys: %t, want %t", output, got.knownHostsCommand, named)
		}
		if got.hostName != "" && !validHost(got.hostName) {
			t.Fatalf("parseEffective(%q): got the address %q, want a valid one or none", output, got.hostName)
		}
		if got.port != "" && strings.Trim(got.port, "0123456789") != "" {
			t.Fatalf("parseEffective(%q): got the port %q, want a number or none", output, got.port)
		}
		added := got.added(file, home)
		if len(added) > len(got.identityFiles)+len(got.certificateFiles) {
			t.Fatalf("added entries of %q: got %d, want at most the entries of the text", output, len(added))
		}
		for _, entry := range added {
			if strings.EqualFold(entry.value, noIdentity) || (!entry.certificate && entry.value == literalPath(file)) {
				t.Fatalf("added entries of %q for %q: got %q, want neither the identity file of the server nor an entry that names no file", output, file, entry.value)
			}
			if text := entry.String(); strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r == 0x7f }) {
				t.Fatalf("added entry %q: got the text %q, want no control character", entry.value, text)
			}
		}
		for _, entry := range got.identityFiles {
			if path, known := entryPath(entry, home); known && !filepath.IsAbs(path) {
				t.Fatalf("entryPath(%q, %q): got %q, want an absolute path or none", entry, home, path)
			}
		}
	})
}

// containsLine reports whether a line holds the keyword, in any case, a
// space and the value.
func containsLine(lines []string, keyword, value string) bool {
	for _, line := range lines {
		if first, rest, found := strings.Cut(line, " "); found && strings.EqualFold(first, keyword) && rest == value {
			return true
		}
	}
	return false
}

// FuzzUnusableIdentity gives arbitrary text as the log of a client whose
// authentication failed. An identity file counts as not usable only when
// the client states so or when its debug lines show that it turned to the
// private key and sent no signature. Such a failure is never retried, and
// its error holds no control character of the text.
//
// Spec: HST-020
func FuzzUnusableIdentity(f *testing.F) {
	for _, seed := range []string{
		"",
		deniedLog,
		authenticatingLog + keyOfferedLog + continueLog + noMethodLog,
		authenticatingLog + keyAcceptedLog + noMethodLog,
		authenticatingLog + keyAcceptedLog + continueLog + noMethodLog,
		authenticatingLog + keyTriedLog + noMethodLog,
		authenticatingLog + keyAcceptedLog + openModeLog + noMethodLog,
		authenticatingLog + keyTriedLog + unreadableLog + noMethodLog,
		authenticatingLog + keyTriedLog + noKeyLog + noMethodLog,
		authenticatingLog + keyTriedLog + notFoundLog + noMethodLog,
		authenticatingLog + keyTriedLog + notSearchLog + noMethodLog,
		"Load key \"/keys/a\": b\": \x1b[31m\x00\r\n",
		"Load key \"\r\nno such identity: \r\nPermissions 9999 for '' are too open.\r\nPermissions 0644\r\n",
		"debug1: No more authentication methods to try.\r\ndebug1: Trying private key: /keys/deploy\r\n",
	} {
		f.Add(seed, false, false)
		f.Add(seed, true, true)
	}
	server := Server{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: "/keys/deploy"}
	f.Fuzz(func(t *testing.T, log string, interactive, agent bool) {
		text := parseClientText([]byte(log))
		got, found := unusableIdentity(text, server, Settings{Profile: ProfileIsolated, Interactive: interactive}, agent)
		_, loaded := text.keyNotLoaded()
		_, missing := text.identityNotFound()
		if found != (loaded || missing || text.notSigned()) {
			t.Fatalf("unusableIdentity(%q): got %t, want it exactly for a message of the client about the file or a private key that made no signature", log, found)
		}
		if !found {
			if got.code != "" || got.identity != nil {
				t.Fatalf("unusableIdentity(%q): got the failure %+v without a finding, want none", log, got)
			}
			return
		}
		if got.code != exit.SSHIdentityUnusable || got.transient || got.reason == "" || got.identity == nil || got.identity.problem == 0 {
			t.Fatalf("unusableIdentity(%q): got %+v, want the code %s with a reason and a problem, never retried", log, got, exit.SSHIdentityUnusable)
		}
		if modes := got.identity.detail; got.identity.problem == identityOpenModes && modes != "" && (len(modes) != 4 || strings.Trim(modes, "01234567") != "") {
			t.Fatalf("unusableIdentity(%q): got the modes %q, want four octal digits or none", log, modes)
		}
		e := got.structured("web1", 1)
		if e.Code != exit.SSHIdentityUnusable || e.Class != exit.Refused || e.Scope.Server != "web1" || e.Message == "" || e.Cause == "" || e.Observed != observedIdentity || len(e.Next) == 0 {
			t.Fatalf("unusableIdentity(%q): got the error %+v, want the code %s with every part", log, e, exit.SSHIdentityUnusable)
		}
		for _, part := range []string{e.Message, e.Cause, e.Next[0].Action} {
			if strings.ContainsFunc(part, func(r rune) bool { return r < ' ' || r == 0x7f }) {
				t.Fatalf("unusableIdentity(%q): got %q in the error, want no control character", log, part)
			}
		}
	})
}
