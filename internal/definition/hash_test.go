package definition

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// inventoryOfHash is the inventory of the configurations of the hash
// tests: web1 and web2 in the group web, and web2 also in the group eu.
const inventoryOfHash = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.10, groups: [web]}
  web2: {host: 203.0.113.11, groups: [web, eu]}
secrets:
  db_password: {environment: SHOP_DB_PASSWORD}
  other_password: {environment: SHOP_OTHER_PASSWORD}
`

// serviceOfHash is the service of the hash tests: it uses a key of every
// group, so that a test changes one line of it.
const serviceOfHash = `services:
  web:
    servers: [web]
    entrypoint: [/bin/wrapper]
    command: [bin/serve, --port, "3000"]
    working_dir: /app
    environment:
      QUEUES: default
      DATABASE_PASSWORD: {secret: db_password}
    server_environment:
      eu: {REGION: eu}
    user: "1000:1000"
    hostname: storefront
    labels: {com.example.team: storefront}
    init: false
    health:
      command: [bin/check]
      interval: 30s
      timeout: 5s
      retries: 3
      start_period: 40s
      start_interval: 1s
      readiness_timeout: 40s
    restart: unless-stopped
    stop_signal: SIGTERM
    stop_timeout: 30s
    mem_limit: 512MiB
    cpus: 1.5
    pids_limit: 4096
    no_new_privileges: true
    cap_drop: [ALL]
    cap_add: [CHOWN]
    read_only: false
    tmpfs: [/tmp]
    logging:
      driver: local
      options: {max-size: 20m}
    volumes:
      - {source: cache, target: /app/cache, shared: true}
    network:
      aliases: [shop]
      external: [monitoring]
    needs: []
    port: 3000
