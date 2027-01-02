package ingress

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/state"
)

// ErrUnreadable is wrapped by the error of a file of the ingress
// configuration that cannot be read as what it is (docs/design/ingress.md,
// section 10).
var ErrUnreadable = errors.New("ingress: the file cannot be read")

// unreadable returns the error of a file that is not what it must be.
func unreadable(file, problem string) error {
	return fmt.Errorf("%w: %s: %s", ErrUnreadable, file, problem)
}

// encode writes a value as a state file is written: one JSON object,
// indented by two spaces and ended by a line feed.
func encode(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Settings is the content of settings.json of a generation: the
// server-level settings and what the ingress container is created from
// (docs/design/ingress.md, sections 2 and 7.1).
type Settings struct {
	Format int `json:"format"`
	// Image is the recorded digest of the image: a reference that names a
	// digest. Every creation and replacement of the ingress container
	// uses it.
	Image string `json:"image"`
	// ImageSetting is the value of ingress.image that fixed the image, or
	// nil where the image follows the line. ImageLine is the line that
	// the image follows then, and zero for a fixed image.
	ImageSetting *string `json:"image_setting"`
	ImageLine    int     `json:"image_line"`
	// ImageReplaced is the reference of the image that the last upgrade
	// replaced, or nil.
	ImageReplaced *string `json:"image_replaced"`
	// Publish, HTTPPort, HTTPSPort, HTTP3 and Bind are the settings of
	// the published ports (ING-005). Addresses holds the addresses of the
	// server that each port is bound to, as Bind gave them on the server
	// at the creation (NET-027).
	Publish   bool     `json:"publish"`
	HTTPPort  int      `json:"http_port"`
	HTTPSPort int      `json:"https_port"`
	HTTP3     bool     `json:"http3"`
	Bind      string   `json:"bind"`
	Addresses []string `json:"addresses"`
	// IPv6 states that the server had IPv6 at the creation: the container
	// then gets the forwarding setting of that family (NET-006).
	IPv6 bool `json:"ipv6"`
	// StopTimeout is the stop timeout of the ingress container, in the
	// form of the configuration.
	StopTimeout string `json:"stop_timeout"`
	// MemLimit is the memory limit in bytes, or zero for none.
	MemLimit int64 `json:"mem_limit"`
	// LogLevel is the level of the messages of the ingress itself.
	LogLevel string `json:"log_level"`
	// LogMaxSize and LogMaxFiles are the settings of the log driver
	// (TLS-030), the first in bytes.
	LogMaxSize  int64 `json:"log_max_size"`
	LogMaxFiles int   `json:"log_max_files"`
	// AccessLog is the setting ingress.access_log (TLS-028): false turns
	// the access log off for every project on the server. Nil, as in the
	// settings of an earlier version, means true.
	AccessLog *bool `json:"access_log"`
	// Limits are the timeouts and the limit for clients (TLS-024). Nil, as in the settings of an earlier
	// version, means the defaults.
	Limits *ClientLimits `json:"client_limits"`
	// Operation is the operation that wrote the settings.
	Operation string `json:"operation"`
}

// Encode returns the content of the file.
func (s Settings) Encode() ([]byte, error) { return encode(s) }

// AccessLogs reports whether the ingress writes access logs (TLS-028).
func (s Settings) AccessLogs() bool { return s.AccessLog == nil || *s.AccessLog }

// limitsRecord is the form of ClientLimits in settings.json: each
// duration as a text, as the stop timeout.
type limitsRecord struct {
	ReadHeader    string `json:"read_header"`
	ReadBodyIdle  string `json:"read_body_idle"`
	WriteIdle     string `json:"write_idle"`
	Idle          string `json:"idle"`
	MaxHeaderSize int64  `json:"max_header_size"`
}

// MarshalJSON writes the limits in the form of settings.json.
func (l ClientLimits) MarshalJSON() ([]byte, error) {
	return json.Marshal(limitsRecord{
		ReadHeader: l.ReadHeader.String(), ReadBodyIdle: l.ReadBodyIdle.String(),
		WriteIdle: l.WriteIdle.String(), Idle: l.Idle.String(), MaxHeaderSize: l.MaxHeaderSize,
	})
}

// UnmarshalJSON reads the limits in the form of settings.json. A duration
// that is missing, malformed or negative is an error, and so is a size
// that is not positive.
func (l *ClientLimits) UnmarshalJSON(data []byte) error {
	var record limitsRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return err
	}
	read := ClientLimits{MaxHeaderSize: record.MaxHeaderSize}
	if read.MaxHeaderSize <= 0 {
		return errors.New("the largest request header is not positive")
	}
	for _, field := range []struct {
		text   string
		target *time.Duration
	}{{record.ReadHeader, &read.ReadHeader}, {record.ReadBodyIdle, &read.ReadBodyIdle}, {record.WriteIdle, &read.WriteIdle}, {record.Idle, &read.Idle}} {
		d, err := time.ParseDuration(field.text)
		if err != nil {
			return err
		}
		if d < 0 {
			return errors.New("a timeout is negative")
		}
		*field.target = d
	}
	*l = read
	return nil
}

