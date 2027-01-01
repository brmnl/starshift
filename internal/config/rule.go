package config

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The rules of this file are the patterns that the owning requirements of
// the keys state for a single value: its characters, its length and its
// parts. A rule looks at the text of one value and at nothing else. What a
// requirement states about several values together, such as a name that is
// declared elsewhere or two keys that exclude each other, is no rule of a
// value and belongs to semantic validation.

// The lengths that several rules share.
const (
	maxLabel      = 63
	maxHost       = 253
	maxPort       = 65535
	maxSecretName = 64
)

func isLowerCase(c byte) bool    { return c >= 'a' && c <= 'z' }
func isUpperCase(c byte) bool    { return c >= 'A' && c <= 'Z' }
func isDecimalDigit(c byte) bool { return c >= '0' && c <= '9' }
func isASCIILetter(c byte) bool  { return isLowerCase(c) || isUpperCase(c) }

// isWordByte reports whether c is a letter, a digit or an underscore.
func isWordByte(c byte) bool {
	return isASCIILetter(c) || isDecimalDigit(c) || c == '_'
}

// each reports whether every byte of text is allowed.
func each(text string, allowed func(c byte) bool) bool {
	for i := range len(text) {
		if !allowed(text[i]) {
			return false
		}
	}
	return true
}

// within reports whether the number of bytes of text is from least to
// most.
func within(text string, least, most int) bool {
	return len(text) >= least && len(text) <= most
}

// hasNULOrLineBreak reports whether text holds a NUL character or a line
// break, which no path holds.
func hasNULOrLineBreak(text string) bool {
	return strings.ContainsAny(text, "\x00\n\r")
}

// hasControl reports whether text holds a control character.
func hasControl(text string) bool {
	return strings.ContainsFunc(text, unicode.IsControl)
}

// isPrintable reports whether text consists of printable characters and of
// none of the excluded ones. A space is printable; a line break is not.
func isPrintable(text, excluded string) bool {
	for _, c := range text {
		if !unicode.IsPrint(c) || strings.ContainsRune(excluded, c) {
			return false
		}
	}
	return utf8.ValidString(text)
}

// inRange reports whether text is a decimal integer without leading zeros
// from low to high.
func inRange(text string, low, high int) bool {
	if !isNumber(text) || len(text) > 9 {
		return false
	}
	number, err := strconv.Atoi(text)
	return err == nil && number >= low && number <= high
}

// isPort reports whether text is a port from 1 to 65535.
func isPort(text string) bool {
	return inRange(text, 1, maxPort)
}

// isLabel reports whether text is a name of 1 to most characters from
// lower-case letters, digits and hyphens that starts and ends with a letter
// or a digit.
func isLabel(text string, most int) bool {
	return within(text, 1, most) &&
		each(text, func(c byte) bool { return isLowerCase(c) || isDecimalDigit(c) || c == '-' }) &&
		text[0] != '-' && text[len(text)-1] != '-'
}

// isVariableName reports whether text is the name of an environment
// variable.
func isVariableName(text string) bool {
	return text != "" && nameLength(text) == len(text)
}

// isIdentifier reports whether text has 1 to most characters, starts with
// a character of first and continues with characters of rest.
func isIdentifier(text string, most int, first, rest func(c byte) bool) bool {
	return within(text, 1, most) && first(text[0]) && each(text[1:], rest)
}

// isDockerName reports whether text is a name as Docker takes it for a
// volume or a network.
func isDockerName(text string) bool {
	return text != "" && (isASCIILetter(text[0]) || isDecimalDigit(text[0])) &&
		each(text, func(c byte) bool { return isWordByte(c) || c == '.' || c == '-' })
}

// isHost reports whether text is the address of a server: 1 to 253
// characters from letters, digits, ".", "-", "_" and ":", the first not
// "-".
func isHost(text string) bool {
	return within(text, 1, maxHost) && text[0] != '-' &&
		each(text, func(c byte) bool { return isWordByte(c) || c == '.' || c == '-' || c == ':' })
}

// isUser reports whether text is the name of an account: 1 to 32
// characters from letters, digits, "_", "." and "-", the first a letter, a
// digit or "_".
func isUser(text string) bool {
	return isIdentifier(text, maxName, isWordByte, func(c byte) bool { return isWordByte(c) || c == '.' || c == '-' })
}

