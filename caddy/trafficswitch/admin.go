package trafficswitch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
	"go.uber.org/zap"

	"github.com/brmnl/starshift/caddy/internal/pointer"
	"github.com/brmnl/starshift/caddy/internal/table"
)

const (
	// The paths of the module on the administration endpoint.
	pathLoad  = "/starshift/load"
	pathIdle  = "/starshift/idle"
	pathState = "/starshift/state"

	// MaxWait is the longest wait of one request "idle". At a reload Caddy
	// gives the requests of the earlier administration server 10 seconds to
	// end; no request to the module lasts as long.
	MaxWait = 5 * time.Second
	// maxBody is the largest body of a request "load" in bytes. The module
	// uses no body; a client may have to send one with a POST request.
	maxBody = 1024
)

// The codes of the errors of the requests. The codes of a pointer file are
// those of the package pointer. They do not change within a line of the
// module.
const (
	codeMethod         = "method_not_allowed"
	codeParameter      = "parameter_unknown"
	codeRepeated       = "parameter_repeated"
	codeApp            = "app_invalid"
	codeService        = "service_invalid"
	codeTarget         = "target_invalid"
	codeWait           = "wait_invalid"
	codeBody           = "body_unreadable"
	codeBodySize       = "body_too_large"
	codeUnknownService = "service_unknown"
	codeInterrupted    = "interrupted"
)

// The query parameters of the requests.
const (
	parameterApp     = "app"
	parameterService = "service"
	parameterTarget  = "target"
	parameterWait    = "wait"
)

// Admin serves the requests of starshift to the module on the
// administration endpoint of Caddy: "load", "idle" and "state". They are
// served on no other listener.
type Admin struct {
	logger *zap.Logger
}

// CaddyModule returns the Caddy module information.
func (*Admin) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "admin.api.starshift",
		New: func() caddy.Module { return new(Admin) },
	}
}

// Provision takes the logger of the module. Caddy calls it before it asks
// for the routes.
func (a *Admin) Provision(ctx caddy.Context) error {
	a.logger = ctx.Logger()
	return nil
}

// Routes returns the routes of the module on the administration endpoint.
// The package comment states the requests and their answers.
func (a *Admin) Routes() []caddy.AdminRoute {
	return []caddy.AdminRoute{
		{Pattern: pathLoad, Handler: caddy.AdminHandlerFunc(a.serveLoad)},
		{Pattern: pathIdle, Handler: caddy.AdminHandlerFunc(a.serveIdle)},
		{Pattern: pathState, Handler: caddy.AdminHandlerFunc(a.serveState)},
	}
}

// moduleInfo is the member "module" of every answer.
type moduleInfo struct {
	Line    int    `json:"line"`
	Version string `json:"version"`
}

// targetInfo describes a target in an answer.
type targetInfo struct {
	ID       string `json:"id"`
	Upstream string `json:"upstream"`
	Leases   int    `json:"leases"`
}

// faultInfo describes an error of a request or the fault of a pointer file.
type faultInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// errorAnswer is the answer to a request that failed.
type errorAnswer struct {
	Module moduleInfo `json:"module"`
	Error  faultInfo  `json:"error"`
}

// loadAnswer is the answer to "load".
type loadAnswer struct {
	Module   moduleInfo   `json:"module"`
	App      string       `json:"app"`
	Service  string       `json:"service"`
	Current  targetInfo   `json:"current"`
	Replaced *targetInfo  `json:"replaced"`
	Draining []targetInfo `json:"draining"`
}

// idleAnswer is the answer to "idle".
type idleAnswer struct {
	Module  moduleInfo `json:"module"`
	App     string     `json:"app"`
	Service string     `json:"service"`
	Target  string     `json:"target"`
	Known   bool       `json:"known"`
	Current bool       `json:"current"`
	Idle    bool       `json:"idle"`
	Leases  int        `json:"leases"`
}

// serviceInfo describes a service in the answer to "state".
type serviceInfo struct {
	App      string       `json:"app"`
	Service  string       `json:"service"`
	File     string       `json:"file"`
	Current  *targetInfo  `json:"current"`
	Draining []targetInfo `json:"draining"`
	Fault    *faultInfo   `json:"fault"`
}

// stateAnswer is the answer to "state".
type stateAnswer struct {
	Module    moduleInfo    `json:"module"`
	Instance  string        `json:"instance"`
	Directory string        `json:"directory"`
	Services  []serviceInfo `json:"services"`
}

