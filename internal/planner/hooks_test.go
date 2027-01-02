package planner

import (
	"reflect"
	"strings"
	"testing"
)

// shopEntries has hook entries on the operator machine and in the new
// release, and a service that receives secrets in its environment, for
// one server more than for the others.
const shopEntries = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
secrets:
  api_key: {environment: SHOP_API_KEY}
  chat_webhook: {environment: SHOP_CHAT_WEBHOOK}
  database_url: {environment: SHOP_DATABASE_URL}
  replica_url: {environment: SHOP_REPLICA_URL}
  unused: {environment: SHOP_UNUSED}
services:
  web:
    servers: [web1, web2]
    command: [bin/web]
    environment:
      DATABASE_URL: {secret: database_url}
    server_environment:
      web2:
        REPLICA_URL: {secret: replica_url}
  worker:
    servers: [web1, web2]
    command: [bin/worker]
hooks:
  pre-deploy:
    - bin/announce
  pre-switch:
    - {name: migrate, run: bin/migrate, in: release, service: web}
    - {run: bin/import, in: release, service: web, secrets: [database_url, api_key]}
    - {name: local, run: bin/check, secrets: [api_key]}
  post-deploy:
    - {name: notify, run: bin/notify, secrets: [chat_webhook]}
`

// The plan names the secrets that each hook entry receives and, for an
// entry that runs in the new release, which of them come from its base
// service as the configuration applies to the server of the entry. It
// names no secret that no entry receives, and the plan of a rollback
// holds no pre-switch entry.
//
// Spec: HKS-008, HKS-010, REL-013
func TestPlan_SecretsOfTheEntries(t *testing.T) {
	web := func(server, entry string, secrets, service []string) HookEntry {
		return HookEntry{Entry: entry, In: "release", Service: "web", Server: server, Secrets: secrets, FromService: service}
	}
	before := HookPoint{Point: "pre-deploy", Entries: []HookEntry{{Entry: "pre-deploy[1]", In: "local"}}}
	after := HookPoint{Point: "post-deploy", Entries: []HookEntry{{Entry: "notify", In: "local", Secrets: []string{"chat_webhook"}}}}
	local := HookEntry{Entry: "local", In: "local", Secrets: []string{"api_key"}}
	tests := []struct {
		name    string
		servers []string
		want    []HookPoint
		line    string
	}{
		{
			name: "every_server",
			want: []HookPoint{before, {Point: "pre-switch", Entries: []HookEntry{
				web("web1", "migrate", []string{"database_url"}, []string{"database_url"}),
				web("web1", "pre-switch[2]", []string{"api_key", "database_url"}, []string{"database_url"}),
				local,
			}}, after},
			line: "pre-switch: pre-switch[2] in a container of web of the new release on web1; secrets api_key, database_url (from web: database_url)",
		},
		{
			name:    "one_server",
			servers: []string{"web2"},
			want: []HookPoint{before, {Point: "pre-switch", Entries: []HookEntry{
				web("web2", "migrate", []string{"database_url", "replica_url"}, []string{"database_url", "replica_url"}),
				web("web2", "pre-switch[2]", []string{"api_key", "database_url", "replica_url"}, []string{"database_url", "replica_url"}),
				local,
			}}, after},
			line: "pre-deploy: pre-deploy[1] on the operator machine; no secrets",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, plan := planned(t, load(t, shopEntries).request(t, tt.servers, nil))
			if !reflect.DeepEqual(plan.Hooks, tt.want) {
				t.Errorf("hook entries:\n got %+v\nwant %+v", plan.Hooks, tt.want)
			}
			if text := plan.Text(); !strings.Contains(text, "\n  - "+tt.line+"\n") || strings.Contains(text, "unused") {
				t.Errorf("text of the plan: got\n%s\nwant the line %q and no secret that nothing refers to", text, tt.line)
			}
		})
	}
	loaded := load(t, shopEntries)
	request := loaded.request(t, nil, nil)
	if got, want := hooksOf(request.Effective, request.Inventory, request.Scope, rollbackHookPoints()), []HookPoint{before, after}; !reflect.DeepEqual(got, want) {
		t.Errorf("hook entries of a rollback:\n got %+v\nwant %+v", got, want)
	}
}

// Without the key service the base service of an entry is the only
// application service, and a service that the run does not select is a
// base service too.
//
// Spec: HKS-008, HKS-010
func TestPlan_BaseServiceOfAnEntry(t *testing.T) {
	only := strings.Replace(strings.Replace(shopEntries, "  worker:\n    servers: [web1, web2]\n    command: [bin/worker]\n", "", 1), ", service: web", "", 2)
	plans := map[string]*Plan{}
	_, plans["only_service"] = planned(t, load(t, only).request(t, nil, nil))
	_, plans["not_selected"] = planned(t, load(t, shopEntries).request(t, nil, []string{"worker"}))
	for name, plan := range plans {
		entry := plan.Hooks[1].Entries[0]
		if entry.Service != "web" || entry.Server != "web1" || !reflect.DeepEqual(entry.Secrets, []string{"database_url"}) {
			t.Errorf("%s: got %+v, want web on web1 with database_url", name, entry)
		}
	}
}

// The text and the JSON form of a plan state the recorded state of each
// pre-switch entry and whether it runs, and nothing of it for the other
// hook points and for a plan that read no gate.
//
// Spec: REL-013, HKS-015
func TestPlan_RecordedStateOfTheEntries(t *testing.T) {
	_, plan := planned(t, load(t, shopEntries).request(t, nil, nil))
	states := map[string]Recorded{"migrate": RecordedCompleted, "pre-switch[2]": RecordedFailed, "local": RecordedUnknown}
	for _, point := range plan.Document().Hooks {
		for _, entry := range point.Declared {
			if entry.Recorded != nil || entry.WouldRun != nil {
				t.Errorf("%s without a gate: got %v and %v, want null", entry.Entry, entry.Recorded, entry.WouldRun)
			}
		}
	}
	plan.Record(func(entry string) Recorded { return states[entry] })
	runs := map[string]bool{"migrate": false, "pre-switch[2]": true, "local": false}
	for _, point := range plan.Document().Hooks {
		for _, entry := range point.Declared {
			want, is := states[entry.Entry]
			switch {
			case !is && (entry.Recorded != nil || entry.WouldRun != nil):
				t.Errorf("%s: got a recorded state, want none", entry.Entry)
			case is && (entry.Recorded == nil || *entry.Recorded != string(want) || entry.WouldRun == nil || *entry.WouldRun != runs[entry.Entry]):
				t.Errorf("%s: got %+v, want %s and %t", entry.Entry, entry, want, runs[entry.Entry])
			}
		}
	}
	text := plan.Text()
	for _, want := range []string{"so it does not run again\n", "recorded as failed for the release, so it runs again\n", "its outcome is unknown, so the deployment is refused\n"} {
		if strings.Count(text, want) != 1 {
			t.Errorf("text of the plan: got\n%s\nwant %q once", text, want)
		}
	}
}