// isJump reports whether text is a jump server of the form
// [user@]host[:port], with an IPv6 address in square brackets.
func isJump(text string) bool {
	rest := text
	if at := strings.IndexByte(rest, '@'); at >= 0 {
		if !isUser(rest[:at]) {
			return false
		}
		rest = rest[at+1:]
	}
	if strings.HasPrefix(rest, "[") {
		return isBracketed(rest)
	}
	host, port, hasPort := strings.Cut(rest, ":")
	return isHost(host) && (!hasPort || isPort(port))
}

// isBracketed reports whether text is an IPv6 address in square brackets
// with an optional port.
func isBracketed(text string) bool {
	end := strings.IndexByte(text, ']')
	if !strings.HasPrefix(text, "[") || end < 0 {
		return false
	}
	address, err := netip.ParseAddr(text[1:end])
	if err != nil || !address.Is6() || address.Zone() != "" {
		return false
	}
	rest := text[end+1:]
	return rest == "" || (rest[0] == ':' && isPort(rest[1:]))
}

// isDNSName reports whether text is a DNS name: at most 253 characters,
// labels of 1 to 63 letters, digits and hyphens that are separated by dots,
// no label starting or ending with a hyphen.
func isDNSName(text string) bool {
	if !within(text, 1, maxHost) {
		return false
	}
	for label := range strings.SplitSeq(text, ".") {
		if !within(label, 1, maxLabel) || label[0] == '-' || label[len(label)-1] == '-' ||
			!each(label, func(c byte) bool { return isASCIILetter(c) || isDecimalDigit(c) || c == '-' }) {
			return false
		}
	}
	return true
}

// isAddress reports whether text is an IPv4 or IPv6 address without
// brackets, port, prefix length and zone identifier.
func isAddress(text string) bool {
	address, err := netip.ParseAddr(text)
	return err == nil && address.Zone() == ""
}

// isAddressOrRange reports whether text is an IP address or an address
// range in prefix notation. zeroLength states whether a range with the
// prefix length 0 is one.
func isAddressOrRange(text string, zeroLength bool) bool {
	if isAddress(text) {
		return true
	}
	prefix, err := netip.ParsePrefix(text)
	return err == nil && (zeroLength || prefix.Bits() > 0)
}

