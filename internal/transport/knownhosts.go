package transport

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // OpenSSH hashes the names of a known hosts file with HMAC-SHA1. The hash hides a name from a reader of the file and protects no secret here.
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
)

const (
	// The markers of a line of a known hosts file.
	markerAuthority = "@cert-authority"
	markerRevoked   = "@revoked"

	// hashedStart begins a name that OpenSSH wrote in hashed form: the
	// salt and the HMAC-SHA1 of the name follow, each in base64.
	hashedStart = "|1|"

	// fingerprintStart begins every SHA-256 fingerprint, and
	// fingerprintLength is the number of characters that follow it: the
	// 32 bytes of the digest in base64 without padding.
	fingerprintStart  = "SHA256:"
	fingerprintLength = 43

	// maxKeyTypeLength and maxEncodedKeyLength limit a public key in its
	// text form. An RSA key of 16384 bits takes about 2800 characters.
	maxKeyTypeLength    = 64
	maxEncodedKeyLength = 16 * 1024

	// maxKnownHostsSize is the number of bytes read of a known hosts file.
	// A larger file is refused.
	maxKnownHostsSize = 8 * 1024 * 1024
)

// HostKey is a public host key: its type and the key itself, as a line of
// a known hosts file holds them. The zero value is no key.
type HostKey struct {
	keyType     string
	encoded     string
	fingerprint string
}

// ParseHostKey returns the host key with the given type, for example
// "ssh-ed25519", and the given key in base64. It checks the form of the
// key and not the key itself: the text is base64 with its padding, and
// the data begins with the name of the type and consists of complete
// fields.
func ParseHostKey(keyType, encoded string) (HostKey, error) {
	if !validKeyType(keyType) {
		return HostKey{}, errors.New("the key type is not the name of a key type")
	}
	if encoded == "" || len(encoded) > maxEncodedKeyLength {
		return HostKey{}, errors.New("the key is empty or too long")
	}
	// The decoder skips line breaks, also in its strict form. A key is
	// one field of one line, so a text with a line break is refused.
	if strings.ContainsAny(encoded, "\r\n") {
		return HostKey{}, errors.New("the key is not base64 with its padding")
	}
	blob, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return HostKey{}, errors.New("the key is not base64 with its padding")
	}
	fields, ok := keyFields(blob)
	if !ok || len(fields) < 2 {
		return HostKey{}, errors.New("the key does not consist of complete fields")
	}
	if string(fields[0]) != keyType {
		return HostKey{}, errors.New("the key is of another type than the line states")
	}
	digest := sha256.Sum256(blob)
	return HostKey{
		keyType:     keyType,
		encoded:     encoded,
		fingerprint: fingerprintStart + base64.RawStdEncoding.EncodeToString(digest[:]),
	}, nil
}

// Type returns the type of the key, for example "ssh-ed25519".
func (k HostKey) Type() string {
	return k.keyType
}

// Encoded returns the key in base64, as a known hosts file holds it.
func (k HostKey) Encoded() string {
	return k.encoded
}

// Fingerprint returns the SHA-256 fingerprint of the key in the form of
// OpenSSH: "SHA256:" and 43 characters of base64 without padding.
func (k HostKey) Fingerprint() string {
	return k.fingerprint
}

// IsZero reports whether k is no key.
func (k HostKey) IsZero() bool {
	return k.keyType == ""
}

// Matches reports whether the key has the given fingerprint.
func (k HostKey) Matches(fingerprint Fingerprint) bool {
	return !k.IsZero() && k.fingerprint == fingerprint.text
}

// Fingerprint is a SHA-256 fingerprint of a public key that a person
// gave, for example with the option --fingerprint. The zero value matches
// no key.
type Fingerprint struct {
	text string
}

// ParseFingerprint reads a fingerprint: "SHA256:" followed by 43
// characters of base64 without padding. It reports false for every other
// text, a fingerprint of another hash such as MD5 included.
func ParseFingerprint(text string) (Fingerprint, bool) {
	rest, ok := strings.CutPrefix(text, fingerprintStart)
	if !ok || len(rest) != fingerprintLength {
		return Fingerprint{}, false
	}
	digest, err := base64.RawStdEncoding.Strict().DecodeString(rest)
	if err != nil || len(digest) != sha256.Size {
		return Fingerprint{}, false
	}
	return Fingerprint{text: text}, true
}

// String returns the fingerprint as it was given.
func (f Fingerprint) String() string {
	return f.text
}

