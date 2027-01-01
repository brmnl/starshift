package definition

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
)

// Scheme is the version of the hashing scheme that this version of
// starshift computes (docs/spec/04-deployment-and-releases.md, REL-002).
// It changes when the canonical form changes, and with it every hash.
const Scheme = 1

// Hash is a definition hash as it is written: <n>:<hex>.
type Hash struct {
	// Scheme is the version of the hashing scheme, from 1.
	Scheme int
	// Digest is the SHA-256 digest in 64 lower-case hexadecimal
	// characters.
	Digest string
}

// String writes the hash as the label dev.starshift.config-hash holds it.
func (h Hash) String() string {
	return strconv.Itoa(h.Scheme) + ":" + h.Digest
}

// ParseHash reads a definition hash: the version of the scheme in decimal
// digits without a leading zero, a colon, and 64 lower-case hexadecimal
// characters. It reports false for every other text.
func ParseHash(text string) (Hash, bool) {
	scheme, digest, found := strings.Cut(text, ":")
	if !found || scheme == "" || scheme[0] == '0' || len(scheme) > 9 || len(digest) != hex.EncodedLen(sha256.Size) {
		return Hash{}, false
	}
	for i := range len(digest) {
		if c := digest[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return Hash{}, false
		}
	}
	number, err := strconv.Atoi(scheme)
	if err != nil || number < 1 || strconv.Itoa(number) != scheme {
		return Hash{}, false
	}
	return Hash{Scheme: number, Digest: digest}, true
}

// Hash returns the definition hash of the definition in the scheme of
// this version: the SHA-256 digest of its canonical form.
func (d Definition) Hash() string {
	sum := sha256.Sum256(d.Canonical())
	return Hash{Scheme: Scheme, Digest: hex.EncodeToString(sum[:])}.String()
}

// Canonical returns the canonical form of the definition in the scheme of
// this version: the JSON form of its normal form, encoded in the one way
// that the comment of the package states. The result depends on nothing
// but the content of the definition.
func (d Definition) Canonical() []byte {
	var out []byte
	return appendValue(out, d.normal().tree())
}

// object is a JSON object of the canonical form, and list a JSON array.
// A value of the canonical form is one of these, a string, an int64, a
// bool or nil.
type (
	object map[string]any
	list   []any
)

// texts returns a list of strings as a value of the canonical form, and
// nil for a nil list.
func texts(values []string) any {
	if values == nil {
		return nil
	}
	items := make(list, 0, len(values))
	for _, value := range values {
		items = append(items, value)
	}
	return items
}

// pairs returns a map of strings as a value of the canonical form.
func pairs(values map[string]string) object {
	members := make(object, len(values))
	for key, value := range values {
		members[key] = value
	}
	return members
}

