package trafficswitch

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	caddycmd "github.com/caddyserver/caddy/v2/cmd"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"go.uber.org/zap"

	"github.com/brmnl/starshift/caddy/internal/table"
)

const (
	// Version is the version of the module. A tag caddy/v<version> of the
	// repository names it.
	Version = "1.0.0"
	// Line is the line of the module: the first number of its version. It
	// changes only when the interface of the module to starshift changes
	// incompatibly.
	Line = 1

	// DefaultDirectory is the directory of the pointer files where the
	// configuration names none: the folder upstreams of the configuration
	// that the ingress container of starshift mounts.
	DefaultDirectory = "/etc/caddy/upstreams"

	// Placeholder is the name under which the reverse proxy finds the
	// upstream alias of the container that a request was admitted to. An
	// upstream address names it as {starshift.upstream}.
	Placeholder = "starshift.upstream"

	// directive is the name of the handler, of its Caddyfile directive and
	// of the global option of the Caddyfile.
	directive = "starshift"
)

// errNoTarget is the cause of the answer 503 for a service without a current
// target: its pointer file was not read with success since the start.
var errNoTarget = errors.New("the service has no current target")

// errNoReplacer is the cause of the answer 500 for a request without the
// replacer that the HTTP server of Caddy gives every request.
var errNoReplacer = errors.New("the request carries no replacer")

func init() { //nolint:gochecknoinits // Caddy finds a module only when the package registers it while the program starts.
	caddy.RegisterModule(new(Handler))
	caddy.RegisterModule(new(Admin))
	httpcaddyfile.RegisterGlobalOption(directive, parseGlobalOption)
	httpcaddyfile.RegisterHandlerDirective(directive, parseDirective)
	caddycmd.RegisterCommand(probeCommand())
}

// Handler admits the requests of one service. It stands in a route directly
// before the reverse proxy, whose upstream address names the placeholder
// {starshift.upstream}.
type Handler struct {
	// Line is the line of the module that the configuration was written
	// for. A configuration of another line than Line is refused.
	Line int `json:"line,omitempty"`
	// Directory is the directory of the pointer files: an absolute path,
	// and DefaultDirectory when it is empty. All handlers of a process use
	// the same directory.
	Directory string `json:"directory,omitempty"`
	// App is the name of the application of the service: a project and an
	// environment.
	App string `json:"app,omitempty"`
	// Service is the name of the service.
	Service string `json:"service,omitempty"`

	entry    *entry
	detached bool
	logger   *zap.Logger
}

// CaddyModule returns the Caddy module information.
func (*Handler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.handlers.starshift",
		New: func() caddy.Module { return new(Handler) },
	}
}

// Provision takes the entry of the service from the table, or enters it, and
// loads its pointer file. Caddy calls it when it loads a configuration,
// which includes its start. A file that cannot be loaded does not refuse the
// configuration, which serves every service of the server: the service keeps
// its target, or answers 503 when it never had one, and the fault is logged
// and reported by the administration endpoint.
func (h *Handler) Provision(ctx caddy.Context) error {
	h.logger = ctx.Logger()
	if h.Line != Line {
		return fmt.Errorf("starshift: the configuration names line %d of the switch module, and this module is of line %d", h.Line, Line)
	}
	directory := h.Directory
	if directory == "" {
		directory = DefaultDirectory
	}
	found, err := acquire(directory, h.App, h.Service)
	if err != nil {
		return fmt.Errorf("starshift: %w", err)
	}
	h.entry = found
	if found.service.Attach() {
		// The service kept a place for its leases. The handler holds one
		// now.
		if err := release(found.key); err != nil {
			return fmt.Errorf("starshift: %w", err)
		}
	}
	outcome, err := found.load(ctx)
	if err != nil {
		return fmt.Errorf("starshift: load of the pointer file of %s: %w", found.file.Name(), err)
	}
	report(h.logger, found, outcome)
	return nil
}

// Cleanup gives up the place of this handler in the table. Caddy calls it
// when the configuration of the handler is no longer in use, and after a
// Provision that failed. Requests that this handler still serves keep their
// leases, and a service with a lease stays in the table.
func (h *Handler) Cleanup() error {
	if h.entry == nil || h.detached {
		return nil
	}
	h.detached = true
	if h.entry.service.Detach() {
		// The place of the handler is now the place that the service keeps
		// for its leases.
		return nil
	}
	return release(h.entry.key)
}