// failure is an error of a request, with its status.
type failure struct {
	status int
	fault  faultInfo
}

// thisModule returns the member "module" of an answer.
func thisModule() moduleInfo {
	return moduleInfo{Line: Line, Version: Version}
}

// targetOf converts the description of a target.
func targetOf(t table.Target) targetInfo {
	return targetInfo{ID: t.Identity, Upstream: t.Upstream, Leases: t.Leases}
}

// targetsOf converts the descriptions of targets. The result is never nil,
// so that it is written as a list.
func targetsOf(targets []table.Target) []targetInfo {
	converted := make([]targetInfo, 0, len(targets))
	for _, t := range targets {
		converted = append(converted, targetOf(t))
	}
	return converted
}

// serveLoad serves POST /starshift/load.
func (a *Admin) serveLoad(w http.ResponseWriter, r *http.Request) error {
	if problem := method(w, r, http.MethodPost); problem != nil {
		return a.fail(w, problem)
	}
	values, problem := parameters(r.URL, parameterApp, parameterService)
	if problem != nil {
		return a.fail(w, problem)
	}
	app, service, problem := names(values)
	if problem != nil {
		return a.fail(w, problem)
	}
	// The module uses no body. What a client sends is read up to a bound
	// and dropped.
	if _, err := io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxBody)); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return a.fail(w, &failure{status: http.StatusRequestEntityTooLarge, fault: faultInfo{Code: codeBodySize, Message: fmt.Sprintf("the body of the request is larger than %d bytes", maxBody)}})
		}
		return a.fail(w, &failure{status: http.StatusBadRequest, fault: faultInfo{Code: codeBody, Message: "the body of the request could not be read"}})
	}
	found := lookup(app, service)
	if found == nil {
		return a.fail(w, &failure{status: http.StatusNotFound, fault: faultInfo{Code: codeUnknownService, Message: "no loaded configuration names the service"}})
	}
	outcome, err := found.load(r.Context())
	if err != nil {
		return a.fail(w, &failure{status: http.StatusServiceUnavailable, fault: faultInfo{Code: codeInterrupted, Message: "the request ended while an earlier load of the service ran"}})
	}
	report(a.logger, found, outcome)
	if outcome.fault != nil {
		return a.fail(w, &failure{status: http.StatusUnprocessableEntity, fault: faultInfo{Code: outcome.fault.Code, Message: outcome.fault.Detail}})
	}
	answer := loadAnswer{
		Module: thisModule(), App: app, Service: service,
		Current: targetOf(outcome.change.Current), Draining: targetsOf(outcome.change.Draining),
	}
	if outcome.change.Replaced != nil {
		replaced := targetOf(*outcome.change.Replaced)
		answer.Replaced = &replaced
	}
	return a.answer(w, http.StatusOK, answer)
}

// serveIdle serves GET /starshift/idle.
func (a *Admin) serveIdle(w http.ResponseWriter, r *http.Request) error {
	if problem := method(w, r, http.MethodGet); problem != nil {
		return a.fail(w, problem)
	}
	values, problem := parameters(r.URL, parameterApp, parameterService, parameterTarget, parameterWait)
	if problem != nil {
		return a.fail(w, problem)
	}
	app, service, problem := names(values)
	if problem != nil {
		return a.fail(w, problem)
	}
	identity := values[parameterTarget]
	owner, _ := snapshot()
	if !table.WellFormed(identity) || (owner != nil && !owner.Possible(identity)) {
		return a.fail(w, &failure{status: http.StatusBadRequest, fault: faultInfo{Code: codeTarget, Message: "the target is no identity that the module has given"}})
	}
	var wait time.Duration
	if text, given := values[parameterWait]; given {
		var err error
		if wait, err = time.ParseDuration(text); err != nil || wait < 0 || wait > MaxWait {
			return a.fail(w, &failure{status: http.StatusBadRequest, fault: faultInfo{Code: codeWait, Message: fmt.Sprintf("the wait is a duration from 0s to %s", MaxWait)}})
		}
	}
	answer := idleAnswer{Module: thisModule(), App: app, Service: service, Target: identity, Idle: true}
	// A service that is not in the table has no lease.
	if found := lookup(app, service); found != nil {
		idle := found.service.AwaitIdle(r.Context(), identity, wait)
		answer.Known, answer.Current, answer.Idle, answer.Leases = idle.Known, idle.Current, idle.Idle, idle.Leases
	}
	return a.answer(w, http.StatusOK, answer)
}