`

// hashOf returns the definition hash of the service web of a
// configuration on a server.
func hashOf(t *testing.T, text, server string, change func(*Request)) string {
	t.Helper()
	request := resolve(t, text).request("web", server)
	if change != nil {
		change(&request)
	}
	c, err := Build(request)
	if err != nil {
		t.Fatalf("Build: got error %v, want a definition", err)
	}
	if c.Hash != c.Definition.Hash() {
		t.Errorf("hash of the container: got %q, want the hash of its definition %q", c.Hash, c.Definition.Hash())
	}
	return c.Hash
}

// replaced returns the service of the hash tests with one text replaced
// by another. The test fails when the service does not hold the text.
func replaced(t *testing.T, old, text string) string {
	t.Helper()
	if !strings.Contains(serviceOfHash, old) {
		t.Fatalf("the service of the hash tests: got no text %q, want one to replace", old)
	}
	return strings.Replace(serviceOfHash, old, text, 1)
}

// What enters the definition hash: a change of each of these values
// changes the hash on the server that it concerns.
//
// Spec: REL-002
func TestHash_ChangesWith(t *testing.T) {
	tests := []struct {
		name string
		old  string
		text string
	}{
		{"entry_point", "entrypoint: [/bin/wrapper]", "entrypoint: [/bin/other]"},
		{"entry_point_removed", "entrypoint: [/bin/wrapper]", "entrypoint: []"},
		{"entry_point_of_the_image", "    entrypoint: [/bin/wrapper]\n", ""},
		{"command", `command: [bin/serve, --port, "3000"]`, `command: [bin/serve, --port, "3001"]`},
		{"command_order", `command: [bin/serve, --port, "3000"]`, `command: [bin/serve, "3000", --port]`},
		{"working_dir", "working_dir: /app", "working_dir: /srv"},
		{"value_of_a_variable", "QUEUES: default", "QUEUES: slow"},
		{"name_of_a_variable", "QUEUES: default", "QUEUE: default"},
		{"new_variable", "QUEUES: default", "QUEUES: default\n      DEBUG: \"1\""},
		{"name_of_a_secret", "{secret: db_password}", "{secret: other_password}"},
		{"secret_in_place_of_a_value", "QUEUES: default", "QUEUES: {secret: db_password}"},
		{"value_in_place_of_a_secret", "{secret: db_password}", "db_password"},
		{"user", `user: "1000:1000"`, `user: "1000:2000"`},
		{"host_name", "hostname: storefront", "hostname: shop-front"},
		{"value_of_a_label", "com.example.team: storefront", "com.example.team: platform"},
		{"name_of_a_label", "com.example.team: storefront", "com.example.owner: storefront"},
		{"init", "init: false", "init: true"},
		{"health_command", "command: [bin/check]", "command: [bin/check, --deep]"},
		{"health_command_in_a_shell", "command: [bin/check]", "command: bin/check"},
		{"health_interval", "interval: 30s", "interval: 10s"},
		{"health_timeout", "timeout: 5s", "timeout: 6s"},
		{"health_retries", "retries: 3", "retries: 4"},
		{"health_start_period", "start_period: 40s", "start_period: 50s"},
		{"health_start_interval", "start_interval: 1s", "start_interval: 2s"},
		{"readiness_timeout", "readiness_timeout: 40s", "readiness_timeout: 50s"},
		{"restart_policy", "restart: unless-stopped", "restart: always"},
		{"restart_limit", "restart: unless-stopped", "restart: on-failure:3"},
		{"stop_signal", "stop_signal: SIGTERM", "stop_signal: SIGQUIT"},
		{"stop_signal_of_the_image", "    stop_signal: SIGTERM\n", ""},
		{"stop_timeout", "stop_timeout: 30s", "stop_timeout: 45s"},
		{"memory_limit", "mem_limit: 512MiB", "mem_limit: 1GiB"},
		{"no_memory_limit", "    mem_limit: 512MiB\n", ""},
		{"processor_limit", "cpus: 1.5", "cpus: 2"},
		{"process_limit", "pids_limit: 4096", "pids_limit: unlimited"},
		{"no_new_privileges", "no_new_privileges: true", "no_new_privileges: false"},
		{"cap_drop", "cap_drop: [ALL]", "cap_drop: []"},
		{"cap_add", "cap_add: [CHOWN]", "cap_add: [CHOWN, SETUID]"},
		{"read_only", "read_only: false", "read_only: true"},
		{"tmpfs_path", "tmpfs: [/tmp]", "tmpfs: [/var/tmp]"},
		{"tmpfs_size", "tmpfs: [/tmp]", "tmpfs: [{path: /tmp, size: 1MiB}]"},
		{"privileged", "read_only: false", "privileged: true\n    exceptions: [privileged]"},
		{"process_namespace", "read_only: false", "pid: host\n    exceptions: [host_pid]"},
		{"exception", "read_only: false", "exceptions: [privileged]"},
		{"logging_driver", "driver: local", "driver: json-file"},
		{"logging_option", "max-size: 20m", "max-size: 50m"},
		{"logging_of_the_engine", "driver: local\n      options: {max-size: 20m}", "driver: engine-default"},
		{"volume_source", "source: cache", "source: data"},
		{"volume_target", "target: /app/cache", "target: /app/tmp"},
		{"volume_access", "shared: true", "shared: true, read_only: true"},
		{"volume_shared", "shared: true}", "shared: false}"},
		{"volume_external", "shared: true", "shared: true, external: true"},
		{"new_volume", "- {source: cache, target: /app/cache, shared: true}", "- {source: cache, target: /app/cache, shared: true}\n      - /srv/data:/data:ro"},
		{"alias", "aliases: [shop]", "aliases: [shop, store]"},
		{"external_network", "external: [monitoring]", "external: [metrics]"},
	}
	base := hashOf(t, inventoryOfHash+serviceOfHash, "web1", nil)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := hashOf(t, inventoryOfHash+replaced(t, test.old, test.text), "web1", nil); got == base {
				t.Errorf("hash after the change: got the hash %s of the unchanged definition, want another", got)
			}
		})
	}
	t.Run("image_digest", func(t *testing.T) {
		got := hashOf(t, inventoryOfHash+serviceOfHash, "web1", func(r *Request) { r.Image.Reference = "registry.example.com/shop@" + otherDigest })
		if got == base {
			t.Errorf("hash with another image digest: got the hash of the first digest, want another")
		}
	})
	t.Run("timeout_of_the_project", func(t *testing.T) {
		text := inventoryOfHash + replaced(t, "    stop_timeout: 30s\n", "") + "deploy: {stop_timeout: 45s}\n"
		if got := hashOf(t, text, "web1", nil); got == base {
			t.Errorf("hash with another stop timeout of the project: got the hash of 30s, want another")
		}
	})
	t.Run("stable_period", func(t *testing.T) {
		// The running period belongs to a service without health.command.
		plain := "version: 1\nproject: shop\nservers:\n  web1: {host: 203.0.113.10}\nservices:\n  web:\n    health: {stable_period: "
		if a, b := hashOf(t, plain+"10s}\n", "web1", nil), hashOf(t, plain+"20s}\n", "web1", nil); a == b {
			t.Errorf("hashes with two stable periods: got the same, want two")
		}
		if a, b := hashOf(t, plain+"10s}\n", "web1", nil), hashOf(t, plain+"10s, disable: true}\n", "web1", nil); a == b {
			t.Errorf("hashes with and without health.disable: got the same, want two")
		}
	})
	t.Run("values_of_the_server", func(t *testing.T) {
		// REL-002-4: web2 is in the group eu and receives REGION.
		if got := hashOf(t, inventoryOfHash+serviceOfHash, "web2", nil); got == base {
			t.Errorf("hash on web2: got the hash of web1, want another, because server_environment gives web2 a further value")
		}
	})
}

// What does not enter the definition hash: none of these changes changes
// it.
//
// Spec: REL-002
func TestHash_UnchangedBy(t *testing.T) {
	base := hashOf(t, inventoryOfHash+serviceOfHash, "web1", nil)
	texts := []struct {
		name string
		text string
	}{
		// The order in which the configuration writes a map or a list
		// whose order decides nothing.
		{"order_of_the_variables", inventoryOfHash + replaced(t,
			"QUEUES: default\n      DATABASE_PASSWORD: {secret: db_password}", "DATABASE_PASSWORD: {secret: db_password}\n      QUEUES: default")},
		{"order_of_the_keys", inventoryOfHash + replaced(t, "    working_dir: /app\n", "") + "    working_dir: /app\n"},
		// A value that is written in another form.
		{"processor_limit_with_two_places", inventoryOfHash + replaced(t, "cpus: 1.5", "cpus: 1.50")},
		{"memory_limit_in_another_unit", inventoryOfHash + replaced(t, "mem_limit: 512MiB", "mem_limit: 524288KiB")},
		{"duration_in_another_unit", inventoryOfHash + replaced(t, "stop_timeout: 30s", "stop_timeout: 30000ms")},
		// A value that the built-in default gives as well.
		{"defaults_not_written", inventoryOfHash + replaced(t, "    restart: unless-stopped\n", "")},
		{"default_timeout_of_the_project", inventoryOfHash + replaced(t, "    stop_timeout: 30s\n", "") + "deploy: {stop_timeout: 30s}\n"},
		// What is no part of the container.
		{"needs_and_port", inventoryOfHash + replaced(t, "    needs: []\n    port: 3000\n", "    port: 8080\n")},
		{"replacement_mode", inventoryOfHash + replaced(t, "    port: 3000\n", "    replacement: stop-first\n")},
		{"retention", inventoryOfHash + serviceOfHash + "deploy: {keep_releases: 9}\n"},
		// The source of a secret, and so its value (REL-002-2).
		{"source_of_a_secret", strings.Replace(inventoryOfHash, "SHOP_DB_PASSWORD", "SHOP_ROTATED_PASSWORD", 1) + serviceOfHash},
		// The values of another server.
		{"values_of_another_group", inventoryOfHash + replaced(t, "eu: {REGION: eu}", "eu: {REGION: emea}")},
		{"values_of_another_server", inventoryOfHash + replaced(t, "eu: {REGION: eu}", "eu: {REGION: eu}\n      web2: {QUEUES: slow}")},
		// The inventory: another server, and the groups of a server while
		// its values stay.
		{"address_of_the_server", strings.Replace(inventoryOfHash, "203.0.113.10", "203.0.113.99", 1) + serviceOfHash},
	}
	for _, test := range texts {
		t.Run(test.name, func(t *testing.T) {
			if got := hashOf(t, test.text, "web1", nil); got != base {
				t.Errorf("hash after the change: got %s, want the hash %s of the unchanged definition", got, base)
			}
		})
	}

	// The order of a list whose order decides nothing: two orders of the
	// same entries give one hash.
	orders := []struct {
		name string
		old  string
		one  string
		two  string
	}{
		{"order_of_the_aliases", "aliases: [shop]", "aliases: [shop, app]", "aliases: [app, shop]"},
		{"order_of_the_capabilities", "cap_add: [CHOWN]", "cap_add: [CHOWN, SETUID]", "cap_add: [SETUID, CHOWN]"},
		{"order_of_the_external_networks", "external: [monitoring]", "external: [monitoring, backup]", "external: [backup, monitoring]"},
		{"order_of_the_tmpfs_paths", "tmpfs: [/tmp]", "tmpfs: [/tmp, /run/app]", "tmpfs: [/run/app, /tmp]"},
		{"order_of_the_labels", "labels: {com.example.team: storefront}", "labels: {a: \"1\", b: \"2\"}", "labels: {b: \"2\", a: \"1\"}"},
	}
	for _, test := range orders {
		t.Run(test.name, func(t *testing.T) {
			one := hashOf(t, inventoryOfHash+replaced(t, test.old, test.one), "web1", nil)
			two := hashOf(t, inventoryOfHash+replaced(t, test.old, test.two), "web1", nil)
			if one != two {
				t.Errorf("hashes of two orders: got %s and %s, want the same", one, two)
			}
			if one == base {
				t.Errorf("hash with a further entry: got the hash of the unchanged definition, want another")
			}
		})
	}

	requests := []struct {
		name   string
		change func(*Request)
	}{
		{"release_identifier", func(r *Request) { r.Release.ID = "20270101-000000-00000000" }},
		{"version", func(r *Request) { r.Release.Version = "1.4.0" }},
		{"repository_of_the_image", func(r *Request) { r.Image.Reference = "127.0.0.1:15050/shop@" + testDigest }},
		{"health_check_of_the_image", func(r *Request) { r.Image.HealthCheck, r.Image.StartPeriod = true, true }},
	}
	for _, test := range requests {
		t.Run(test.name, func(t *testing.T) {
			if got := hashOf(t, inventoryOfHash+serviceOfHash, "web1", test.change); got != base {
				t.Errorf("hash after the change: got %s, want the hash %s of the unchanged definition", got, base)
			}
		})
	}

	// The name of the server: two servers with the same values have the
	// same hash, although STARSHIFT_SERVER differs.
	t.Run("name_of_the_server", func(t *testing.T) {
		text := strings.Replace(inventoryOfHash, "groups: [web]}", "groups: [web, eu]}", 1) + serviceOfHash
		if a, b := hashOf(t, text, "web1", nil), hashOf(t, text, "web2", nil); a != b {
			t.Errorf("hashes of two servers with the same values: got %s and %s, want the same", a, b)
		}
	})
	// The name of the project and environment is no value of the
	// definition by itself; it is part of the names of the networks and
	// the managed volumes, which are.
	t.Run("name_of_the_project_through_the_networks", func(t *testing.T) {
		if got := hashOf(t, strings.Replace(inventoryOfHash, "project: shop", "project: store", 1)+serviceOfHash, "web1", nil); got == base {
			t.Errorf("hash in another project: got the same hash, want another, because the default network has another name")
		}
	})
}

// The test vectors of the definition hash: the canonical form of the
// definition of one service on two servers that receive different values
// from server_environment, and after one of them has changed its group.
// Each hash is the SHA-256 digest of the stored canonical form, computed
// here without the code under test.
//
// Spec: REL-002
func TestHash_Vectors(t *testing.T) {
	const service = `services:
  worker:
    servers: [workers]
    command: [bin/worker]
    environment:
      QUEUES: default
    server_environment:
      eu: {REGION: eu, QUEUES: "default,slow"}
