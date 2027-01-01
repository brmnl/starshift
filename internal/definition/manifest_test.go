package definition

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
)

// manifestShop is the project of the tests of the manifest: two servers
// of one group, a service with a value of server_environment for each
// server, a service that refers to a secret, a stateful service, and
// entries at two hook points.
const manifestShop = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, groups: [workers]}
  web2: {host: 203.0.113.12, groups: [workers]}
secrets:
  token: {environment: SHOP_TOKEN}
hooks:
  pre-switch:
    - bin/migrate
  post-deploy:
    - bin/notify
services:
  web:
    servers: [web1, web2]
    command: [bin/web]
    environment:
      MODE: live
      TOKEN: {secret: token}
  worker:
    servers: [workers]
    command: [bin/worker]
    server_environment:
      web1: {QUEUES: a}
      web2: {QUEUES: b}
  db:
    servers: [web1]
    stateful: true
    image: "postgres:18"
`

// The digests of the images of the tests of the manifest.
const (
	digestA = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	digestB = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

// manifestOf returns the manifest of a configuration, with the same image
// for both application services.
func manifestOf(t *testing.T, text, version, digest string) Manifest {
	t.Helper()
	loaded := resolve(t, text)
	image := Image{Reference: "registry.example.com/shop@" + digest}
	manifest, err := NewManifest(ManifestRequest{
		Effective: loaded.effective,
		Inventory: loaded.inventory,
		Version:   version,
		Images:    map[string]Image{"web": image, "worker": image},
	})
	if err != nil {
		t.Fatalf("NewManifest: got error %v, want a manifest", err)
	}
	return manifest
}

// The manifest hash is the digest of one text, which the test states in
// full: a test vector of the canonical serialisation. It is the same on
// every server, and the definition hashes of a service differ between two
// servers that receive different values from server_environment.
//
// Spec: REL-001, REL-002
func TestNewManifest_Vector(t *testing.T) {
	manifest := manifestOf(t, `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11}
  web2: {host: 203.0.113.12}
services:
  worker:
    servers: [web1, web2]
    command: [bin/worker]
    server_environment:
      web1: {QUEUES: a}
      web2: {QUEUES: b}