// isBindAddress reports whether text is an address on which a port can be
// published: an address that is neither a multicast address nor the IPv4
// broadcast address.
func isBindAddress(text string) bool {
	address, err := netip.ParseAddr(text)
	return err == nil && address.Zone() == "" && !address.IsMulticast() &&
		address != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

// isInternalAddress reports whether text is a loopback address, a private
// IPv4 address, a unique local IPv6 address or a link-local address.
func isInternalAddress(text string) bool {
	address, err := netip.ParseAddr(text)
	if err != nil || address.Zone() != "" {
		return false
	}
	address = address.Unmap()
	return address.IsLoopback() || address.IsPrivate() || address.IsLinkLocalUnicast()
}

// isRegistryAddress reports whether text is the address of a registry: a
// DNS name or an IP address with an optional port, an IPv6 address in
// square brackets.
func isRegistryAddress(text string) bool {
	if strings.HasPrefix(text, "[") {
		return isBracketed(text)
	}
	host, port, hasPort := strings.Cut(text, ":")
	return isDNSName(host) && (!hasPort || isPort(port))
}

// image is what an image reference holds besides its repository.
type image struct {
	tag    bool
	digest bool
	// upper is true when the reference holds an upper-case letter outside
	// its tag and its digest.
	upper bool
}

// parseImage reads an image reference in the syntax of Docker: a
// repository of components that are separated by "/", the first of which
// may be a registry address, optionally followed by ":" and a tag and by
// "@" and a digest.
func parseImage(text string) (image, bool) {
	var parts image
	rest := text
	if at := strings.IndexByte(rest, '@'); at >= 0 {
		if !isDigest(rest[at+1:]) {
			return image{}, false
		}
		parts.digest, rest = true, rest[:at]
	}
	if colon := strings.LastIndexByte(rest, ':'); colon > strings.LastIndexByte(rest, '/') {
		tag := rest[colon+1:]
		if !isIdentifier(tag, 128, isWordByte, func(c byte) bool { return isWordByte(c) || c == '.' || c == '-' }) {
			return image{}, false
		}
		parts.tag, rest = true, rest[:colon]
	}
	if !within(rest, 1, 255) {
		return image{}, false
	}
	components := strings.Split(rest, "/")
	if first := components[0]; len(components) > 1 && (strings.ContainsAny(first, ".:") || first == "localhost") {
		if !isRegistryAddress(first) {
			return image{}, false
		}
		parts.upper = strings.ContainsFunc(first, unicode.IsUpper)
		components = components[1:]
	}
	if !slices.ContainsFunc(components, func(c string) bool { return !isRepositoryComponent(c) }) {
		return parts, true
	}
	return image{}, false
}

// isRepositoryComponent reports whether text is one component of a
// repository: runs of lower-case letters and digits that are separated by
// ".", "_", "__" or hyphens.
func isRepositoryComponent(text string) bool {
	alphanumeric := func(c byte) bool { return isLowerCase(c) || isDecimalDigit(c) }
	if text == "" || !alphanumeric(text[0]) || !alphanumeric(text[len(text)-1]) {
		return false
	}
	for i := 0; i < len(text); {
		if alphanumeric(text[i]) {
			i++
			continue
		}
		end := i
		for end < len(text) && !alphanumeric(text[end]) {
			end++
		}
		separator := text[i:end]
		if separator != "." && separator != "_" && separator != "__" && strings.Trim(separator, "-") != "" {
			return false
		}
		i = end
	}
	return true
}

// isDigest reports whether text is a digest as Docker takes it: the name
// of one of its three algorithms, ":" and the hexadecimal digits of that
// algorithm in lower case.
func isDigest(text string) bool {
	algorithm, hex, _ := strings.Cut(text, ":")
	digits := map[string]int{"sha256": 64, "sha384": 96, "sha512": 128}[algorithm]
	return digits > 0 && len(hex) == digits && each(hex, func(c byte) bool { return isDecimalDigit(c) || (c >= 'a' && c <= 'f') })
}

// isServerPath reports whether text is a path on a server or inside a
// container: absolute, without a ".." component, a NUL character and a line
// break.
func isServerPath(text string) bool {
	return strings.HasPrefix(text, "/") && !hasNULOrLineBreak(text) && !slices.Contains(strings.Split(text, "/"), "..")
}

// isNormalised reports whether text is an absolute path in its shortest
// form: no empty component, no "." and ".." component and no "/" at its
// end.
func isNormalised(text string) bool {
	if text == "/" {
		return true
	}
	if !strings.HasPrefix(text, "/") || hasNULOrLineBreak(text) {
		return false
	}
	for component := range strings.SplitSeq(text[1:], "/") {
		if component == "" || component == "." || component == ".." {
			return false
		}
	}
	return true
}

// isVolumeSource reports whether text is the source of a volume entry: an
// absolute path on the server for a bind mount, or the name of a volume.
func isVolumeSource(text string) bool {
	if strings.HasPrefix(text, "/") {
		return isNormalised(text)
	}
	return isDockerName(text)
}

// isMountTarget reports whether text is the target of a volume entry: an
// absolute, normalised path other than "/".
func isMountTarget(text string) bool {
	return text != "/" && isNormalised(text)
}

// isManagedVolume reports whether text is the name of a managed volume: 1
// to 40 characters from lower-case letters, digits, "-" and "_", the first
// a letter or a digit.
func isManagedVolume(text string) bool {
	alphanumeric := func(c byte) bool { return isLowerCase(c) || isDecimalDigit(c) }
	return isIdentifier(text, 40, alphanumeric, func(c byte) bool { return alphanumeric(c) || c == '-' || c == '_' })
}

// isEntrySource reports whether text is the source of a volume entry in
// its string form: an absolute path on the server for a bind mount, or the
// name of a managed volume. An external volume is declared with a map.
func isEntrySource(text string) bool {
	if strings.HasPrefix(text, "/") {
		return isNormalised(text)
	}
	return isManagedVolume(text)
}

// isVolumeEntry reports whether text is the string form of a volume entry:
// SOURCE:TARGET or SOURCE:TARGET:ACCESS.
func isVolumeEntry(text string) bool {
	fields := strings.Split(text, ":")
	if len(fields) != 2 && len(fields) != 3 {
		return false
	}
	return isEntrySource(fields[0]) && isMountTarget(fields[1]) && (len(fields) == 2 || fields[2] == "ro" || fields[2] == "rw")
}

// isLogSize reports whether text is the largest size of a log file as a
// Docker logging driver takes it: a positive integer followed by k, m or
// g, at least 1m.
func isLogSize(text string) bool {
	if text == "" {
		return false
	}
	number, unit := text[:len(text)-1], text[len(text)-1]
	switch unit {
	case 'k':
		return inRange(number, 1024, 999999999)
	case 'm', 'g':
		return inRange(number, 1, 999999999)
	}
	return false
}

// isSecretTarget reports whether text is the target of a secret file: a
// file name without "/", or an absolute path that does not end with "/".
// No component is "." or "..".
func isSecretTarget(text string) bool {
	if text == "" || hasNULOrLineBreak(text) || strings.HasSuffix(text, "/") {
		return false
	}
	if strings.Contains(text, "/") && !strings.HasPrefix(text, "/") {
		return false
	}
	components := strings.Split(text, "/")
	return !slices.Contains(components, ".") && !slices.Contains(components, "..")
}

// isPathPrefix reports whether text is a path prefix of a route.
func isPathPrefix(text string) bool {
	if !within(text, 2, 255) || text[0] != '/' {
		return false
	}
	for component := range strings.SplitSeq(text[1:], "/") {
		if component == "" || !each(component, func(c byte) bool { return isWordByte(c) || c == '-' || c == '.' || c == '~' }) {
			return false
		}
	}
	return true
}

// isStatus reports whether text is a status code from 100 to 599, or a
// range of two such codes that are joined by "-".
func isStatus(text string) bool {
	low, high, isRange := strings.Cut(text, "-")
	if !inRange(low, 100, 599) {
		return false
	}
	return !isRange || (inRange(high, 100, 599) && low <= high)
}

// isRestartPolicy reports whether text is a restart policy.
func isRestartPolicy(text string) bool {
	switch text {
	case "no", "always", "unless-stopped", "on-failure":
		return true
	}
	attempts, found := strings.CutPrefix(text, "on-failure:")
	return found && inRange(attempts, 1, 100)
}

// isSignal reports whether text is the name of a signal that can stop a
// container.
func isSignal(text string) bool {
	name, found := strings.CutPrefix(text, "SIG")
	return found && name != "" && text != "SIGKILL" && text != "SIGSTOP" &&
		each(name, func(c byte) bool { return isUpperCase(c) || isDecimalDigit(c) || c == '+' || c == '-' })
}

// isProcessorShare reports whether text, a decimal number, is greater than
// zero and has at most two decimal places.
func isProcessorShare(text string) bool {
	_, fraction, _ := strings.Cut(text, ".")
	return !strings.HasPrefix(text, "-") && len(fraction) <= 2 && strings.Trim(text, "0.") != ""
}

// isUserSpec reports whether text names the user of a container process:
// <user> or <user>:<group>, without white space and without an empty part.
func isUserSpec(text string) bool {
	user, group, hasGroup := strings.Cut(text, ":")
	return user != "" && (!hasGroup || group != "") && !strings.Contains(group, ":") && !strings.ContainsFunc(text, unicode.IsSpace)
}

// isPercentage reports whether text is a percentage from 1% to 100%.
func isPercentage(text string) bool {
	number, found := strings.CutSuffix(text, "%")
	return found && inRange(number, 1, 100)
}

// isPassedVariable reports whether text selects variables for a command:
// the name of a variable, or the start of a name followed by "*".
func isPassedVariable(text string) bool {
	return isVariableName(strings.TrimSuffix(text, "*"))
}

// isJSONPointer reports whether text is a JSON Pointer: empty, or
// reference tokens that each start with "/", in which "~" is followed by 0
// or 1.
func isJSONPointer(text string) bool {
	if text != "" && text[0] != '/' {
		return false
	}
	for i := range len(text) {
		if text[i] == '~' && (i+1 == len(text) || (text[i+1] != '0' && text[i+1] != '1')) {
			return false
		}
	}
	return true
}

// isEmailAddress reports whether text has the form of an email address:
// two parts around one "@", without white space and control characters.
func isEmailAddress(text string) bool {
	local, domain, found := strings.Cut(text, "@")
	return found && local != "" && isDNSName(domain) &&
		!strings.ContainsFunc(local, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) || c == '@' })
}

