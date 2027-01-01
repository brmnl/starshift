package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/inventory"
)

// deployConfiguration is a project of two servers with two services that
// name their image by reference: web, which receives a secret in its
// environment, and worker, which is replaced stop-first on one server.
const deployConfiguration = `version: 1
project: shop
servers:
  web1: {host: 192.0.2.11, user: deploy}
  web2: {host: 192.0.2.12, user: deploy}
secrets:
  token: {environment: SHOP_TOKEN}
services:
  web:
    image: registry.example.com/shop/web:1.4.0
    servers: [web1, web2]
    command: [bin/web]
    environment:
      MODE: live
      TOKEN: {secret: token}
  worker:
    image: registry.example.com/shop/worker@sha256:1111111111111111111111111111111111111111111111111111111111111111
    servers: [web1]
    command: [bin/worker]
    replacement: stop-first
    needs: [web]
`

// The offline plan is printed without a server, a registry, a secret or
// a lock: the targeted servers with their batches, the services of each
// with their rendered definitions, and the statement that the plan cannot
// show what will change. An image that the configuration names by a tag
// is shown as unresolved, and a secret by its name.
//
// Spec: REL-042, REL-011, SCT-012
func TestDeploy_OfflinePlan(t *testing.T) {
	golden := goldenFolder(t, "deploy")
	dir := enter(t, map[string]string{"starshift.yaml": deployConfiguration})
	// No variable of the secret is set, and no client of OpenSSH is on
	// the search path: the plan needs neither.
	args := []string{"deploy", "--version", "1.4.0", "--dry-run", "--offline"}
	got := run(t, map[string]string{"PATH": dir}, args...)
	golden.check(t, "offline.txt", transcript(dir, args, got))
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d with %q, want 0", got.class, got.stderr)
	}
	for _, want := range []string{
		"No server was read, so this plan cannot show what will change.",
		"image unresolved",
		"registry.example.com/shop/worker@sha256:1111111111111111111111111111111111111111111111111111111111111111",
		`"secret": "token"`,
		"batch 1: web1, web2",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("standard output: got no %q, want it in the offline plan", want)
		}
	}
	if got.stderr != "" {
		t.Errorf("standard error: got %q, want nothing for a plan without a warning", got.stderr)
	}

	t.Run("json", func(t *testing.T) {
		got := run(t, nil, append(args, "--output", "json")...)
		doc := decode(t, got.stdout)
		plan, _ := doc["plan"].(map[string]any)
		servers, _ := doc["servers"].([]any)
		if got.class != exit.Success || doc["schema"] != "operation/v1" || doc["command"] != "deploy" || doc["exit_class"] != float64(0) ||
			doc["state_after"] != "unchanged" || doc["version"] != "1.4.0" || doc["release"] != nil || plan == nil || len(servers) != 0 {
			t.Errorf("document: got the class %d and %v, want a document of the kind operation with the plan, without a release and without a server that was acted on", got.class, doc)
		}
		if plan["mode"] != "offline" {
			t.Errorf("mode of the plan: got %v, want offline", plan["mode"])
		}
	})
	t.Run("limited_to_a_server_and_a_service", func(t *testing.T) {
		got := run(t, nil, "deploy", "--version", "1.4.0", "--dry-run", "--offline", "--servers", "web2", "--services", "web")
		if got.class != exit.Success || strings.Contains(got.stdout, "web1: batch") || !strings.Contains(got.stdout, "web2: batch 1") {
			t.Errorf("plan of a selection: got the class %d and %q, want the plan of web2 alone", got.class, got.stdout)
		}
	})
	t.Run("invalid_configuration", func(t *testing.T) {
		enter(t, map[string]string{"starshift.yaml": strings.Replace(deployConfiguration, "replacement: stop-first", "replacement: never", 1)})
		got := run(t, nil, args...)
		if got.class != exit.InvalidConfiguration || got.stdout != "" {
			t.Errorf("invalid configuration: got the class %d and the standard output %q, want 3 and no plan", got.class, got.stdout)
		}
	})
}

