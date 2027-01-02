package engine

import "strings"

// The names of the security features that the checks of a server look for
// by name alone (F-3000, F-3001).
const (
	SecurityAppArmor      = "apparmor"
	SecuritySELinux       = "selinux"
	SecurityRootless      = "rootless"
	SecurityUserNamespace = "userns"
)

// HasSecurityFeature reports whether the daemon lists the security feature
// of that name, with or without further keys.
func (i Info) HasSecurityFeature(name string) bool {
	for _, entry := range i.SecurityOptions {
		if found, ok := securityFeature(entry); ok && found == name {
			return true
		}
	}
	return false
}

// securityFeature returns the value of the key "name" of an entry of
// SecurityOptions, which is a list of key=value pairs separated by commas
// (F-3001). An entry with a part that is no such pair, or without exactly
// one name that is not empty, is malformed and names no feature.
func securityFeature(entry string) (name string, ok bool) {
	for pair := range strings.SplitSeq(entry, ",") {
		key, value, isPair := strings.Cut(pair, "=")
		if !isPair || key == "" {
			return "", false
		}
		if key != "name" {
			continue
		}
		if name != "" || value == "" {
			return "", false
		}
		name = value
	}
	return name, name != ""
}