// validKeyType reports whether s has the form of the name of a key type:
// letters, digits and the characters '-', '.', '_' and '@'.
func validKeyType(s string) bool {
	if s == "" || len(s) > maxKeyTypeLength {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !isLetter(c) && !isDigit(c) && c != '-' && c != '.' && c != '_' && c != '@' {
			return false
		}
	}
	return true
}

// keyFields splits the data of a public key into its fields. Each field
// has its length in four bytes before it. It reports false when the data
// ends inside a field.
func keyFields(blob []byte) ([][]byte, bool) {
	const lengthSize = 4
	var fields [][]byte
	for len(blob) > 0 {
		if len(blob) < lengthSize {
			return nil, false
		}
		length := binary.BigEndian.Uint32(blob)
		blob = blob[lengthSize:]
		if uint64(length) > uint64(len(blob)) {
			return nil, false
		}
		fields = append(fields, blob[:length])
		blob = blob[length:]
	}
	return fields, true
}

// lineKind states what a line of a known hosts file is.
type lineKind int

const (
	// lineBlank is an empty line or a comment.
	lineBlank lineKind = iota
	// lineKey is a line that holds a key.
	lineKey
	// lineInvalid is a line that is neither.
	lineInvalid
)

// knownHostsLine is one line of a known hosts file.
type knownHostsLine struct {
	// text is the line as the file holds it, without its line break.
	text string
	kind lineKind
	// marker is "@cert-authority", "@revoked" or empty.
	marker string
	// hosts is the field of the names: a list of patterns separated by
	// commas, or one hashed name.
	hosts   string
	key     HostKey
	comment string
	// problem states why a line of the kind lineInvalid is none of a
	// known hosts file.
	problem string
}

// parseKnownHosts splits the content of a known hosts file into its
// lines. Every line is returned, also one that cannot be parsed, so that
// a file can be written again with every line that it held.
func parseKnownHosts(content []byte) []knownHostsLine {
	if len(content) == 0 {
		return nil
	}
	texts := strings.Split(string(content), "\n")
	if texts[len(texts)-1] == "" {
		// The last line ended with a line break.
		texts = texts[:len(texts)-1]
	}
	lines := make([]knownHostsLine, 0, len(texts))
	for _, text := range texts {
		lines = append(lines, parseKnownHostsLine(text))
	}
	return lines
}

// parseKnownHostsLine reads one line by the rules of OpenSSH: an optional
// marker, the names, the key type, the key in base64 and a comment,
// separated by spaces or tabs. A line that begins with '#' is a comment.
func parseKnownHostsLine(text string) knownHostsLine {
	line := knownHostsLine{text: text}
	rest := strings.TrimLeft(strings.TrimSuffix(text, "\r"), " \t")
	if rest == "" || rest[0] == '#' {
		return line
	}
	line.kind = lineInvalid
	if rest[0] == '@' {
		line.marker, rest = nextField(rest)
		if line.marker != markerAuthority && line.marker != markerRevoked {
			line.problem = "the marker is neither @cert-authority nor @revoked"
			return line
		}
	}
	line.hosts, rest = nextField(rest)
	if !validHostsField(line.hosts) {
		line.problem = "the field of the names is missing or is no list of names"
		return line
	}
	keyType, rest := nextField(rest)
	encoded, rest := nextField(rest)
	if keyType == "" || encoded == "" {
		line.problem = "the line does not hold names, a key type and a key"
		return line
	}
	key, err := ParseHostKey(keyType, encoded)
	if err != nil {
		line.problem = err.Error()
		return line
	}
	line.kind = lineKey
	line.key = key
	line.comment = rest
	return line
}

// nextField returns the first field of s, which ends at a space or a tab,
// and the text after the spaces and tabs that follow it.
func nextField(s string) (field, rest string) {
	end := strings.IndexAny(s, " \t")
	if end < 0 {
		return s, ""
	}
	return s[:end], strings.TrimLeft(s[end:], " \t")
}

// validHostsField reports whether s can be the field of the names: a
// hashed name in its form, or a list of patterns none of which is empty.
func validHostsField(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "|") {
		_, _, ok := hashedName(s)
		return ok
	}
	for pattern := range strings.SplitSeq(s, ",") {
		if strings.TrimPrefix(pattern, "!") == "" {
			return false
		}
	}
	return true
}