// The usage errors of deploy end the command with exit class 2 before a
// server is contacted.
//
// Spec: REL-011, REL-029
func TestDeploy_UsageErrors(t *testing.T) {
	tests := []struct {
		name  string
		files string
		args  []string
		code  exit.Code
		names string
	}{
		{"offline_without_dry_run", deployConfiguration, []string{"deploy", "--version", "1.4.0", "--offline"}, exit.UsageConflictingOptions, "--offline"},
		{"build_option_with_a_version", deployConfiguration, []string{"deploy", "--version", "1.4.0", "--no-cache"}, exit.UsageConflictingOptions, "--no-cache"},
		{"working_tree_with_a_version", deployConfiguration, []string{"deploy", "--version", "1.4.0", "--working-tree"}, exit.UsageConflictingOptions, "--working-tree"},
		{"version_that_is_none", deployConfiguration, []string{"deploy", "--version", "-1"}, exit.UsageInvalidValue, "--version"},
		{"positional_argument", deployConfiguration, []string{"deploy", "1.4.0"}, exit.UsageUnexpectedArgument, "1.4.0"},
		{"server_that_is_not_declared", deployConfiguration, []string{"deploy", "--version", "1.4.0", "--dry-run", "--offline", "--servers", "web9"}, exit.UsageUnknownTarget, "web9"},
		{"service_that_is_not_declared", deployConfiguration, []string{"deploy", "--version", "1.4.0", "--dry-run", "--offline", "--services", "wbe"}, exit.UsageUnknownTarget, "wbe"},
		{"service_on_no_selected_server", deployConfiguration, []string{"deploy", "--version", "1.4.0", "--dry-run", "--offline", "--servers", "web2", "--services", "worker"}, exit.UsageEmptySelection, "worker"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enter(t, map[string]string{"starshift.yaml": tt.files})
			got := run(t, nil, tt.args...)
			if got.class != exit.Usage || !strings.Contains(got.stderr, "("+string(tt.code)+")") || !strings.Contains(got.stderr, tt.names) || got.stdout != "" {
				t.Errorf("got the class %d and %q, want 2, the code %s and the name %q", got.class, got.stderr, tt.code, tt.names)
			}
		})
	}
}

// What a deployment needs and this version does not hold yet is named
// before a server is contacted: the image set and the parts of the
// configuration.
//
// Spec: REL-011, REL-029, IMG-001, IMG-005
func TestDeploy_ImagesOfTheConfiguration(t *testing.T) {
	load := func(t *testing.T, text string) (*config.Effective, *inventory.Inventory) {
		t.Helper()
		dir := enter(t, map[string]string{"starshift.yaml": text})
		cfg, err := config.Load(t.Context(), config.Options{Dir: dir, ToolVersion: "1.0.0"})
		if err != nil {
			t.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
		}
		effective, err := cfg.Resolve(config.DefaultEnvironment, nil)
		if err != nil {
			t.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
		}
		inv, err := inventory.New(effective)
		if err != nil {
			t.Fatalf("inventory.New: got error %v, want an inventory", err)
		}
		return effective, inv
	}
	const head = "version: 1\nproject: shop\nservers:\n  web1: {host: 192.0.2.11}\n"
	tests := []struct {
		name    string
		text    string
		want    []string
		unbuilt []string
	}{
		{
			name: "external_images_by_tag_and_by_digest", text: deployConfiguration,
			want: []string{
				"registry.example.com/shop/web:1.4.0 registry.example.com web",
				"registry.example.com/shop/worker@sha256:1111111111111111111111111111111111111111111111111111111111111111 registry.example.com worker",
			},
		},
		{
			name: "project_image_with_the_registry_of_the_configuration",
			text: head + "registry: {server: registry.example.com}\nimage: shop/app\nservices:\n  web: {}\n  worker: {}\n",
			want: []string{"registry.example.com/shop/app:9d0e3b7 registry.example.com web,worker"},
		},
		{
			name: "project_image_with_its_registry_in_the_repository",
			text: head + "image: ghcr.io/acme/shop\nservices:\n  web: {}\n",
			want: []string{"ghcr.io/acme/shop:9d0e3b7 ghcr.io web"},
		},
		{
			name: "image_of_docker_hub", text: head + "services:\n  cache: {image: \"redis:7\"}\n",
			want: []string{"redis:7  cache"},
		},
		{
			name: "project_image_without_a_registry", text: head + "services:\n  web: {}\n",
			unbuilt: []string{"the service web runs the project image shop, which has no registry: the delivery through the local registry"},
		},
		{
			name: "stateful_service_with_the_project_image_without_a_registry", text: head + "services:\n  db: {stateful: true}\n",
			unbuilt: []string{"the stateful service db runs the project image shop, which has no registry: the delivery of that image to a stateful service"},
		},
		{
			name: "stateful_service_on_a_targeted_server",
			text: head + "services:\n  cache: {image: \"redis:7\"}\n  db: {image: \"postgres:18\", stateful: true}\n",
			want: []string{"redis:7  cache", "postgres:18  db"},
		},
		{
			name: "stateful_service_with_the_image_of_an_application_service",
			text: head + "services:\n  cache: {image: \"redis:7\"}\n  queue: {image: \"redis:7\", stateful: true}\n",
			want: []string{"redis:7  cache,queue"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			effective, inv := load(t, tt.text)
			scope, err := inv.Scope(nil, nil)
			if err != nil {
				t.Fatalf("Scope: got error %v, want a scope", err)
			}
			found := imagesOf(effective, inv, scope, "9d0e3b7")
			var got []string
			for _, image := range found.images {
				got = append(got, image.Reference+" "+image.Registry+" "+strings.Join(image.Services, ","))
			}
			if !slices.Equal(got, tt.want) || !slices.Equal(found.unbuilt, tt.unbuilt) {
				t.Errorf("images: got %q and not built %q, want %q and %q", got, found.unbuilt, tt.want, tt.unbuilt)
			}
		})
	}
}

