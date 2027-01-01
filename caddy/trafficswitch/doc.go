// Package trafficswitch is the switch module of starshift for Caddy: it
// makes the traffic switch at the end of a deployment without a reload of
// the configuration.
//
// # What the module does
//
// The handler "starshift" stands in a route directly before the reverse
// proxy. For each request it chooses the current target of the service of
// the route, which is the upstream alias of one container, and counts the
// request against that target from this moment, the admission, until the
// rest of the route has returned: until the response was passed on to its
// last byte, an upgraded connection has closed, the proxy gave up, or the
// client left. The reverse proxy learns the upstream alias through the
// placeholder {starshift.upstream}, whose value is fixed for the request, so
// every attempt to connect goes to the container of the admission.
//
// The current target of a service comes from its pointer file and from
// nothing else: <directory>/<application>/<service>, which holds the upstream
// alias and one line feed. The module reads the file when a configuration is
// loaded, which includes the start of Caddy, and when the administration
// endpoint is asked to load it. It reads nothing for a request and never
// watches the file. A file that is missing or damaged changes nothing: the
// service keeps its target, or answers 503 when it never had one.
//
// The targets and their counts are kept in the memory of the process,
// outside any one configuration, so a reload keeps them. A service stays
// there while a loaded configuration names it or a request is counted
// against one of its targets.
//
// # Configuration
//
// In a Caddyfile, the global options name the place of the handler and the
// line of the module, and a site names the application and the service:
//
//	{
//		order starshift before reverse_proxy
//		starshift {
//			line 1
//		}
//	}
//	shop.example.com {
//		starshift shop-production web
//		reverse_proxy {starshift.upstream}:8080
//	}
//
// The module registers no place for its directive: the configuration states
// the order. Handlers that refuse requests, such as a firewall, stand before
// the admission, so a refused request is never counted. The line is the
// first number of the version of the module and names its interface: a
// configuration of another line is refused. The pointer files lie below
// /etc/caddy/upstreams; the setting "directory <path>" of the global option
// names another directory. All routes of a process use one directory.
//
// As JSON, the handler is
//
//	{"handler": "starshift", "line": 1, "app": "shop-production",
//	 "service": "web"}
//
// with the member "directory" where the configuration names one.
//
// # Requests on the administration endpoint
//
// The module serves three paths on the administration endpoint of Caddy and
// on no other listener. Every answer is a JSON object with the member
// "module", which holds the line and the version of the module. Parameters
// are query parameters; a name of an application or of a service is 1 to 128
// lower-case letters, digits and hyphens.
//
// POST /starshift/load?app=<application>&service=<service> reads the pointer
// file of the service and makes its content the current target. Loads of one
// service run one after the other. Status 200:
//
//	{"module": {"line": 1, "version": "1.0.0"},
//	 "app": "shop-production", "service": "web",
//	 "current": {"id": "<identity>", "upstream": "<alias>", "leases": 0},
//	 "replaced": {"id": "<identity>", "upstream": "<alias>", "leases": 2},
//	 "draining": [{"id": "<identity>", "upstream": "<alias>", "leases": 2}]}
//
// "replaced" is the target that this load replaced, or null when the load
// changed nothing. "draining" lists every former target that still has a
// lease. Status 422 with an error of a code "pointer_..." when the file is
// missing or damaged: nothing has changed.
//
// GET /starshift/idle?app=<application>&service=<service>&target=<identity>
// answers whether requests are still counted against a target. With
// wait=<duration> of at most 5s the answer comes when the last such request
// has ended or when the wait is over. Status 200:
//
//	{"module": {"line": 1, "version": "1.0.0"},
//	 "app": "shop-production", "service": "web", "target": "<identity>",
//	 "known": true, "current": false, "idle": false, "leases": 2}
//
// "idle" is true when the target is not current and has no lease. A target
// that the module does not know is idle: it is a former target without a
// lease, a target of a service that no configuration names, or a target of
// an earlier process, whose requests ended with that process.
//
// GET /starshift/state answers, for every service, the pointer file, the
// current target, the former targets that still have a lease and the fault
// of the last load. Status 200:
//
//	{"module": {"line": 1, "version": "1.0.0"},
//	 "instance": "<value>", "directory": "/etc/caddy/upstreams",
//	 "services": [{"app": "shop-production", "service": "web",
//	   "file": "shop-production/web",
//	   "current": {"id": "<identity>", "upstream": "<alias>", "leases": 0},
//	   "draining": [],
//	   "fault": {"code": "pointer_malformed", "message": "<description>"}}]}
//
// An error is answered with its status and
//
//	{"module": {"line": 1, "version": "1.0.0"},
//	 "error": {"code": "<code>", "message": "<description>"}}
//
// The codes are method_not_allowed (405), parameter_unknown,
// parameter_repeated, app_invalid, service_invalid, target_invalid,
// wait_invalid and body_unreadable (400), service_unknown (404),
// body_too_large (413), pointer_missing, pointer_not_regular,
// pointer_too_large, pointer_malformed and pointer_unreadable (422), and
// interrupted (503).
//
// # The readiness probe
//
// The module registers the subcommand "caddy starshift-probe" with the
// command of Caddy. starshift runs it by exec in the ingress container to
// probe a new container of a service with a route: one HTTP request that
// never follows a redirect, or one TCP connection. starshift also runs it
// to learn whether the ingress holds the certificate of a host name of the
// TLS mode auto: one TLS handshake that verifies the certificate against
// the root certificates of the container and, where --root names a file,
// its root certificates. The package caddy/internal/probe states its
// arguments and its answer. It belongs to line 1. The process of the
// ingress never runs it.
//
// The handler and the administration endpoint open no network connection,
// and the module starts no program. It opens files only below the
// directory of the pointer files, apart from the readiness probe, which
// reads the file of root certificates that its argument --root names
// through an os.Root of the folder of that file.
package trafficswitch