// tree returns the definition as a value of the canonical form. Its
// members are those of the JSON form of the definition, which the tags of
// the fields state; a test compares the two.
func (d Definition) tree() object {
	environment := make(list, 0, len(d.Environment))
	for _, variable := range d.Environment {
		environment = append(environment, object{"name": variable.Name, "value": variable.Value, "secret": variable.Secret})
	}
	networks := make(list, 0, len(d.Networks))
	for _, network := range d.Networks {
		networks = append(networks, object{
			"name":             network.Name,
			"aliases":          texts(network.Aliases),
			"gateway_priority": int64(network.GatewayPriority),
		})
	}
	mounts := make(list, 0, len(d.Mounts))
	for _, mount := range d.Mounts {
		mounts = append(mounts, object{
			"type":      mount.Type,
			"source":    mount.Source,
			"target":    mount.Target,
			"read_only": mount.ReadOnly,
			"shared":    mount.Shared,
			"external":  mount.External,
			"size":      mount.Size,
		})
	}
	health := object{
		"command":           texts(d.Health.Command),
		"shell":             d.Health.Shell,
		"disable":           d.Health.Disable,
		"interval":          d.Health.Interval.String(),
		"timeout":           d.Health.Timeout.String(),
		"retries":           int64(d.Health.Retries),
		"start_period":      d.Health.StartPeriod.String(),
		"start_interval":    d.Health.StartInterval.String(),
		"stable_period":     d.Health.StablePeriod.String(),
		"readiness_timeout": d.Health.ReadinessTimeout.String(),
	}
	if probe := d.Health.HTTP; probe != nil {
		health["http"] = object{
			"path":    probe.Path,
			"port":    int64(probe.Port),
			"method":  probe.Method,
			"headers": pairs(probe.Headers),
			"status":  texts(probe.Status),
			"passes":  int64(probe.Passes),
		}
	}
	tree := object{
		"image_digest": d.ImageDigest,
		"entrypoint":   texts(d.Entrypoint),
		"command":      texts(d.Command),
		"working_dir":  d.WorkingDir,
		"environment":  environment,
		"user":         d.User,
		"hostname":     d.Hostname,
		"labels":       pairs(d.Labels),
		"init":         d.Init,
		"health":       health,
		"restart":      object{"policy": d.Restart.Policy, "retries": int64(d.Restart.Retries)},
		"stop":         object{"signal": d.Stop.Signal, "timeout": d.Stop.Timeout.String()},
		"resources": object{
			"memory":     d.Resources.Memory,
			"nano_cpus":  d.Resources.NanoCPUs,
			"pids_limit": d.Resources.PidsLimit,
		},
		"safety": object{
			"no_new_privileges": d.Safety.NoNewPrivileges,
			"cap_drop":          texts(d.Safety.CapDrop),
			"cap_add":           texts(d.Safety.CapAdd),
			"read_only":         d.Safety.ReadOnly,
			"privileged":        d.Safety.Privileged,
			"pid":               d.Safety.PID,
			"exceptions":        texts(d.Safety.Exceptions),
		},
		"logging":  object{"driver": d.Logging.Driver, "options": pairs(d.Logging.Options)},
		"networks": networks,
		"mounts":   mounts,
	}
	// The member is absent from a definition without secret files, as in
	// its JSON form, so that the hash of such a definition stays as it was.
	if len(d.SecretFiles) > 0 {
		files := make(list, 0, len(d.SecretFiles))
		for _, file := range d.SecretFiles {
			files = append(files, object{"secret": file.Secret, "target": file.Target, "mode": file.Mode})
		}
		tree["secret_files"] = files
	}
	return tree
}

// appendValue appends a value of the canonical form to out.
func appendValue(out []byte, value any) []byte {
	switch v := value.(type) {
	case nil:
		return append(out, "null"...)
	case bool:
		return strconv.AppendBool(out, v)
	case int64:
		return strconv.AppendInt(out, v, 10)
	case string:
		return appendString(out, v)
	case list:
		out = append(out, '[')
		for i, item := range v {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendValue(out, item)
		}
		return append(out, ']')
	case object:
		// The members stand in the ascending order of the bytes of their
		// names.
		names := make([]string, 0, len(v))
		for name := range v {
			names = append(names, name)
		}
		slices.Sort(names)
		out = append(out, '{')
		for i, name := range names {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendString(out, name)
			out = append(out, ':')
			out = appendValue(out, v[name])
		}
		return append(out, '}')
	default:
		// tree builds no other value. A value that is no part of the
		// canonical form is written as null, so that the form stays JSON.
		return append(out, "null"...)
	}
}

// appendString appends a string of the canonical form to out: in double
// quotes, a double quote and a backslash with a backslash before them, a
// character below U+0020 as \u00 and two lower-case hexadecimal digits,
// and every other byte as it is.
func appendString(out []byte, text string) []byte {
	const digits = "0123456789abcdef"
	out = append(out, '"')
	for i := range len(text) {
		switch c := text[i]; {
		case c == '"' || c == '\\':
			out = append(out, '\\', c)
		case c < 0x20:
			out = append(out, '\\', 'u', '0', '0', digits[c>>4], digits[c&0xf])
		default:
			out = append(out, c)
		}
	}
	return append(out, '"')
}