// ServeHTTP admits the request and holds its lease until the rest of the
// route has returned. The reverse proxy returns when the response was passed
// on to its last byte, when an upgraded connection has closed, or when it
// gave up; it leaves by a panic when the client went away during the
// response. The deferred release covers all of these.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	replacer, ok := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer)
	if !ok {
		return caddyhttp.Error(http.StatusInternalServerError, errNoReplacer)
	}
	lease, admitted := h.entry.service.Admit()
	if !admitted {
		return caddyhttp.Error(http.StatusServiceUnavailable, errNoTarget)
	}
	defer h.release(lease)
	// The reverse proxy evaluates its upstream address with this replacer
	// at every attempt, so every attempt goes to the target of the lease.
	replacer.Set(Placeholder, lease.Upstream())
	return next.ServeHTTP(w, r)
}

// release ends the lease of a request. When it was the last lease of a
// service that no configuration names, the service leaves the table.
func (h *Handler) release(lease table.Lease) {
	if !h.entry.service.Release(lease) {
		return
	}
	if err := release(h.entry.key); err != nil {
		h.logger.Error("service not removed from the table", zap.String("app", h.App), zap.String("service", h.Service), zap.Error(err))
	}
}

// report logs the outcome of the load of a pointer file.
func report(logger *zap.Logger, e *entry, outcome loaded) {
	fields := []zap.Field{zap.String("app", e.key.app), zap.String("service", e.key.service)}
	switch {
	case outcome.fault != nil:
		logger.Error("pointer file not loaded; the target of the service is unchanged",
			append(fields, zap.String("code", outcome.fault.Code), zap.String("detail", outcome.fault.Detail))...)
	case outcome.change.Replaced != nil:
		replaced := outcome.change.Replaced
		logger.Info("traffic switched", append(fields,
			zap.String("upstream", outcome.change.Current.Upstream), zap.String("target", outcome.change.Current.Identity),
			zap.String("replaced_upstream", replaced.Upstream), zap.String("replaced_target", replaced.Identity),
			zap.Int("replaced_leases", replaced.Leases))...)
	default:
		logger.Debug("pointer file loaded", append(fields,
			zap.String("upstream", outcome.change.Current.Upstream), zap.String("target", outcome.change.Current.Identity))...)
	}
}

// settings is the value of the global option of the Caddyfile.
type settings struct {
	line      int
	directory string
}

// parseGlobalOption reads the global option
//
//	starshift {
//		line <number>
//		directory <path>
//	}
//
// The directory may be left out: it is then DefaultDirectory.
func parseGlobalOption(d *caddyfile.Dispenser, existing any) (any, error) {
	d.Next()
	if existing != nil {
		return nil, d.Err("the global option starshift is given more than once")
	}
	if d.NextArg() {
		return nil, d.ArgErr()
	}
	var found settings
	var hasLine bool
	for d.NextBlock(0) {
		name := d.Val()
		var value string
		if !d.AllArgs(&value) {
			return nil, d.ArgErr()
		}
		switch name {
		case "line":
			if hasLine {
				return nil, d.Err("the line is given more than once")
			}
			line, err := parseLine(value)
			if err != nil {
				return nil, d.Err(err.Error())
			}
			found.line, hasLine = line, true
		case "directory":
			if found.directory != "" {
				return nil, d.Err("the directory is given more than once")
			}
			found.directory = value
		default:
			return nil, d.Errf("unknown setting %q of the global option starshift", name)
		}
	}
	if !hasLine {
		return nil, d.Err("the global option starshift names the line of the switch module")
	}
	return found, nil
}

// parseLine reads the number of a line: digits without a sign.
func parseLine(text string) (int, error) {
	line := 0
	if text == "" || len(text) > 4 {
		return 0, errors.New("the line is a number from 1 to 9999")
	}
	for i := range len(text) {
		c := text[i]
		if c < '0' || c > '9' {
			return 0, errors.New("the line is a number from 1 to 9999")
		}
		line = line*10 + int(c-'0')
	}
	if line == 0 {
		return 0, errors.New("the line is a number from 1 to 9999")
	}
	return line, nil
}

// parseDirective reads the directive of a site and gives the handler the
// line and the directory of the global option.
func parseDirective(helper httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	found, ok := helper.Option(directive).(settings)
	if !ok {
		return nil, helper.Err("the global option starshift, which names the line of the switch module, is missing")
	}
	h := &Handler{Line: found.line, Directory: found.directory}
	return h, h.UnmarshalCaddyfile(helper.Dispenser)
}

// UnmarshalCaddyfile reads the directive
//
//	starshift <application> <service>
//
// which names no path: the module forms the name of the pointer file from
// the two names.
func (h *Handler) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next()
	if !d.AllArgs(&h.App, &h.Service) {
		return d.ArgErr()
	}
	if d.NextBlock(0) {
		return d.Err("the directive starshift takes no block")
	}
	return nil
}

// Interface guards.
var (
	_ caddy.Provisioner           = (*Handler)(nil)
	_ caddy.CleanerUpper          = (*Handler)(nil)
	_ caddyhttp.MiddlewareHandler = (*Handler)(nil)
	_ caddyfile.Unmarshaler       = (*Handler)(nil)
)
