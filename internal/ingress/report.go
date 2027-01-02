package ingress

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/size"
	"github.com/brmnl/starshift/internal/state"
)

const (
	// openCertificateChecks is the number of certificate checks that are
	// open at the same time at the ingress of one server.
	openCertificateChecks = 4
	// issuanceErrors is the number of issuance errors that are read for a
	// host name whose certificate is pending.
	issuanceErrors = 3
)

// Difference is one setting of the shared ingress whose configured value
// is not the value in effect (docs/spec/06-ingress.md, ING-011).
type Difference struct {
	// Key is the key below ingress.
	Key string
	// Configured and InEffect are the two values, as the configuration
	// writes them.
	Configured string
	InEffect   string
}

// Setting is one setting of the shared ingress: its key below ingress and
// its value, as a configuration writes it.
type Setting struct {
	Key   string
	Value string
}

// Values returns the settings in effect, in the order of ING-010.
func (s Settings) Values() []Setting {
	fixed := ""
	if s.ImageSetting != nil {
		fixed = *s.ImageSetting
	}
	return Config{
		Image: fixed, Publish: s.Publish, Bind: s.Bind, HTTPPort: s.HTTPPort, HTTPSPort: s.HTTPSPort, HTTP3: s.HTTP3,
		StopTimeout: s.Stop(), MemLimit: s.MemLimit, LogLevel: s.LogLevel, LogMaxSize: s.LogMaxSize, LogMaxFiles: s.LogMaxFiles,
		AccessLog: s.AccessLogs(), Limits: s.ClientLimits(),
	}.Values()
}

// Values returns the settings that a configuration expresses, each unset
// key with its default, in the order of ING-010.
func (c Config) Values() []Setting {
	image := c.Image
	if image == "" {
		image = "the image of the line"
	}
	return []Setting{
		{KeyImage, image},
		{"publish", strconv.FormatBool(c.Publish)},
		{"bind", ordered(c.Bind)},
		{"http_port", strconv.Itoa(c.HTTPPort)},
		{"https_port", strconv.Itoa(c.HTTPSPort)},
		{"http3", strconv.FormatBool(c.HTTP3)},
		{"stop_timeout", duration.Format(c.StopTimeout)},
		{"mem_limit", limit(c.MemLimit)},
		{"log_level", c.LogLevel},
		{"log_max_size", size.Format(c.LogMaxSize)},
		{"log_max_files", strconv.Itoa(c.LogMaxFiles)},
		{"access_log", strconv.FormatBool(c.AccessLog)},
		{"timeouts.read_header", duration.Format(c.Limits.ReadHeader)},
		{"timeouts.read_body_idle", duration.Format(c.Limits.ReadBodyIdle)},
		{"timeouts.write_idle", duration.Format(c.Limits.WriteIdle)},
		{"timeouts.idle", duration.Format(c.Limits.Idle)},
		{"max_header_size", size.Format(c.Limits.MaxHeaderSize)},
	}
}

// Differences compares the settings that a configuration expresses with
// the settings in effect, key by key. A configuration without the key
// ingress expresses none. A server whose image follows the line never
// differs because a newer image exists.
func Differences(config Config, settings Settings) []Difference {
	if !config.Declared {
		return nil
	}
	var found []Difference
	inEffect := settings.Values()
	for i, configured := range config.Values() {
		if configured.Value != inEffect[i].Value {
			found = append(found, Difference{Key: configured.Key, Configured: configured.Value, InEffect: inEffect[i].Value})
		}
	}
	return found
}

// KeyImage is the key of the image below ingress.
const KeyImage = "image"

// ordered returns a list of addresses in ascending order: their order has
// no meaning.
func ordered(bind string) string {
	addresses := strings.Split(bind, ",")
	slices.Sort(addresses)
	return strings.Join(addresses, ", ")
}

// limit returns a limit in bytes, or the word none.
func limit(bytes int64) string {
	if bytes == 0 {
		return "none"
	}
	return size.Format(bytes)
}