// ClientLimits returns the limits for clients (TLS-024).
func (s Settings) ClientLimits() ClientLimits {
	if s.Limits == nil {
		return DefaultLimits()
	}
	return *s.Limits
}

// Stop returns the stop timeout.
func (s Settings) Stop() time.Duration {
	d, err := time.ParseDuration(s.StopTimeout)
	if err != nil {
		return 0
	}
	return d
}

// DecodeSettings reads the content of a settings.json.
func DecodeSettings(file string, data []byte) (Settings, error) {
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, unreadable(file, "is no JSON object of its form")
	}
	_, digest := SplitReference(s.Image)
	switch {
	case s.Format != state.Format:
		return Settings{}, unreadable(file, "has another format than this version reads")
	case digest == "":
		return Settings{}, unreadable(file, "names no image by its digest")
	case s.HTTPPort < 1 || s.HTTPPort > 65535 || s.HTTPSPort < 1 || s.HTTPSPort > 65535:
		return Settings{}, unreadable(file, "names a port outside 1 to 65535")
	case s.Stop() <= 0:
		return Settings{}, unreadable(file, "names no stop timeout")
	}
	return s, nil
}

// SplitReference splits a reference that names a digest into its
// repository, with an optional tag, and the digest. The digest is empty
// for a reference that names none.
func SplitReference(reference string) (repository, digest string) {
	at := strings.LastIndexByte(reference, '@')
	if at <= 0 {
		return reference, ""
	}
	digest = reference[at+1:]
	hexadecimal, found := strings.CutPrefix(digest, "sha256:")
	if !found || len(hexadecimal) != 64 || strings.Trim(hexadecimal, "0123456789abcdef") != "" {
		return reference, ""
	}
	return reference[:at], digest
}

// Route is one route of a service in a site record.
type Route struct {
	Hosts                 []string `json:"hosts"`
	Paths                 []string `json:"paths"`
	StripPrefix           bool     `json:"strip_prefix"`
	Port                  int      `json:"port"`
	TLS                   string   `json:"tls"`
	RedirectToHTTPS       bool     `json:"redirect_to_https"`
	ConnectTimeout        string   `json:"connect_timeout"`
	ResponseHeaderTimeout string   `json:"response_header_timeout"`
	// Snippets and Files are the snippets that the route imports and the
	// delivered files that it names. No version writes an entry yet.
	Snippets []string `json:"snippets"`
	Files    []string `json:"files"`
	// AccessLog is the access log of the host names of the route
	// (TLS-028, TLS-029). The zero value is the default.
	AccessLog AccessLog `json:"access_log"`
}

// AccessLog is what the access log of a host name holds
// (docs/spec/07-tls-and-request-handling.md, TLS-028 and TLS-029).
type AccessLog struct {
	// Off turns the access log of the host name off.
	Off bool `json:"off"`
	// RequestHeaders and ResponseHeaders name the headers that an entry
	// includes.
	RequestHeaders  []string `json:"request_headers"`
	ResponseHeaders []string `json:"response_headers"`
	// MaskClientAddress masks every address field, and RedactQuery writes
	// the path without the query.
	MaskClientAddress bool `json:"mask_client_address"`
	RedactQuery       bool `json:"redact_query"`
}

// Upstream is the member upstream of an entry. The entry names no
// container: the container is the one whose upstream alias the pointer
// file of the service holds. Port is the port of the first route; every
// route states its own.
type Upstream struct {
	Port int `json:"port"`
}