// isHTTPSURL reports whether text has the form of an https URL: the scheme,
// a host and no white space or control character.
func isHTTPSURL(text string) bool {
	rest, found := strings.CutPrefix(text, "https://")
	return found && rest != "" && rest[0] != '/' &&
		!strings.ContainsFunc(rest, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) })
}

// isCacheEntry reports whether text is a cache source or destination in
// the syntax of Buildx whose type, where it names one, is registry, local
// or gha.
func isCacheEntry(text string) bool {
	if text == "" || hasControl(text) {
		return false
	}
	for field := range strings.SplitSeq(text, ",") {
		if kind, found := strings.CutPrefix(field, "type="); found && kind != "registry" && kind != "local" && kind != "gha" {
			return false
		}
	}
	return true
}

// isLoggedHeader reports whether text is the name of a header that an
// access log entry may hold: letters, digits and hyphens, and none of the
// headers that carry credentials.
func isLoggedHeader(text string) bool {
	if text == "" || !each(text, func(c byte) bool { return isASCIILetter(c) || isDecimalDigit(c) || c == '-' }) {
		return false
	}
	for _, never := range []string{"Authorization", "Proxy-Authorization", "Cookie", "Set-Cookie"} {
		if strings.EqualFold(text, never) {
			return false
		}
	}
	return true
}