`
	before := "version: 1\nproject: shop\nservers:\n  web1: {host: 203.0.113.10, groups: [workers]}\n  web2: {host: 203.0.113.11, groups: [workers, eu]}\n" + service
	// web2 has left the group eu, and the configuration of the service is
	// unchanged.
	after := "version: 1\nproject: shop\nservers:\n  web1: {host: 203.0.113.10, groups: [workers, eu]}\n  web2: {host: 203.0.113.11, groups: [workers]}\n" + service
	vectors := []struct {
		name   string
		text   string
		server string
	}{
		{"web1", before, "web1"},
		{"web2", before, "web2"},
		{"web1_after_the_change_of_groups", after, "web1"},
		{"web2_after_the_change_of_groups", after, "web2"},
	}
	hashes := map[string]string{}
	var list strings.Builder
	for _, vector := range vectors {
		c := resolve(t, vector.text).build(t, "worker", vector.server)
		canonical := c.Definition.Canonical()
		golden(t, "hash/"+vector.name+".canonical.json", append(canonical, '\n'))
		sum := sha256.Sum256(canonical)
		if want := "1:" + hex.EncodeToString(sum[:]); c.Hash != want {
			t.Errorf("hash of %s: got %s, want %s, the SHA-256 digest of the canonical form", vector.name, c.Hash, want)
		}
		hashes[vector.name] = c.Hash
		list.WriteString(vector.name + " " + c.Hash + "\n")
	}
	golden(t, "hash/hashes.golden", []byte(list.String()))
	// REL-002-4 and REL-002-6: the hashes of the two servers differ, and a
	// server that changes its group takes the hash of the values it then
	// receives.
	if hashes["web1"] == hashes["web2"] {
		t.Errorf("hashes of web1 and web2: got the same, want two")
	}
	if hashes["web1_after_the_change_of_groups"] != hashes["web2"] || hashes["web2_after_the_change_of_groups"] != hashes["web1"] {
		t.Errorf("hashes after the change of groups: got %v, want the two hashes exchanged", hashes)
	}
}

// The canonical form is one text for one definition: its members are
// ordered by their names, it holds no white space outside strings, and a
// string is escaped in one way.
//
// Spec: REL-002
func TestCanonical_Form(t *testing.T) {
	d := Definition{
		ImageDigest: testDigest,
		Entrypoint:  []string{},
		Command:     []string{"say", "a \"quoted\" word", "back\\slash", "tab\there", "line\nfeed", "é ✓ <&>", "\x01"},
		Environment: []Variable{{Name: "B", Value: "2"}, {Name: "A", Secret: "token"}},
		Labels:      map[string]string{"z": "last", "a": "first"},
		Health:      Health{ReadinessTimeout: Duration(90_000_000_000)},
		Stop:        Stop{Timeout: Duration(30_000_000_000)},
		Resources:   Resources{PidsLimit: 4096},
		Safety:      Safety{CapDrop: []string{"NET_RAW", "ALL", "NET_RAW"}},
		Logging:     Logging{Driver: "local"},
		Networks:    []Network{{Name: "monitoring"}, {Name: "shop-default-default", Aliases: []string{"web", "app"}, GatewayPriority: PriorityDefault}},
		Mounts:      []Mount{{Type: MountTmpfs, Target: "/tmp", Size: 1024}, {Type: MountBind, Source: "/srv", Target: "/data", ReadOnly: true}},
	}
	const want = `{"command":["say","a \"quoted\" word","back\\slash","tab\u0009here","line\u000afeed","é ✓ <&>","\u0001"],` +
		`"entrypoint":[],` +
		`"environment":[{"name":"A","secret":"token","value":""},{"name":"B","secret":"","value":"2"}],` +
		`"health":{"command":null,"disable":false,"interval":"0s","readiness_timeout":"1m30s","retries":0,"shell":false,` +
		`"stable_period":"0s","start_interval":"0s","start_period":"0s","timeout":"0s"},` +
		`"hostname":"",` +
		`"image_digest":"sha256:1111111111111111111111111111111111111111111111111111111111111111",` +
		`"init":false,` +
		`"labels":{"a":"first","z":"last"},` +
		`"logging":{"driver":"local","options":{}},` +
		`"mounts":[{"external":false,"read_only":true,"shared":false,"size":0,"source":"/srv","target":"/data","type":"bind"},` +
		`{"external":false,"read_only":false,"shared":false,"size":1024,"source":"","target":"/tmp","type":"tmpfs"}],` +
		`"networks":[{"aliases":["app","web"],"gateway_priority":100,"name":"shop-default-default"},{"aliases":[],"gateway_priority":0,"name":"monitoring"}],` +
		`"resources":{"memory":0,"nano_cpus":0,"pids_limit":4096},` +
		`"restart":{"policy":"","retries":0},` +
		`"safety":{"cap_add":[],"cap_drop":["ALL","NET_RAW"],"exceptions":[],"no_new_privileges":false,"pid":"","privileged":false,"read_only":false},` +
		`"stop":{"signal":"","timeout":"30s"},` +
		`"user":"",` +
		`"working_dir":""}`
	got := string(d.Canonical())
	if got != want {
		t.Errorf("canonical form:\n got %s\nwant %s", got, want)
	}
	sum := sha256.Sum256([]byte(want))
	if hash, wantHash := d.Hash(), "1:"+hex.EncodeToString(sum[:]); hash != wantHash {
		t.Errorf("hash: got %s, want %s", hash, wantHash)
	}
}

// generic decodes a JSON text into maps, lists and scalars.
func generic(t *testing.T, text []byte) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(text, &value); err != nil {
		t.Fatalf("decode %s: got %v, want no error", text, err)
	}
	return value
}

// The canonical form holds exactly the members of the JSON form of the
// definition, with the same values: what a release record holds is what
// the hash covers, so that a hash can be computed again from a record.
//
// Spec: REL-002
func TestCanonical_HoldsTheRecordedDefinition(t *testing.T) {
	files := []string{"minimal", "process", "environment_with_a_secret", "health_command_in_a_shell", "resources_and_safety", "exceptions", "storage_and_networks", "stateful"}
	for _, name := range files {
		t.Run(name, func(t *testing.T) {
			var stored struct {
				Hash       string
				Definition json.RawMessage
			}
			text := readGolden(t, "definition/"+name+".golden.json")
			if err := json.Unmarshal(text, &stored); err != nil {
				t.Fatalf("read the golden file: got %v, want no error", err)
			}
			d, err := Decode(stored.Definition)
			if err != nil {
				t.Fatalf("Decode: got error %v, want the definition", err)
			}
			if !reflect.DeepEqual(generic(t, d.Canonical()), generic(t, stored.Definition)) {
				t.Errorf("canonical form:\n got %s\nwant the members and values of %s", d.Canonical(), stored.Definition)
			}
			// The hash of the recorded definition is the recorded hash.
			if got := d.Hash(); got != stored.Hash {
				t.Errorf("hash of the recorded definition: got %s, want %s", got, stored.Hash)
			}
			encoded, err := d.Encode()
			if err != nil {
				t.Fatalf("Encode: got error %v, want the JSON form", err)
			}
			again, err := Decode(encoded)
			if err != nil || !reflect.DeepEqual(again, d) {
				t.Errorf("Decode of the encoded definition: got %+v and error %v, want %+v", again, err, d)
			}
		})
	}
}

func TestDecode(t *testing.T) {
	t.Run("unknown_member_is_ignored", func(t *testing.T) {
		d, err := Decode([]byte(`{"image_digest":"` + testDigest + `","later":{"a":1},"stop":{"timeout":"45s"}}`))
		if err != nil {
			t.Fatalf("Decode: got error %v, want the definition", err)
		}
		if d.ImageDigest != testDigest || d.Stop.Timeout != Duration(45_000_000_000) {
			t.Errorf("definition: got %+v, want the digest and the stop timeout", d)
		}
		// The definition is in its normal form.
		if d.Environment == nil || d.Labels == nil || d.Networks == nil || d.Mounts == nil || d.Safety.CapDrop == nil || d.Entrypoint != nil {
			t.Errorf("definition: got %+v, want empty lists and maps in place of null, and a null entry point", d)
		}
	})
	for name, text := range map[string]string{
		"no_json":            `{"image_digest":`,
		"duration_as_number": `{"stop":{"timeout":30}}`,
		"duration_malformed": `{"stop":{"timeout":"half a minute"}}`,
		"wrong_type":         `{"labels":["a"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Decode([]byte(text)); err == nil {
				t.Errorf("Decode(%s): got no error, want one", text)
			}
		})
	}
}