`, "4f2a91c", digestA)
	sum := sha256.Sum256(manifest.Canonical)
	if manifest.Hash != "sha256:"+hex.EncodeToString(sum[:]) || len(manifest.Hash) != len("sha256:")+64 {
		t.Errorf("hash: got %q, want sha256: and the digest of the canonical serialisation", manifest.Hash)
	}
	text := string(manifest.Canonical)
	for _, want := range []string{
		`{"environment":"default","pre_switch":[],"project":"shop","routes":[],"services":[{"definition":{`,
		`"image_digest":"` + digestA + `","name":"worker","server_environment":{"web1":{"QUEUES":"a"},"web2":{"QUEUES":"b"}}}],"version":"4f2a91c"}`,
		`"command":["bin/worker"]`,
		`"environment":[]`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("canonical serialisation: got no %s in\n%s", want, text)
		}
	}
	if strings.ContainsAny(text, " \n\t") || !json.Valid(manifest.Canonical) {
		t.Errorf("canonical serialisation: got white space outside strings or a text that is no JSON:\n%s", text)
	}
	// The members of every object stand in the ascending order of their
	// names: the text is the same after a decoding and an encoding with
	// sorted members.
	var decoded any
	if err := json.Unmarshal(manifest.Canonical, &decoded); err != nil {
		t.Fatalf("decode the canonical serialisation: got %v, want no error", err)
	}
	if again, err := json.Marshal(decoded); err != nil || string(again) != text {
		t.Errorf("canonical serialisation: got a text that another encoding with sorted members writes differently:\n got %s\nwant %s", text, again)
	}
}

// The parts of the manifest hash are those of REL-001, and no others.
//
// Spec: REL-001
func TestNewManifest_Parts(t *testing.T) {
	base := manifestOf(t, manifestShop, "4f2a91c", digestA)
	if again := manifestOf(t, manifestShop, "4f2a91c", digestA); again.Hash != base.Hash {
		t.Fatalf("the same configuration twice: got %s and %s, want one hash", base.Hash, again.Hash)
	}
	replace := func(old, replacement string) string {
		t.Helper()
		if !strings.Contains(manifestShop, old) {
			t.Fatalf("the configuration of the test holds no %q", old)
		}
		return strings.Replace(manifestShop, old, replacement, 1)
	}
	tests := []struct {
		name    string
		text    string
		version string
		digest  string
		same    bool
	}{
		{name: "another_version", text: manifestShop, version: "9d0e3b7", digest: digestA},
		{name: "another_image_digest", text: manifestShop, version: "4f2a91c", digest: digestB},
		{name: "another_project", text: replace("project: shop", "project: store"), version: "4f2a91c", digest: digestA},
		// REL-001-2.
		{name: "another_value_of_a_variable", text: replace("MODE: live", "MODE: test"), version: "4f2a91c", digest: digestA},
		// REL-001-3: the source of a secret, and so its value, is no part.
		{name: "another_source_of_a_secret", text: replace("{environment: SHOP_TOKEN}", "{environment: OTHER_TOKEN}"), version: "4f2a91c", digest: digestA, same: true},
		{name: "another_secret_for_the_variable", text: replace("TOKEN: {secret: token}", "TOKEN: MODE"), version: "4f2a91c", digest: digestA},
		// REL-001-4.
		{name: "another_value_for_one_server", text: replace("web2: {QUEUES: b}", "web2: {QUEUES: c}"), version: "4f2a91c", digest: digestA},
		// REL-001-5: the inventory and the placement are no part.
		{name: "a_server_in_another_group", text: replace("web2: {host: 203.0.113.12, groups: [workers]}", "web2: {host: 203.0.113.12, groups: [workers, eu]}"), version: "4f2a91c", digest: digestA, same: true},
		{name: "another_address_of_a_server", text: replace("host: 203.0.113.11", "host: 203.0.113.99"), version: "4f2a91c", digest: digestA, same: true},
		{name: "another_placement", text: replace("servers: [web1, web2]\n    command: [bin/web]", "servers: [web1]\n    command: [bin/web]"), version: "4f2a91c", digest: digestA, same: true},
		// REL-001-6.
		{name: "an_entry_before_the_pre_switch_list", text: replace("    - bin/migrate", "    - bin/check\n    - bin/migrate"), version: "4f2a91c", digest: digestA},
		{name: "another_post_deploy_entry", text: replace("    - bin/notify", "    - bin/tell"), version: "4f2a91c", digest: digestA, same: true},
		// Stateful services are no part.
		{name: "another_stateful_service", text: replace(`image: "postgres:18"`, `image: "postgres:17"`), version: "4f2a91c", digest: digestA, same: true},
		// The replacement mode states how a service is replaced. It is no
		// setting of its container, so the rendered definition does not
		// hold it (REL-002).
		{name: "another_replacement_mode", text: replace("    command: [bin/worker]", "    command: [bin/worker]\n    replacement: stop-first"), version: "4f2a91c", digest: digestA, same: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := manifestOf(t, tt.text, tt.version, tt.digest)
			if (got.Hash == base.Hash) != tt.same {
				t.Errorf("manifest hash: got %s beside %s, want the same hash: %t", got.Hash, base.Hash, tt.same)
			}
		})
	}
	t.Run("no_secret_value_and_no_server", func(t *testing.T) {
		text := string(base.Canonical)
		if !strings.Contains(text, `{"name":"TOKEN","secret":"token","value":""}`) || strings.Contains(text, "203.0.113.11") || strings.Contains(text, "postgres") {
			t.Errorf("canonical serialisation: got\n%s\nwant the name of the secret alone, no address of a server and no stateful service", text)
		}
	})
}

// Spec: REL-001
func TestNewManifest_Errors(t *testing.T) {
	loaded := resolve(t, manifestShop)
	image := Image{Reference: "registry.example.com/shop@" + digestA}
	both := map[string]Image{"web": image, "worker": image}
	var input *InputError
	if _, err := NewManifest(ManifestRequest{Effective: loaded.effective, Inventory: loaded.inventory, Images: both}); !errors.As(err, &input) || input.Field != "release" {
		t.Errorf("without a version: got %v, want an *InputError for the release", err)
	}
	if _, err := NewManifest(ManifestRequest{Effective: loaded.effective, Inventory: loaded.inventory, Version: "1", Images: map[string]Image{"web": image}}); !errors.As(err, &input) || input.Field != "image" {
		t.Errorf("without the image of a service: got %v, want an *InputError for the image", err)
	}
	tagged := map[string]Image{"web": image, "worker": {Reference: "registry.example.com/shop:1"}}
	if _, err := NewManifest(ManifestRequest{Effective: loaded.effective, Inventory: loaded.inventory, Version: "1", Images: tagged}); !errors.As(err, &input) {
		t.Errorf("with an image by its tag: got %v, want an *InputError", err)
	}
	if _, err := NewManifest(ManifestRequest{Version: "1", Images: both}); !errors.As(err, &input) || input.Field != "configuration" {
		t.Errorf("without a configuration: got %v, want an *InputError for the configuration", err)
	}
	routed := resolve(t, header+"services:\n  app:\n    port: 8080\n    routes:\n      - hosts: [shop.example.com]\n        allow_ips: [192.0.2.0/24]\n")
	var unsupported *UnsupportedError
	if _, err := NewManifest(ManifestRequest{Effective: routed.effective, Inventory: routed.inventory, Version: "1", Images: map[string]Image{"app": image}}); !errors.As(err, &unsupported) || unsupported.Key != "routes[0].allow_ips" {
		t.Errorf("with a route with an allow-list: got %v, want an *UnsupportedError for the key routes[0].allow_ips", err)
	}
}

// held is a secret of a test.
type held string

func (h held) Reveal() []byte { return []byte(h) }
func (h held) IsZero() bool   { return h == "" }

// A variable that refers to a secret receives the value that the caller
// resolved, as a secret; a secret without a value is named as missing,
// and its variable has no value.
//
// Spec: SCT-016, SCT-010
func TestSpecWith(t *testing.T) {
	text := header + "secrets:\n  db_password: {environment: SHOP_DB_PASSWORD}\n  api_key: {environment: SHOP_API_KEY}\nservices:\n  app:\n    environment:\n      PLAIN: value\n      DATABASE_PASSWORD: {secret: db_password}\n      API_KEY: {secret: api_key}\n"
	c := resolve(t, text).build(t, "app", "app-1")
	values := map[string]engine.Secret{"db_password": held("the-value-of-the-password")}
	spec, missing := c.SpecWith(func(name string) (engine.Secret, bool) {
		value, found := values[name]
		return value, found
	})
	if !slices.Equal(missing, []string{"api_key"}) {
		t.Errorf("missing secrets: got %v, want the one without a value", missing)
	}
	byName := map[string]engine.Variable{}
	for _, variable := range spec.Environment {
		byName[variable.Name] = variable
	}
	if got := byName["DATABASE_PASSWORD"]; !got.IsSecret() || string(got.Secret.Reveal()) != "the-value-of-the-password" || got.Value != "" {
		t.Errorf("variable of a resolved secret: got a secret: %t and the plain value %q, want the value as a secret alone", got.IsSecret(), got.Value)
	}
	if got := byName["API_KEY"]; got.IsSecret() || got.Value != "" {
		t.Errorf("variable of a secret without a value: got %+v, want a variable without a value", got)
	}
	if got := byName["PLAIN"]; got.IsSecret() || got.Value != "value" {
		t.Errorf("plain variable: got %+v, want its value", got)
	}
	// The JSON form of a specification never holds the value of a secret.
	encoded, err := json.Marshal(spec)
	if err != nil || strings.Contains(string(encoded), "the-value-of-the-password") {
		t.Errorf("JSON form of the specification: got error %v and the value of the secret in it: %t, want neither", err, strings.Contains(string(encoded), "the-value-of-the-password"))
	}
	if _, all := c.SpecWith(nil); !slices.Equal(all, []string{"api_key", "db_password"}) {
		t.Errorf("without resolved secrets: got the missing secrets %v, want both in ascending order", all)
	}
}