// The rules, each with what it accepts as the owning requirement states it.

func environmentNames() *rule {
	return &rule{accepted: nameRule, accepts: isName}
}

func serviceNames() *rule {
	return &rule{accepted: nameRule, accepts: isName}
}

func serverNames() *rule {
	return &rule{
		accepted: "1 to 63 characters: lower-case letters, digits and hyphens; the name starts and ends with a letter or a digit",
		accepts:  func(text string) bool { return isLabel(text, maxLabel) },
	}
}

func secretNames() *rule {
	return &rule{
		accepted: "the name of a secret: at most 64 letters, digits and underscores, the first no digit",
		accepts:  func(text string) bool { return isVariableName(text) && len(text) <= maxSecretName },
	}
}

func variableNames() *rule {
	return &rule{accepted: "the name of a variable: letters, digits and underscores, the first no digit", accepts: isVariableName}
}

func passedVariables() *rule {
	return &rule{accepted: "the name of a variable, or the start of a name followed by *", accepts: isPassedVariable}
}

func nonEmpty() *rule {
	return &rule{accepted: "a string that is not empty", accepts: func(text string) bool { return text != "" }}
}

func toolVersions() *rule {
	return &rule{
		accepted: "a version of the form MAJOR.MINOR or MAJOR.MINOR.PATCH",
		accepts:  func(text string) bool { _, ok := parseRelease(text); return ok },
	}
}

func hosts() *rule {
	return &rule{
		accepted: "a host name or an IP address without brackets: 1 to 253 characters from letters, digits, ., -, _ and :, the first not -",
		accepts:  isHost,
	}
}

func users() *rule {
	return &rule{
		accepted: "the name of an account: 1 to 32 characters from letters, digits, _, . and -, the first a letter, a digit or _",
		accepts:  isUser,
	}
}

func jumps() *rule {
	return &rule{
		accepted: "a jump server of the form [user@]host[:port], with an IPv6 address in square brackets and a port from 1 to 65535",
		accepts:  isJump,
	}
}

func repositories() *rule {
	return &rule{
		accepted: "a repository in lower case, without a tag, a digest and a scheme, such as registry.example/team/app",
		accepts: func(text string) bool {
			parts, ok := parseImage(text)
			return ok && !parts.tag && !parts.digest && !parts.upper
		},
	}
}

func images() *rule {
	return &rule{
		accepted: "an image reference such as registry.example/team/app:1.4, with or without a digest",
		accepts:  func(text string) bool { _, ok := parseImage(text); return ok },
	}
}

func pinnedImages() *rule {
	return &rule{
		accepted: "an image reference with a digest, such as registry.example/team/app@sha256:<digest>",
		accepts:  func(text string) bool { parts, ok := parseImage(text); return ok && parts.digest },
	}
}

func registryAddresses() *rule {
	return &rule{
		accepted: "a DNS name or an IP address with an optional port, without a scheme and without a path",
		accepts:  isRegistryAddress,
	}
}

func cacheEntries() *rule {
	return &rule{
		accepted: "a cache entry in the syntax of Buildx of the type registry, local or gha, such as type=registry,ref=registry.example/app:cache",
		accepts:  isCacheEntry,
	}
}

// relativePaths is the rule of a path on the operator machine whose key
// permits no absolute path.
func relativePaths() *rule {
	return &rule{
		accepted: "a relative path with / as the separator, without a NUL character and a line break",
		accepts: func(text string) bool {
			return text != "" && !strings.HasPrefix(text, "/") && !hasNULOrLineBreak(text)
		},
	}
}

// identityFiles is the rule of the path of a private key file.
func identityFiles() *rule {
	return &rule{
		accepted: "an absolute path or a path that starts with ~/, without control characters",
		accepts: func(text string) bool {
			return (strings.HasPrefix(text, "/") || strings.HasPrefix(text, "~/")) && !hasControl(text)
		},
	}
}