// serveState serves GET /starshift/state.
func (a *Admin) serveState(w http.ResponseWriter, r *http.Request) error {
	if problem := method(w, r, http.MethodGet); problem != nil {
		return a.fail(w, problem)
	}
	if _, problem := parameters(r.URL); problem != nil {
		return a.fail(w, problem)
	}
	answer := stateAnswer{Module: thisModule(), Services: []serviceInfo{}}
	owner, entries := snapshot()
	if owner != nil {
		answer.Instance, answer.Directory = owner.Value(), owner.directory
	}
	for _, found := range entries {
		state := found.service.State()
		info := serviceInfo{App: found.key.app, Service: found.key.service, File: found.file.Name(), Draining: targetsOf(state.Draining)}
		if state.Current != nil {
			current := targetOf(*state.Current)
			info.Current = &current
		}
		if state.Fault != nil {
			info.Fault = &faultInfo{Code: state.Fault.Code, Message: state.Fault.Detail}
		}
		answer.Services = append(answer.Services, info)
	}
	slices.SortFunc(answer.Services, func(x, y serviceInfo) int {
		if byApp := strings.Compare(x.App, y.App); byApp != 0 {
			return byApp
		}
		return strings.Compare(x.Service, y.Service)
	})
	return a.answer(w, http.StatusOK, answer)
}

// method refuses a request with another method than the one that the path
// accepts.
func method(w http.ResponseWriter, r *http.Request, accepted string) *failure {
	if r.Method == accepted {
		return nil
	}
	w.Header().Set("Allow", accepted)
	return &failure{status: http.StatusMethodNotAllowed, fault: faultInfo{Code: codeMethod, Message: "the path accepts another method"}}
}

// parameters returns the query parameters of a request. A parameter that the
// path does not know, and a parameter that is given more than once, is
// refused. The messages name no value of the request.
func parameters(address *url.URL, known ...string) (map[string]string, *failure) {
	query, err := url.ParseQuery(address.RawQuery)
	if err != nil {
		return nil, &failure{status: http.StatusBadRequest, fault: faultInfo{Code: codeParameter, Message: "the query of the request cannot be read"}}
	}
	values := make(map[string]string, len(query))
	for name, given := range query {
		if !slices.Contains(known, name) {
			return nil, &failure{status: http.StatusBadRequest, fault: faultInfo{Code: codeParameter, Message: "the path does not know a parameter of the request"}}
		}
		if len(given) != 1 {
			return nil, &failure{status: http.StatusBadRequest, fault: faultInfo{Code: codeRepeated, Message: fmt.Sprintf("the parameter %s is given more than once", name)}}
		}
		values[name] = given[0]
	}
	return values, nil
}

// names returns the checked names of the application and of the service of
// a request.
func names(values map[string]string) (app, service string, problem *failure) {
	app, service = values[parameterApp], values[parameterService]
	if err := pointer.CheckName(app); err != nil {
		return "", "", &failure{status: http.StatusBadRequest, fault: faultInfo{Code: codeApp, Message: fmt.Sprintf("name of the application: %v", err)}}
	}
	if err := pointer.CheckName(service); err != nil {
		return "", "", &failure{status: http.StatusBadRequest, fault: faultInfo{Code: codeService, Message: fmt.Sprintf("name of the service: %v", err)}}
	}
	return app, service, nil
}

// fail answers a request that failed.
func (a *Admin) fail(w http.ResponseWriter, problem *failure) error {
	return a.answer(w, problem.status, errorAnswer{Module: thisModule(), Error: problem.fault})
}

// answer writes a JSON object. The encoder writes the characters "<", ">"
// and "&" of a text as escapes, and the answer is declared as JSON that is
// not to be read as anything else.
func (a *Admin) answer(w http.ResponseWriter, status int, value any) error {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(value); err != nil {
		return caddy.APIError{HTTPStatus: http.StatusInternalServerError, Err: err}
	}
	header := w.Header()
	header.Set("Content-Type", "application/json")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if _, err := w.Write(body.Bytes()); err != nil {
		// The client has left. Nothing can be answered.
		a.logger.Debug("answer not written", zap.Error(err))
	}
	return nil
}

// Interface guards.
var (
	_ caddy.Provisioner = (*Admin)(nil)
	_ caddy.AdminRouter = (*Admin)(nil)
)