// Entry is what a site record holds for one service.
type Entry struct {
	// Upstream is nil while the service has no current container.
	Upstream *Upstream `json:"upstream"`
	// Replacing marks a service that is being replaced and has no current
	// container, and Stopped one that is stopped on purpose.
	Replacing bool `json:"replacing"`
	Stopped   bool `json:"stopped"`
	// Maintenance is null, or the maintenance state of the service. No
	// version sets it yet; a value that is not null is kept and makes the
	// routes answer 503.
	Maintenance json.RawMessage `json:"maintenance"`
	Routes      []Route         `json:"routes"`
}

// Forwards reports whether the handler of the entry forwards to the
// current container of the service (docs/design/ingress.md, section 9).
func (e Entry) Forwards() bool {
	return e.Upstream != nil && !e.Stopped && !e.InMaintenance()
}

// InMaintenance reports whether the entry holds a maintenance state.
func (e Entry) InMaintenance() bool {
	text := strings.TrimSpace(string(e.Maintenance))
	return text != "" && text != "null"
}

// Site is the site record of one project and environment in a
// generation.
type Site struct {
	Format      int              `json:"format"`
	Project     string           `json:"project"`
	Environment string           `json:"environment"`
	Operation   string           `json:"operation"`
	Network     string           `json:"network"`
	Services    map[string]Entry `json:"services"`
	// SHA256 is the digest of the site file that was generated from the
	// record, in lower-case hexadecimal characters.
	SHA256 string `json:"sha256"`
}

// App returns the name under which the switch module knows the project
// and environment: <project>-<environment>.
func (s Site) App() string { return s.Project + "-" + s.Environment }