// localPaths is the rule of a path on the operator machine whose key
// permits a relative path, an absolute path and a leading "~/".
func localPaths() *rule {
	return &rule{
		accepted: "a path with / as the separator, without a NUL character and a line break",
		accepts:  func(text string) bool { return text != "" && !hasNULOrLineBreak(text) },
	}
}

// serverPaths is the rule of a path on a server or inside a container.
func serverPaths() *rule {
	return &rule{
		accepted: "an absolute path without a .. component, a NUL character and a line break",
		accepts:  isServerPath,
	}
}

func tmpfsPaths() *rule {
	return &rule{
		accepted: "an absolute path other than /, without a .. component, a NUL character and a line break",
		accepts:  func(text string) bool { return text != "/" && isServerPath(text) },
	}
}

func assetPaths() *rule {
	return &rule{
		accepted: "an absolute path other than /, without a . or .. component, a NUL character and a line break",
		accepts: func(text string) bool {
			return text != "/" && isServerPath(text) && !slices.Contains(strings.Split(text, "/"), ".")
		},
	}
}

func mountTargets() *rule {
	return &rule{accepted: "an absolute, normalised path in the container other than /", accepts: isMountTarget}
}

func fileTargets() *rule {
	return &rule{accepted: "an absolute, normalised path in the container", accepts: isNormalised}
}

func secretTargets() *rule {
	return &rule{
		accepted: "a file name without /, or an absolute path that does not end with /; no component is . or ..",
		accepts:  isSecretTarget,
	}
}

func volumeSources() *rule {
	return &rule{
		accepted: "the name of a volume, or an absolute, normalised path on the server for a bind mount",
		accepts:  isVolumeSource,
	}
}

func volumeEntries() *rule {
	return &rule{
		accepted: "SOURCE:TARGET or SOURCE:TARGET:ACCESS: SOURCE is the name of a managed volume or an absolute, normalised path on the server, " +
			"TARGET an absolute, normalised path in the container other than /, and ACCESS ro or rw",
		accepts: isVolumeEntry,
		why:     whyNoVolumeEntry,
	}
}

// whyNoVolumeEntry states what is wrong with the string form of a volume
// entry.
func whyNoVolumeEntry(text string) string {
	fields := strings.Split(text, ":")
	switch {
	case len(fields) == 1:
		return "an entry with a target only would create an anonymous volume, which is not supported"
	case len(fields) > 3:
		return "an entry has at most the three fields SOURCE, TARGET and ACCESS"
	case !isEntrySource(fields[0]) && (strings.HasPrefix(fields[0], ".") || strings.Contains(fields[0], "/")):
		return "a bind mount needs an absolute, normalised path on the server"
	case !isEntrySource(fields[0]):
		return "the source is no name of a managed volume: 1 to 40 characters from lower-case letters, digits, - and _, the first a letter or a digit"
	case !isMountTarget(fields[1]):
		return "the target is no absolute, normalised path in the container other than /"
	default:
		return "the third field " + strconv.Quote(fields[2]) + " is neither ro nor rw"
	}
}

func fileModes() *rule {
	return &rule{
		accepted: "three or four octal digits in quotes, such as \"0440\"",
		accepts: func(text string) bool {
			return within(text, 3, 4) && each(text, func(c byte) bool { return c >= '0' && c <= '7' })
		},
	}
}

func hostLabels() *rule {
	return &rule{
		accepted: "1 to 63 characters: lower-case letters, digits and hyphens, starting and ending with a letter or a digit",
		accepts:  func(text string) bool { return isLabel(text, maxLabel) },
	}
}

func labelKeys() *rule {
	return &rule{
		accepted: "a label key of 1 to 255 characters",
		accepts:  func(text string) bool { n := utf8.RuneCountInString(text); return n >= 1 && n <= 255 },
	}
}

func routeHosts() *rule {
	return &rule{
		accepted: "a DNS name of at most 253 characters, or an IPv4 or IPv6 address without brackets; no port, scheme, path, trailing dot and *",
		accepts:  func(text string) bool { return isAddress(text) || isDNSName(text) },
	}
}

func pathPrefixes() *rule {
	return &rule{
		accepted: "a path prefix of at most 255 characters that starts with /, is not / alone and does not end with /; " +
			"its segments hold letters, digits, -, _, . and ~",
		accepts: isPathPrefix,
	}
}

func snippetNames() *rule {
	return &rule{
		accepted: "the name of a snippet: 1 to 32 lower-case letters, digits and underscores, the first a letter",
		accepts: func(text string) bool {
			return isIdentifier(text, 32, isLowerCase, func(c byte) bool { return isLowerCase(c) || isDecimalDigit(c) || c == '_' })
		},
	}
}