// SettingFindings returns the findings of the settings that differ
// (ING-011): one for the image, and one for every other key. They are
// warnings and have no effect on the exit class.
func (s *Server) SettingFindings(differences []Difference) []check.Finding {
	var findings []check.Finding
	var others, configured []string
	for _, d := range differences {
		if d.Key == KeyImage {
			findings = append(findings, check.Finding{
				ID: check.IngImageDiffers, Result: check.Warn, Server: s.Name,
				Observed:    "the ingress of " + s.Name + " uses " + d.InEffect + ", and the configuration names " + d.Configured,
				Expected:    "the image of the configuration",
				Remediation: "run `starshift ingress upgrade`, the one command that changes the image of the ingress",
			})
			continue
		}
		others = append(others, fmt.Sprintf("ingress.%s is %s", d.Key, d.InEffect))
		configured = append(configured, fmt.Sprintf("ingress.%s: %s", d.Key, d.Configured))
	}
	if len(others) > 0 {
		findings = append(findings, check.Finding{
			ID: check.IngSettingsDiffer, Result: check.Warn, Server: s.Name,
			Observed:    "settings of the ingress of " + s.Name + " differ from the configuration: " + strings.Join(others, ", "),
			Expected:    "the settings of the configuration: " + strings.Join(configured, ", "),
			Remediation: "run `starshift ingress setup`; no other command changes the settings of an existing ingress",
		})
	}
	return findings
}

// CertificateState is the state of the certificate of a host name
// (docs/spec/07-tls-and-request-handling.md, TLS-010).
type CertificateState string

// The states of a certificate. CertificateUnknown is that of a host name
// for which the ingress was not asked or did not answer.
const (
	CertificateIssued   CertificateState = "issued"
	CertificatePending  CertificateState = "pending"
	CertificateInternal CertificateState = "internal"
	CertificateNone     CertificateState = "none"
	CertificateUnknown  CertificateState = "unknown"
)

// CertificateOf is the state of the certificate of one host name.
type CertificateOf struct {
	Host  string
	State CertificateState
	// Errors holds the most recent issuance errors of a pending
	// certificate.
	Errors []string
}

// Component is one module of a Caddy program with its version.
type Component struct {
	Name    string
	Version string
}

// Missed is one source of a report that could not be read: its values are
// unknown.
type Missed struct {
	Source string
	Err    error
}

// Upstreamed is the container to which the routes of a service lead: its
// upstream alias, and its name, which is empty where no container with the
// alias exists.
type Upstreamed struct {
	Alias     string
	Container string
}

// Question is what a report is asked about.
type Question struct {
	// Config holds the settings that the configuration expresses.
	Config Config
	// Namespace is the project and environment, and Hosts the host names
	// that the configuration gives it on the server.
	Namespace state.Namespace
	Hosts     []string
	// Repository is the repository of the image of the project.
	Repository string
}

// Report is what "ingress status" shows of the ingress of one server
// (ING-040).
type Report struct {
	Observed

	// Inspected is the ingress container as the engine reports it, or nil.
	Inspected *engine.Container
	// Bindings are its port bindings.
	Bindings []string
	// Program states the version of Caddy and the switch module of a
	// running ingress, and Further the modules that are neither part of the
	// Caddy distribution nor the switch module.
	Program Program
	Further []Component
	// Tag is the precise tag of an image of the project, or empty, and
	// Latest the digest that the tag of the line names now. Latest is empty
	// for a fixed image and where the registry did not answer.
	Tag    string
	Latest string
	// Sites holds the site records of the live generation, and Own that of
	// the project and environment, or nil.
	Sites []Site
	Own   *Site
	// Upstreams holds the current container of each service of Own that
	// forwards, as its pointer file names it.
	Upstreams map[string]Upstreamed
	// Certificates holds the state of the certificate of each host name of
	// Own.
	Certificates []CertificateOf
	// Differences are the settings that differ from the configuration.
	Differences []Difference
	Findings    []check.Finding
	// Missed names what could not be read.
	Missed []Missed
}