// A run that builds runs no hook entry in this version, so a declared
// entry at any hook point refuses it, by deploy and by build, before
// anything is built: no image is published that post-build did not check,
// and no failure passes without the entries of on-failure and finally.
//
// Spec: HKS-004, IMG-024
func TestBuild_RefusedWithHookEntries(t *testing.T) {
	for _, point := range hook.Points() {
		for _, name := range []string{"deploy", "build"} {
			t.Run(name+"/"+string(point), func(t *testing.T) {
				text := deployConfiguration + "registry:\n  server: registry.example.com\nhooks:\n  " + string(point) + ": [{run: \"true\"}]\n"
				s := newSite(t, map[string]string{"starshift.yaml": text}, map[string]standInHost{addressWeb1: {}, addressWeb2: {}})
				built := false
				got := s.run(invocation{args: []string{name}, env: isolated(), build: func(context.Context, buildRequest) (string, error) {
					built = true
					return "", errors.New("no build is expected")
				}})
				if got.class != exit.Refused || !strings.Contains(got.stderr, "the hook entries of "+string(point)+" in a deployment that builds") {
					t.Errorf("%s with an entry at %s: got the class %d and\n%s\nwant 4 and the hook point named", name, point, got.class, got.stderr)
				}
				if built || len(s.contacted()) != 0 {
					t.Errorf("%s with an entry at %s: got a build (%t) or the servers %v contacted, want neither", name, point, built, s.contacted())
				}
				s.noStandInLeft()
			})
		}
	}
}