// maxCaddyText is the largest size of Caddyfile text that an operator
// defines.
const maxCaddyText = 16 << 10

// caddyTexts is the rule of Caddyfile text that an operator defines: its
// size and its braces (ING-013).
func caddyTexts() *rule {
	return &rule{
		accepted: "text of at most 16KiB whose braces balance",
		accepts: func(text string) bool {
			_, unbalanced := unbalancedBrace(text)
			return len(text) <= maxCaddyText && !unbalanced
		},
		why: func(text string) string {
			if len(text) > maxCaddyText {
				return "the text is longer than 16KiB"
			}
			if fault, unbalanced := unbalancedBrace(text); unbalanced {
				return fault.String()
			}
			return "the text is not accepted"
		},
	}
}

// generatedOptions returns the global options of the ingress that
// starshift generates. An operator cannot set them.
func generatedOptions() []string {
	return []string{
		"admin", "persist_config", "auto_https", "servers", "metrics", "email", "acme_ca", "acme_ca_root", "acme_dns",
		"default_bind", "http_port", "https_port", "storage", "log", "debug", "grace_period", "shutdown_delay", "on_demand_tls",
	}
}

// generatedOption returns the first word of the first line of text that is
// a global option which starshift generates, or an empty string when no
// line starts with one.
func generatedOption(text string) string {
	for line := range strings.SplitSeq(text, "\n") {
		if words := strings.Fields(line); len(words) > 0 && slices.Contains(generatedOptions(), words[0]) {
			return words[0]
		}
	}
	return ""
}

// globalOptions is the rule of the global options that an operator adds to
// those of the ingress.
func globalOptions() *rule {
	return &rule{
		accepted: "text of at most 16KiB whose braces balance and in which no line starts with one of the options " + list(generatedOptions()),
		accepts: func(text string) bool {
			_, unbalanced := unbalancedBrace(text)
			return len(text) <= maxCaddyText && generatedOption(text) == "" && !unbalanced
		},
		why: func(text string) string {
			if option := generatedOption(text); option != "" {
				return "the option " + option + " is set by starshift"
			}
			if len(text) > maxCaddyText {
				return "the text is longer than 16KiB"
			}
			if fault, unbalanced := unbalancedBrace(text); unbalanced {
				return fault.String()
			}
			return "the text is not accepted"
		},
	}
}

func basicAuthUsers() *rule {
	return &rule{
		accepted: "1 to 64 printable characters without :, spaces and line breaks",
		accepts: func(text string) bool {
			n := utf8.RuneCountInString(text)
			return n >= 1 && n <= 64 && isPrintable(text, ":") && !strings.ContainsFunc(text, unicode.IsSpace)
		},
	}
}

func addressRanges() *rule {
	return &rule{
		accepted: "an IP address or an address range in prefix notation, such as 192.0.2.0/24 or 2001:db8::/32",
		accepts:  func(text string) bool { return isAddressOrRange(text, true) },
	}
}

func trustedProxies() *rule {
	return &rule{
		accepted: "an IP address or an address range in prefix notation with a prefix length above 0, such as 192.0.2.0/24",
		accepts:  func(text string) bool { return isAddressOrRange(text, false) },
	}
}

func bindAddresses() *rule {
	return &rule{
		accepted: "an IPv4 or IPv6 address without brackets, port, prefix length and zone identifier; " +
			"no multicast address and not the IPv4 broadcast address",
		accepts: isBindAddress,
	}
}

func internalAddresses() *rule {
	return &rule{
		accepted: "a loopback address, a private IPv4 address, a unique local IPv6 address or a link-local address",
		accepts:  isInternalAddress,
	}
}

func loggedHeaders() *rule {
	return &rule{
		accepted: "the name of a header: letters, digits and hyphens; Authorization, Proxy-Authorization, Cookie and Set-Cookie are never included",
		accepts:  isLoggedHeader,
	}
}

func headerNames() *rule {
	return &rule{
		accepted: "the name of a request header, without control characters",
		accepts:  func(text string) bool { return text != "" && !hasControl(text) },
	}
}

func headerValues() *rule {
	return &rule{accepted: "a string without control characters", accepts: func(text string) bool { return !hasControl(text) }}
}

func healthPaths() *rule {
	return &rule{
		accepted: "a path with an optional query that starts with / and has at most 1024 characters, without white space and control characters",
		accepts: func(text string) bool {
			return strings.HasPrefix(text, "/") && utf8.RuneCountInString(text) <= 1024 &&
				!strings.ContainsFunc(text, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) })
		},
	}
}