// Report observes the ingress for the project and environment. It changes
// nothing and takes no lock. An error means that not even the state of the
// ingress could be read.
func (s *Server) Report(ctx context.Context, asked Question) (Report, error) {
	namespace := asked.Namespace
	observed, err := s.Observe(ctx)
	report := Report{Observed: observed, Upstreams: map[string]Upstreamed{}}
	if err != nil || observed.State == NotInstalled {
		return report, err
	}
	miss := func(source string, err error) {
		if err != nil {
			report.Missed = append(report.Missed, Missed{Source: source, Err: err})
		}
	}
	add := func(err error) bool {
		var finding *FindingError
		if errors.As(err, &finding) {
			report.Findings = append(report.Findings, finding.Finding)
			return true
		}
		return false
	}
	if observed.State == NotRunning {
		add(s.NotRunning(observed.Problem))
	}
	if observed.Container != nil {
		miss("the ingress container", s.reportContainer(ctx, &report))
	}
	if observed.State == Running {
		program, findings, err := s.Inspect(ctx, observed.Container.ID)
		report.Program, report.Findings = program, append(report.Findings, findings...)
		miss("the switch module of the ingress", err)
		report.Further, err = s.further(ctx, observed.Container.ID)
		miss("the modules of the ingress", err)
	}
	if observed.Settings != nil {
		report.Differences = Differences(asked.Config, *observed.Settings)
		report.Findings = append(report.Findings, s.SettingFindings(report.Differences)...)
		s.reportImage(ctx, &report, asked.Repository)
	}
	if observed.Live == 0 {
		return report, nil
	}
	conflicts, err := s.Conflicts(ctx, observed.Live, namespace, asked.Hosts)
	miss("the host names of the other projects", err)
	report.Findings = append(report.Findings, conflicts...)
	miss("the routes of the ingress", s.reportSites(ctx, &report, namespace))
	if report.Own == nil {
		return report, nil
	}
	names, err := s.containers(ctx, namespace)
	miss("the containers of the project", err)
	for _, name := range slices.Sorted(maps.Keys(report.Own.Services)) {
		if !report.Own.Services[name].Forwards() {
			continue
		}
		alias, found, err := s.Pointer(ctx, namespace, name)
		switch {
		case err == nil && !found:
			add(s.PointerUnreadable(PointerFile(namespace, name), name, "does not exist"))
		case err == nil:
			upstream := Upstreamed{Alias: alias}
			if container := report.Own.App() + "-" + alias; slices.Contains(names, container) {
				upstream.Container = container
			}
			report.Upstreams[name] = upstream
		case !add(err):
			miss("the pointer file of the service "+name, err)
		}
	}
	s.reportCertificates(ctx, &report)
	return report, nil
}

// containers returns the names of the containers of a project and
// environment, in any state.
func (s *Server) containers(ctx context.Context, namespace state.Namespace) ([]string, error) {
	requestCtx, cancel := s.deadline(ctx)
	defer cancel()
	listed, err := s.Engine.ContainerList(requestCtx, map[string]string{LabelProject: namespace.Project(), LabelEnvironment: namespace.Environment()})
	names := make([]string, 0, len(listed))
	for _, container := range listed {
		names = append(names, container.Name)
	}
	return names, err
}

// reportContainer reads the ingress container: its start, its restarts and
// its port bindings, which are compared with the settings in effect
// (ING-005, ING-009).
func (s *Server) reportContainer(ctx context.Context, report *Report) error {
	requestCtx, cancel := s.deadline(ctx)
	defer cancel()
	container, err := s.Engine.ContainerInspect(requestCtx, report.Container.ID)
	if err != nil {
		return err
	}
	report.Inspected, report.Bindings = &container, bindings(container.Ports)
	if report.State == Running && report.Settings != nil {
		var finding *FindingError
		if errors.As(s.bound(container, *report.Settings), &finding) {
			report.Findings = append(report.Findings, finding.Finding)
		}
	}
	return nil
}

// reportImage reads the precise tag of the image, and asks the registry
// once which digest the tag of the line names now (ING-002). An image that
// was removed from the server and a registry that does not answer leave
// their values unknown and are no failure.
func (s *Server) reportImage(ctx context.Context, report *Report, project string) {
	settings := *report.Settings
	repository, recorded := SplitReference(settings.Image)
	requestCtx, cancel := s.deadline(ctx)
	defer cancel()
	if image, err := s.Engine.ImageInspect(requestCtx, settings.Image); err == nil && withoutTag(repository) == project {
		report.Tag = image.Labels[labelVersion]
	}
	if settings.ImageSetting != nil || settings.ImageLine == 0 {
		return
	}
	latest, err := s.Latest(ctx, settings.Image, settings.ImageLine)
	if err != nil {
		return
	}
	report.Latest = latest
	if recorded != "" && latest != recorded {
		report.Findings = append(report.Findings, s.updateAvailable(settings, recorded, latest))
	}
}