// Hosts returns the host names of the routes of the site, in ascending
// order and each once.
func (s Site) Hosts() []string {
	var hosts []string
	for _, entry := range s.Services {
		for _, route := range entry.Routes {
			hosts = append(hosts, route.Hosts...)
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// normal returns the site with no nil list and no nil map, so that two
// sites that state the same are written as the same text.
func (s Site) normal() Site {
	n := s
	n.Services = make(map[string]Entry, len(s.Services))
	for name, entry := range s.Services {
		if !entry.InMaintenance() {
			entry.Maintenance = json.RawMessage("null")
		}
		routes := make([]Route, 0, len(entry.Routes))
		for _, route := range entry.Routes {
			route.Hosts = append([]string{}, route.Hosts...)
			route.Paths = append([]string{}, route.Paths...)
			route.Snippets = append([]string{}, route.Snippets...)
			route.Files = append([]string{}, route.Files...)
			route.AccessLog.RequestHeaders = append([]string{}, route.AccessLog.RequestHeaders...)
			route.AccessLog.ResponseHeaders = append([]string{}, route.AccessLog.ResponseHeaders...)
			routes = append(routes, route)
		}
		entry.Routes = routes
		n.Services[name] = entry
	}
	return n
}

// Encode returns the content of the site record.
func (s Site) Encode() ([]byte, error) { return encode(s.normal()) }

// DecodeSite reads the content of a site record. text is the site file
// of the record: a record whose digest is not that of the file is
// unreadable, as the file is then.
func DecodeSite(file string, data, text []byte) (Site, error) {
	var s Site
	if err := json.Unmarshal(data, &s); err != nil {
		return Site{}, unreadable(file, "is no JSON object of its form")
	}
	switch {
	case s.Format != state.Format:
		return Site{}, unreadable(file, "has another format than this version reads")
	case !state.ValidName(s.Project) || !state.ValidName(s.Environment):
		return Site{}, unreadable(file, "names no project and environment")
	case s.SHA256 != digestOf(text):
		return Site{}, unreadable(file, "does not hold the digest of its site file")
	}
	for name, entry := range s.Services {
		if !state.ValidName(name) {
			return Site{}, unreadable(file, "names a service that has not the form of a name")
		}
		if entry.Upstream != nil && (entry.Upstream.Port < 1 || entry.Upstream.Port > 65535) {
			return Site{}, unreadable(file, "names a port outside 1 to 65535")
		}
	}
	return s.normal(), nil
}

// SameEntry reports whether two entries state the same: the same routes
// and the same state of the service.
func SameEntry(a, b Entry) bool {
	return sameEntries(Site{Services: map[string]Entry{"x": a}}, Site{Services: map[string]Entry{"x": b}})
}

// digestOf returns the SHA-256 digest of a text in hexadecimal
// characters.
func digestOf(text []byte) string {
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

// The kinds and the states of a marker.
const (
	KindReload     = "reload"
	KindContainer  = "container"
	KindDisconnect = "disconnect"

	MarkerStarted  = "started"
	MarkerDone     = "done"
	MarkerRejected = "rejected"
)

// Marker is the content of activation.json: the marker of the last
// activation (docs/design/ingress.md, section 2).
type Marker struct {
	Format    int    `json:"format"`
	Operation string `json:"operation"`
	Kind      string `json:"kind"`
	// Generation is the generation that the activation loads, and
	// Previous the one that was live before it, or nil in a first
	// creation.
	Generation state.Generation  `json:"generation"`
	Previous   *state.Generation `json:"previous"`
	State      string            `json:"state"`
	Written    time.Time         `json:"written"`
}

// Encode returns the content of the marker.
func (m Marker) Encode() ([]byte, error) { return encode(m) }

// DecodeMarker reads the content of a marker.
func DecodeMarker(data []byte) (Marker, error) {
	var m Marker
	if err := json.Unmarshal(data, &m); err != nil {
		return Marker{}, unreadable(state.ActivationFile, "is no JSON object of its form")
	}
	switch {
	case m.Format != state.Format:
		return Marker{}, unreadable(state.ActivationFile, "has another format than this version reads")
	case m.Kind != KindReload && m.Kind != KindContainer && m.Kind != KindDisconnect:
		return Marker{}, unreadable(state.ActivationFile, "names no kind of an activation")
	case m.State != MarkerStarted && m.State != MarkerDone && m.State != MarkerRejected:
		return Marker{}, unreadable(state.ActivationFile, "names no state of an activation")
	case m.Generation == 0 || (m.Previous != nil && *m.Previous == 0):
		return Marker{}, unreadable(state.ActivationFile, "names no generation")
	}
	return m, nil
}

// UpstreamsDir holds the pointer files, below the directory of the
// ingress configuration.
const UpstreamsDir = state.IngressDir + "/upstreams"

// PointerDir returns the directory of the pointer files of a project and
// environment, and PointerFile the pointer file of one of its services.
func PointerDir(namespace state.Namespace) string {
	return UpstreamsDir + "/" + namespace.Project() + "-" + namespace.Environment()
}

// PointerFile returns the pointer file of a service.
func PointerFile(namespace state.Namespace, service string) string {
	return PointerDir(namespace) + "/" + service
}

// maxAlias is the longest upstream alias (NET-012).
const maxAlias = 63

// ValidAlias reports whether a text can be an upstream alias: one DNS
// label of lower-case letters, digits and hyphens.
func ValidAlias(alias string) bool {
	if len(alias) < 1 || len(alias) > maxAlias || alias[0] == '-' || alias[len(alias)-1] == '-' {
		return false
	}
	return strings.Trim(alias, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

// Pointer returns the content of a pointer file that names an upstream
// alias: the alias and one line feed.
func Pointer(alias string) []byte { return []byte(alias + "\n") }

// ParsePointer returns the upstream alias that the content of a pointer
// file holds. A file without the final line feed was cut short and
// counts as damaged, as every file that does not hold exactly one alias.
func ParsePointer(content []byte) (string, bool) {
	alias, found := strings.CutSuffix(string(content), "\n")
	if !found || !ValidAlias(alias) {
		return "", false
	}
	return alias, true
}

// generationOf returns the number of the generation that the text of a
// main file states in its first line.
func generationOf(text []byte) (state.Generation, bool) {
	line, _, _ := strings.Cut(string(text), "\n")
	rest, found := strings.CutPrefix(line, mainHeading)
	if !found {
		return 0, false
	}
	digits, _, _ := strings.Cut(rest, ";")
	var n uint64
	if digits == "" || len(digits) > 18 {
		return 0, false
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + uint64(c-'0')
	}
	if n == 0 {
		return 0, false
	}
	return state.Generation(n), true
}