func statuses() *rule {
	return &rule{
		accepted: "a status code from 100 to 599, or a range of two such codes such as \"200-399\"",
		accepts:  isStatus,
	}
}

func signals() *rule {
	return &rule{
		accepted: "the name of a signal such as SIGTERM, SIGINT or SIGQUIT; SIGKILL and SIGSTOP are not accepted",
		accepts:  isSignal,
	}
}

func restartPolicies() *rule {
	return &rule{
		accepted: "one of \"no\", always, unless-stopped, on-failure and on-failure:<n> with <n> from 1 to 100",
		accepts:  isRestartPolicy,
	}
}

func processorShares() *rule {
	return &rule{accepted: "a decimal number greater than 0 with at most two decimal places, such as 1.5", accepts: isProcessorShare}
}

func userSpecs() *rule {
	return &rule{
		accepted: "<user> or <user>:<group>, each part a numeric identifier or a name, without white space",
		accepts:  isUserSpec,
	}
}

func percentages() *rule {
	return &rule{accepted: "a percentage from 1% to 100%", accepts: isPercentage}
}

func hookNames() *rule {
	return &rule{
		accepted: "the name of an entry: at most 63 lower-case letters, digits, underscores and hyphens, the first a letter",
		accepts: func(text string) bool {
			return isIdentifier(text, maxLabel, isLowerCase, func(c byte) bool { return isLowerCase(c) || isDecimalDigit(c) || c == '_' || c == '-' })
		},
	}
}

func aliasNames() *rule {
	return &rule{
		accepted: "the name of an alias: at most 32 lower-case letters, digits and hyphens, the first a letter",
		accepts: func(text string) bool {
			return isIdentifier(text, maxName, isLowerCase, func(c byte) bool { return isLowerCase(c) || isDecimalDigit(c) || c == '-' })
		},
	}
}

func jsonPointers() *rule {
	return &rule{accepted: "a JSON Pointer such as /data/username", accepts: isJSONPointer}
}

func emailAddresses() *rule {
	return &rule{accepted: "an email address", accepts: isEmailAddress}
}

func httpsURLs() *rule {
	return &rule{accepted: "the https URL of an ACME directory", accepts: isHTTPSURL}
}

func dnsProviders() *rule {
	return &rule{
		accepted: "the name of a DNS provider: 1 to 64 lower-case letters, digits and underscores",
		accepts: func(text string) bool {
			return within(text, 1, 64) && each(text, func(c byte) bool { return isLowerCase(c) || isDecimalDigit(c) || c == '_' })
		},
	}
}

func dnsOptionNames() *rule {
	return &rule{
		accepted: "the name of an option: 1 to 64 lower-case letters, digits and underscores, the first a letter",
		accepts: func(text string) bool {
			return isIdentifier(text, 64, isLowerCase, func(c byte) bool { return isLowerCase(c) || isDecimalDigit(c) || c == '_' })
		},
	}
}

func dnsValues() *rule {
	return &rule{
		accepted: "a string of printable characters without a line break, {, }, a backslash, a double quote and a backquote",
		accepts:  func(text string) bool { return isPrintable(text, "{}\\\"`") },
	}
}

func logSizes() *rule {
	return &rule{accepted: "a positive integer followed by k, m or g, at least 1m, such as 20m", accepts: isLogSize}
}

func networkNames() *rule {
	reserved := []string{"bridge", "host", "none", "starshift-edge"}
	return &rule{
		accepted: "the name of a Docker network; " + list(reserved) + " are not accepted",
		accepts:  func(text string) bool { return isDockerName(text) && !slices.Contains(reserved, text) },
	}
}

// among returns the rule of a name from a closed set.
func among(what string, names ...string) *rule {
	return &rule{
		accepted: what + ": " + list(names),
		accepts:  func(text string) bool { return slices.Contains(names, text) },
		known:    names,
	}
}

// hookPoints returns the names of the hook points in the order in which
// they can occur.
func hookPoints() []string {
	return []string{
		"pre-build", "post-build", "pre-deploy", "pre-switch", "pre-batch", "post-batch", "post-deploy", "on-failure", "finally",
	}
}

// defaultCapabilities returns the names of the default set of
// capabilities of Docker.
func defaultCapabilities() []string {
	return []string{
		"AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "MKNOD", "NET_BIND_SERVICE", "NET_RAW",
		"SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT",
	}
}