// labelVersion is the label in which an image of the project states its
// precise tag.
const labelVersion = "org.opencontainers.image.version"

// further returns the modules of the program that are neither part of the
// Caddy distribution nor modules of the switch module (F-363, F-1001).
func (s *Server) further(ctx context.Context, container string) ([]Component, error) {
	listed, err := s.exec(ctx, container, requestTimeout, true, "caddy", "list-modules", "--versions", "--skip-standard")
	switch {
	case err != nil:
		return nil, err
	case listed.code != 0:
		return nil, fmt.Errorf("`caddy list-modules` ended with the status %d: %s", listed.code, lastLine(listed.stderr))
	}
	var found []Component
	for _, line := range strings.Split(string(listed.stdout), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(line, " ") || fields[0] == moduleHandler || fields[0] == moduleAdmin {
			continue
		}
		component := Component{Name: fields[0]}
		if len(fields) > 1 {
			component.Version = fields[1]
		}
		found = append(found, component)
	}
	return found, nil
}

// reportSites reads every site record of the live generation. A record
// that cannot be read is an error, and the others are returned.
func (s *Server) reportSites(ctx context.Context, report *Report, namespace state.Namespace) error {
	names, err := s.Reader.ReadDir(ctx, report.Live.SitesDir())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	}
	slices.Sort(names)
	var problems []error
	for _, name := range names {
		base, isRecord := strings.CutSuffix(name, ".json")
		if !isRecord {
			continue
		}
		file := report.Live.SitesDir() + "/" + name
		record, found, err := s.read(ctx, file)
		if err != nil {
			return err
		}
		text, hasText, err := s.read(ctx, report.Live.SitesDir()+"/"+base+".caddy")
		if err != nil {
			return err
		}
		if !found || !hasText {
			problems = append(problems, unreadable(file, "the site file and its record do not both exist"))
			continue
		}
		site, err := DecodeSite(file, record, text)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		report.Sites = append(report.Sites, site)
		if site.Project == namespace.Project() && site.Environment == namespace.Environment() {
			report.Own = &site
		}
	}
	return errors.Join(problems...)
}

// reportCertificates determines the state of the certificate of each host
// name of the project and environment (TLS-010). Only a running ingress is
// asked.
func (s *Server) reportCertificates(ctx context.Context, report *Report) {
	modes := map[string]string{}
	for _, entry := range report.Own.Services {
		for _, route := range entry.Routes {
			for _, host := range route.Hosts {
				modes[host] = route.TLS
			}
		}
	}
	hosts := slices.Sorted(maps.Keys(modes))
	report.Certificates = make([]CertificateOf, len(hosts))
	problems := make([]error, len(hosts))
	slots := make(chan struct{}, openCertificateChecks)
	var work sync.WaitGroup
	for i, host := range hosts {
		held := &report.Certificates[i]
		held.Host, held.State = host, CertificateUnknown
		switch modes[host] {
		case tlsOff:
			held.State = CertificateNone
			continue
		case tlsInternal:
			held.State = CertificateInternal
			continue
		}
		if report.State != Running {
			continue
		}
		slots <- struct{}{}
		work.Go(func() {
			defer func() { <-slots }()
			present, _, err := s.Certificate(ctx, report.Container.ID, host)
			switch {
			case err != nil:
				problems[i] = err
			case present:
				held.State = CertificateIssued
			default:
				held.State = CertificatePending
				// A log that cannot be read leaves the errors out: the
				// state is established without them.
				held.Errors, _ = s.IssuanceErrors(ctx, report.Container.ID, host, issuanceErrors)
			}
		})
	}
	work.Wait()
	for i, err := range problems {
		if err != nil {
			report.Missed = append(report.Missed, Missed{Source: "the certificate of " + hosts[i], Err: err})
		}
	}
}

// Started returns the time of the last start of the ingress container, or
// the zero time.
func (r Report) Started() time.Time {
	if r.Inspected == nil {
		return time.Time{}
	}
	return r.Inspected.StartedAt
}