// Spec: REL-002
func TestParseHash(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	tests := []struct {
		text string
		want Hash
		ok   bool
	}{
		{"1:" + digest, Hash{Scheme: 1, Digest: digest}, true},
		{"2:" + digest, Hash{Scheme: 2, Digest: digest}, true},
		{"12:" + digest, Hash{Scheme: 12, Digest: digest}, true},
		{"", Hash{}, false},
		{digest, Hash{}, false},
		{":" + digest, Hash{}, false},
		{"0:" + digest, Hash{}, false},
		{"01:" + digest, Hash{}, false},
		{"-1:" + digest, Hash{}, false},
		{"+1:" + digest, Hash{}, false},
		{"one:" + digest, Hash{}, false},
		{"1:" + digest[:63], Hash{}, false},
		{"1:" + digest + "a", Hash{}, false},
		{"1:" + strings.ToUpper(digest), Hash{}, false},
		{"1:" + strings.Repeat("g", 64), Hash{}, false},
		{"sha256:" + digest, Hash{}, false},
		{"1234567890:" + digest, Hash{}, false},
	}
	for _, test := range tests {
		got, ok := ParseHash(test.text)
		if got != test.want || ok != test.ok {
			t.Errorf("ParseHash(%q): got %+v and %t, want %+v and %t", test.text, got, ok, test.want, test.ok)
		}
		if ok && got.String() != test.text {
			t.Errorf("ParseHash(%q) written again: got %q, want the text", test.text, got.String())
		}
	}
}

func TestDigest(t *testing.T) {
	tests := []struct {
		reference string
		want      string
		ok        bool
	}{
		{testImage, testDigest, true},
		{"127.0.0.1:15050/shop@" + testDigest, testDigest, true},
		{"shop:1.4.0@" + testDigest, testDigest, true},
		{"registry.example.com/shop:1.4.0", "", false},
		{"registry.example.com/shop", "", false},
		{"@" + testDigest, "", false},
		{testDigest, "", false},
		{"shop@sha512:" + strings.Repeat("1", 64), "", false},
		{"shop@sha256:" + strings.Repeat("1", 63), "", false},
		{"shop@sha256:" + strings.Repeat("A", 64), "", false},
		{"", "", false},
	}
	for _, test := range tests {
		got, ok := Digest(test.reference)
		if got != test.want || ok != test.ok {
			t.Errorf("Digest(%q): got %q and %t, want %q and %t", test.reference, got, ok, test.want, test.ok)
		}
	}
}