// A deployment that needs a part which this version does not hold yet is
// refused with exit class 4 before a server is contacted, and the error
// names every such part. The stand-in for the client records no start.
//
// Spec: REL-011, REL-029
func TestDeploy_NotBuilt(t *testing.T) {
	const head = "version: 1\nproject: shop\nservers:\n  web1: {host: 192.0.2.11, user: deploy}\n"
	stateful := deployConfiguration + "  db:\n    image: \"postgres:18\"\n    servers: [web1]\n    stateful: true\n"
	tests := []struct {
		name  string
		files string
		args  []string
		// class is the exit class, and cause a part that the error names.
		class exit.Class
		code  exit.Code
		cause string
	}{
		{"without_a_version", deployConfiguration, []string{"deploy"}, exit.Refused, exit.DeployNotBuilt, "this version of starshift fixes no image of the local registry"},
		{"build_option", deployConfiguration, []string{"deploy", "--no-cache"}, exit.Refused, exit.DeployNotBuilt, "this version of starshift fixes no image of the local registry"},
		{
			"build_with_a_registry_and_an_agent", deployConfiguration + "registry:\n  server: registry.example.com\nbuild:\n  ssh: [default]\n",
			[]string{"deploy"},
			exit.Refused, exit.DeployNotBuilt, "the key build.ssh",
		},
		{"dry_run_that_reads_the_servers", deployConfiguration, []string{"deploy", "--version", "1.4.0", "--dry-run"}, exit.Refused, exit.DeployNotBuilt, "the dry run that reads the servers"},
		{"skipped_hook", deployConfiguration, []string{"deploy", "--version", "1.4.0", "--skip-hook", "pre-deploy"}, exit.Refused, exit.DeployNotBuilt, "--skip-hook: hook entries"},
		{"update_of_a_stateful_service", stateful, []string{"deploy", "--version", "1.4.0", "--update-stateful", "db"}, exit.Refused, exit.DeployNotBuilt, "--update-stateful: the update of a stateful service"},
		{"build_with_a_stateful_service_on_the_project_image", head + "registry:\n  transfer: {image: \"registry.example.com/registry@sha256:1111111111111111111111111111111111111111111111111111111111111111\"}\nservices:\n  web: {}\n  db: {stateful: true}\n", []string{"deploy"}, exit.Refused, exit.DeployNotBuilt, "the delivery of that image to a stateful service"},
		{"stateful_service_among_the_selected", stateful, []string{"deploy", "--version", "1.4.0", "--services", "db"}, exit.Usage, exit.UsageInvalidValue, "--services names the stateful service db"},
		{
			"project_image_without_a_registry", head + "services:\n  web: {}\n",
			[]string{"deploy", "--version", "1.4.0"},
			exit.Refused, exit.DeployNotBuilt, "the delivery through the local registry",
		},
		{
			"service_whose_image_is_built", head + "registry: {server: registry.example.com}\nservices:\n  web:\n    build: {context: .}\n",
			[]string{"deploy", "--version", "1.4.0"},
			exit.Refused, exit.DeployNotBuilt, "the service web has the key build",
		},
		{
			"route_with_supplied_certificates", head + "secrets:\n  cert: {environment: SHOP_CERT}\n  key: {environment: SHOP_KEY}\nservices:\n  web:\n    image: registry.example.com/shop/web:1\n    port: 8080\n    routes:\n      - hosts: [shop.example.com]\n        tls: {mode: files, certificate: {secret: cert}, key: {secret: key}}\n",
			[]string{"deploy", "--version", "1.4.0"},
			exit.Refused, exit.DeployNotBuilt, "the service web uses the key routes[0].tls",
		},
		{
			"route_with_a_key_that_is_not_built", head + "services:\n  web:\n    image: registry.example.com/shop/web:1\n    port: 8080\n    routes:\n      - hosts: [shop.example.com]\n        tls: \"off\"\n        max_body_size: 1MiB\n",
			[]string{"deploy", "--version", "1.4.0"},
			exit.Refused, exit.DeployNotBuilt, "the service web uses the key routes[0].max_body_size (TLS-026",
		},
		{
			"route_of_a_service_that_is_replaced_stop_first", head + "services:\n  web:\n    image: registry.example.com/shop/web:1\n    port: 8080\n    replacement: stop-first\n    routes:\n      - hosts: [shop.example.com]\n        tls: \"off\"\n",
			[]string{"deploy", "--version", "1.4.0"},
			exit.Refused, exit.DeployNotBuilt, "the service web uses the key routes (ING-024",
		},
		{
			"setting_of_the_shared_ingress_that_is_not_applied", head + "ingress:\n  trusted_proxies: [192.0.2.0/24]\nservices:\n  web:\n    image: registry.example.com/shop/web:1\n    port: 8080\n    routes:\n      - hosts: [shop.example.com]\n        tls: \"off\"\n",
			[]string{"deploy", "--version", "1.4.0"},
			exit.Refused, exit.DeployNotBuilt, "the key ingress.trusted_proxies (TLS-018",
		},
		{
			"further_registries", head + "registry:\n  server: registry.example.com\n  additional:\n    ghcr.io: {username: ci, password: {secret: token}}\nsecrets:\n  token: {environment: TOKEN}\nservices:\n  web: {}\n",
			[]string{"deploy", "--version", "1.4.0"},
			exit.Refused, exit.DeployNotBuilt, "the key registry.additional",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": tt.files}, map[string]standInHost{addressWeb1: {}, addressWeb2: {}})
			got := s.run(invocation{args: tt.args, env: isolated()})
			if got.class != tt.class || !strings.Contains(got.stderr, "("+string(tt.code)+")") || !strings.Contains(got.stderr, tt.cause) || got.stdout != "" {
				t.Errorf("got the class %d and %q, want %d, the code %s and the part %q", got.class, got.stderr, tt.class, tt.code, tt.cause)
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("servers that were contacted: got %v, want none", contacted)
			}
			s.noStandInLeft()
		})
	}
}

// deployDocuments returns runs of deploy that write a document of the
// kind operation: the offline plan, whole and limited to a selection.
func deployDocuments(t *testing.T) []written {
	t.Helper()
	enter(t, map[string]string{"starshift.yaml": deployConfiguration})
	var all []written
	for _, args := range [][]string{
		{"deploy", "--version", "1.4.0", "--dry-run", "--offline", "--output", "json"},
		{"deploy", "--version", "1.4.0", "--dry-run", "--offline", "--servers", "web2", "--recreate", "--output", "json"},
	} {
		all = append(all, written{name: "starshift_" + strings.Join(args, "_"), got: run(t, nil, args...)})
	}
	return all
}