// hashedName returns the salt and the hash of a name in hashed form.
func hashedName(s string) (salt, hash []byte, ok bool) {
	rest, found := strings.CutPrefix(s, hashedStart)
	if !found {
		return nil, nil, false
	}
	saltText, hashText, found := strings.Cut(rest, "|")
	if !found {
		return nil, nil, false
	}
	salt, err := base64.StdEncoding.DecodeString(saltText)
	if err != nil || len(salt) == 0 {
		return nil, nil, false
	}
	hash, err = base64.StdEncoding.DecodeString(hashText)
	if err != nil || len(hash) != sha1.Size {
		return nil, nil, false
	}
	return salt, hash, true
}

// isRecord reports whether the line is a record of the kind that
// starshift writes: one key under one name in clear text, without a
// marker, a pattern or a negation.
func (l knownHostsLine) isRecord() bool {
	return l.kind == lineKey && l.marker == "" && !strings.HasPrefix(l.hosts, "|") && !strings.ContainsAny(l.hosts, ",*?!")
}

// names reports whether the names of the line hold the lookup name, as
// OpenSSH decides it: a hashed name by its hash, a list of patterns with
// '*' for any sequence of characters, '?' for one character and a leading
// '!' for a pattern that excludes the name. Names are compared without
// regard to case.
func (l knownHostsLine) names(lookup string) bool {
	if l.kind != lineKey {
		return false
	}
	lookup = strings.ToLower(lookup)
	if strings.HasPrefix(l.hosts, "|") {
		salt, hash, ok := hashedName(l.hosts)
		if !ok {
			return false
		}
		mac := hmac.New(sha1.New, salt)
		mac.Write([]byte(lookup))
		return hmac.Equal(mac.Sum(nil), hash)
	}
	named := false
	for pattern := range strings.SplitSeq(strings.ToLower(l.hosts), ",") {
		if excluded, negated := strings.CutPrefix(pattern, "!"); negated {
			if matchPattern(excluded, lookup) {
				return false
			}
			continue
		}
		if matchPattern(pattern, lookup) {
			named = true
		}
	}
	return named
}

// matchPattern reports whether the name matches the pattern, in which '*'
// stands for any sequence of characters and '?' for one character.
func matchPattern(pattern, name string) bool {
	p, n := 0, 0
	// star is the position after the last '*' of the pattern that was
	// passed, and resume the position of the name at which it is tried
	// next.
	star, resume := -1, 0
	for n < len(name) {
		switch {
		case p < len(pattern) && pattern[p] == '*':
			star, resume = p+1, n
			p++
		case p < len(pattern) && (pattern[p] == '?' || pattern[p] == name[n]):
			p++
			n++
		case star >= 0:
			resume++
			p, n = star, resume
		default:
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

// recordLine returns the line that records a key under a lookup name:
// the name in clear text, the key type, the key and the comment.
func recordLine(name string, key HostKey, comment string) string {
	line := name + " " + key.keyType + " " + key.encoded
	if comment != "" {
		line += " " + comment
	}
	return line
}

// formatKnownHosts returns the content of a known hosts file with the
// given lines, each as it stands and each with a line break.
func formatKnownHosts(lines []knownHostsLine) []byte {
	var b bytes.Buffer
	for _, line := range lines {
		b.WriteString(line.text)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// validLookupName reports whether s is a name under which OpenSSH looks
// a host key up, in the forms that starshift records: an address, or
// "[address]:port" for a port other than 22, or the route identifier of a
// hop behind jump servers. An address consists of
// letters, digits and the characters '.', '-', '_' and ':'.
func validLookupName(s string) bool {
	if inner, ok := strings.CutPrefix(s, "["); ok {
		host, port, found := strings.Cut(inner, "]:")
		if !found || !validHost(host) || port == "" || len(port) > 5 || port[0] == '0' {
			return false
		}
		number := 0
		for i := range len(port) {
			if !isDigit(port[i]) {
				return false
			}
			number = number*10 + int(port[i]-'0')
		}
		return number >= 1 && number <= maxPort
	}
	return validHost(s) || validRouteIdentifier(s)
}

// validRouteIdentifier reports whether s has the form of a route
// identifier, the name of the host key of a hop behind jump servers
// (HST-024): lower-case letters, digits and the characters '.', '-' and
// '_', with a separator between two hops.
func validRouteIdentifier(s string) bool {
	const separator = "__"
	// A host and its port for each hop, and the separators between them.
	const longest = (maxJumps+1)*(maxHostLength+len("_65535")+len(separator)) - len(separator)
	if !strings.Contains(s, separator) || len(s) > longest {
		return false
	}
	for i := range len(s) {
		if c := s[i]; !isLower(c) && !isDigit(c) && c != '.' && c != '-' && c != '_' {
			return false
		}
	}
	return true
}
