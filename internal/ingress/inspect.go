package ingress

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/state"
)

// Program holds what Inspect read of the program of a running ingress.
type Program struct {
	// Caddy is the version of Caddy, without a leading "v", or empty
	// where it could not be read.
	Caddy string
	// Module states the line and the version of the switch module. Its
	// line is zero for an ingress without the module.
	Module Module
}

// Inspect reads the Caddy version, the line and the version of the switch
// module of the running ingress, and returns the findings of ING-002 that
// apply: a version of Caddy below the minimum, an ingress without the
// switch module, and a module of a line that this build does not
// support. The module and its line are read from the answer "state"
// (docs/design/ingress.md, section 7.6).
func (s *Server) Inspect(ctx context.Context, container string) (Program, []check.Finding, error) {
	var running Program
	var findings []check.Finding
	remedy := "run `starshift ingress upgrade`, which replaces the image of the ingress"
	version, err := s.exec(ctx, container, requestTimeout, true, "caddy", "version")
	switch {
	case lost(err):
		return running, nil, s.unknown(stepImage, false, err)
	case err == nil && version.code == 0:
		if fields := strings.Fields(string(version.stdout)); len(fields) > 0 {
			running.Caddy = strings.TrimPrefix(fields[0], "v")
		}
	}
	if running.Caddy != "" && older(running.Caddy, MinimumCaddy) {
		findings = append(findings, s.finding(check.IngVersionBelowMinimum,
			"the ingress of "+s.Name+" runs Caddy "+running.Caddy,
			"Caddy "+MinimumCaddy+" or later", remedy).Finding)
	}
	answer, err := s.State(ctx, container)
	switch {
	case lost(err):
		return running, nil, s.unknown(stepImage, false, err)
	case errors.Is(err, errNoModule):
		findings = append(findings, s.finding(check.IngModuleMissing,
			"the ingress of "+s.Name+" holds no switch module: it serves no request of the module",
			"the switch module of starshift, which makes the traffic switch; there is no other mechanism",
			remedy+", or fix an image with the switch module with the key ingress.image, built by the recipe of the documentation").Finding)
		return running, findings, nil
	case err != nil:
		return running, nil, fmt.Errorf("the switch module of the ingress of %s could not be read: %w", s.Name, err)
	}
	running.Module = answer.Module
	if !slices.Contains(Lines(), answer.Module.Line) {
		findings = append(findings, s.finding(check.IngModuleIncompatible,
			fmt.Sprintf("the switch module of the ingress of %s is of the line %d, and this build of starshift supports the lines %s", s.Name, answer.Module.Line, lines()),
			"a switch module of the line "+lines(),
			remedy+" where a supported line is newer; otherwise use a version of starshift that supports the line of the server").Finding)
	}
	return running, findings, nil
}

// Kernel returns the finding of a kernel that does not provide the
// setting net.ipv4.tcp_migrate_req, which the ingress container is
// created with (ING-008): the setting exists from Linux 5.14 on
// (F-1005). version is the kernel version that the engine reports. A
// version that cannot be read gives no finding: the start of the
// container then shows a kernel without the setting.
func (s *Server) Kernel(version string) []check.Finding {
	fields := strings.FieldsFunc(version, func(r rune) bool { return r < '0' || r > '9' })
	if len(fields) < 2 {
		return nil
	}
	major, errMajor := strconv.Atoi(fields[0])
	minor, errMinor := strconv.Atoi(fields[1])
	if errMajor != nil || errMinor != nil || major > 5 || (major == 5 && minor >= 14) {
		return nil
	}
	return []check.Finding{s.finding(check.IngKernelSettingMissing,
		"the kernel "+version+" of "+s.Name+" does not provide the setting "+sysctlMigrate,
		"a kernel that provides the setting, which is Linux 5.14 or later",
		"use a server with a later kernel; the ingress container is never created without the setting").Finding}
}

// Conflicts compares host names with the host names of every other
// project and environment in a generation, and returns one finding
// ing.host_conflict for each that another one has (ING-025). It changes
// nothing.
func (s *Server) Conflicts(ctx context.Context, generation state.Generation, namespace state.Namespace, hosts []string) ([]check.Finding, error) {
	if generation == 0 || len(hosts) == 0 {
		return nil, nil
	}
	names, err := s.Reader.ReadDir(ctx, generation.SitesDir())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	}
	own := namespace.Project() + "-" + namespace.Environment()
	var findings []check.Finding
	for _, name := range names {
		base, isRecord := strings.CutSuffix(name, ".json")
		if !isRecord || base == own {
			continue
		}
		record, found, err := s.read(ctx, generation.SitesDir()+"/"+name)
		if err != nil {
			return nil, err
		}
		text, hasText, err := s.read(ctx, generation.SitesDir()+"/"+base+".caddy")
		if err != nil {
			return nil, err
		}
		if !found || !hasText {
			continue
		}
		other, err := DecodeSite(name, record, text)
		if err != nil {
			continue
		}
		for _, host := range other.Hosts() {
			if slices.Contains(hosts, host) {
				findings = append(findings, s.finding(check.IngHostConflict,
					fmt.Sprintf("the host name %s is a host name of %s %s on %s", host, other.Project, other.Environment, s.Name),
					"a host name that no other project and environment has on the server",
					"use another host name, or remove the route from the other project and environment and deploy it first").Finding)
			}
		}
	}
	return findings, nil
}

// Notice returns the finding ing.image_update_available for a server
// whose image follows a line, when the tag of the line names another
// digest than the recorded one (ING-002). It asks the registry once
// through the Docker Engine of the server, waits at most 10s and pulls
// nothing. It returns nil for a fixed image, for an equal digest and for
// a question that was not answered: the finding and an unanswered
// question never fail, block or repeat a command.
func (s *Server) Notice(ctx context.Context, settings Settings) *check.Finding {
	if settings.ImageSetting != nil || settings.ImageLine == 0 {
		return nil
	}
	_, recorded := SplitReference(settings.Image)
	latest, err := s.Latest(ctx, settings.Image, settings.ImageLine)
	if err != nil || recorded == "" || latest == recorded {
		return nil
	}
	finding := s.updateAvailable(settings, recorded, latest)
	return &finding
}

// updateAvailable returns the notice of a newer image of the line.
func (s *Server) updateAvailable(settings Settings, recorded, latest string) check.Finding {
	return check.Finding{
		ID: check.IngImageUpdateAvailable, Result: check.Pass, Server: s.Name,
		Observed:    fmt.Sprintf("a newer image of the ingress exists for %s: the tag %s names %s, and the server runs the recorded %s", s.Name, LineTag(settings.ImageLine), latest, recorded),
		Expected:    "the image that the tag of the line names",
		Remediation: "apply it with `starshift ingress upgrade`; no other command changes the image of the ingress",
	}
}
