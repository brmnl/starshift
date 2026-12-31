package trafficswitch

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/caddy/internal/pointer"
)

// Caddy is stopped and started again. It comes up with what the pointer
// file says, without a request to load it, and with an empty table: the
// targets of the earlier process are idle.
//
// Spec: ING-015, ING-049
func TestRestart(t *testing.T) {
	_, port := startBackends(t, oldAlias, newAlias)
	p := start(t, port)
	p.serves("/", oldAlias)
	before := p.switchTo(newAlias)
	instance := p.state().Instance

	p.stop()
	// The file changes while Caddy does not run, and nothing tells it.
	p.writePointer(shop, web, oldAlias+"\n")
	p.run(one())

	state := p.state()
	if state.Instance == instance || state.Instance == "" {
		t.Errorf("instance after the restart: got %q, want another value than %q", state.Instance, instance)
	}
	current := p.current()
	if current.Upstream != oldAlias || current.Leases != 0 || strings.HasPrefix(current.ID, instance) {
		t.Errorf("current target after the restart: got %+v, want %s with an identity of the new instance", current, oldAlias)
	}
	if got := p.stateOf(shop); got.Fault != nil || len(got.Draining) != 0 {
		t.Errorf("state after the restart: got %+v, want no fault and no draining target", got)
	}
	p.serves("/", oldAlias)
	// The identities that the earlier process gave name nothing now.
	for _, target := range []string{before.Current.ID, before.Replaced.ID} {
		if got := p.idleOf(shop, target, MaxWait); !got.Idle || got.Known || got.Leases != 0 {
			t.Errorf("idle of the target %s of the earlier process: got %+v, want idle and not known", target, got)
		}
	}
}

// The configuration of Caddy is reloaded while a request is in progress on a
// container that a traffic switch took out of the routes, and while starshift
// waits for the answer "idle". The table, the count of the request and the
// wait outlast the reload, and every pointer file is read again.
//
// Spec: ING-032, ING-049
func TestReload(t *testing.T) {
	backends, port := startBackends(t, oldAlias, newAlias, thirdAlias)
	p := start(t, port)
	before := p.current()

	rest := p.stream(t.Context())
	// A reload does not wait for the requests of the earlier configuration:
	// Caddy gives the handlers of that configuration up while the response
	// is still passed on.
	layout := one()
	layout.second = true
	p.run(layout)
	if got := p.current(); got != (targetInfo{ID: before.ID, Upstream: oldAlias, Leases: 1}) {
		t.Errorf("current target after the reload: got %+v, want the same target with the lease of the stream", got)
	}
	p.switchTo(newAlias)
	p.held(before.ID)

	// The pointer file is replaced, and nothing asks the module to load it:
	// the next reload reads it.
	p.writePointer(shop, web, thirdAlias+"\n")

	// A wait for "idle" is open while the configuration is loaded again.
	// The question is repeated as starshift repeats it.
	type waited struct {
		answer    idleAnswer
		questions int
	}
	asked := make(chan struct{})
	waiting := make(chan waited, 1)
	go func() {
		var w waited
		defer func() { waiting <- w }()
		for deadline := time.Now().Add(patience); time.Now().Before(deadline); {
			if w.questions == 0 {
				close(asked)
			}
			w.questions++
			if w.answer = p.idleOf(shop, before.ID, MaxWait); w.answer.Idle {
				return
			}
		}
	}()
	<-asked
	// The administration endpoint has the request a moment later.
	time.Sleep(200 * time.Millisecond)
	p.run(one())
	// Without its own route the path is answered by the service, whose
	// pointer file the reload has read.
	p.await("/second", thirdAlias)
	if got := p.current(); got.Upstream != thirdAlias {
		t.Errorf("current target after the second reload: got %+v, want %s, which the pointer file names", got, thirdAlias)
	}
	p.held(before.ID)
	select {
	case got := <-waiting:
		t.Fatalf("the wait for idle ended while the request was in progress: %+v", got)
	default:
	}

	backends[oldAlias].end()
	if got, err := rest(); err != nil || got != "last "+oldAlias+"\n" {
		t.Errorf("rest of the stream: got %q and error %v, want the last line of %s", got, err, oldAlias)
	}
	got := receive(t, waiting, "the answer to the wait for idle")
	if !got.answer.Idle || got.answer.Leases != 0 {
		t.Errorf("wait for idle across a reload: got %+v, want idle", got)
	}
	t.Logf("the wait for idle was answered after %d questions", got.questions)
}

// Pointer files that are missing, damaged, too large or links are loaded in
// a running ingress. Nothing changes: requests go to the target that was
// read last, "load" answers 422, and the fault is reported.
//
// Spec: ING-019, ING-049
func TestDamagedFile_InARunningIngress(t *testing.T) {
	_, port := startBackends(t, oldAlias, newAlias)
	p := start(t, port)
	before := p.current()
	file := filepath.Join(p.directory, shop, web)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte(newAlias+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	remove := func(t *testing.T) {
		t.Helper()
		if err := os.RemoveAll(file); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name    string
		arrange func(t *testing.T)
		code    string
	}{
		{name: "empty", arrange: func(*testing.T) { p.writePointer(shop, web, "") }, code: pointer.CodeMalformed},
		{name: "cut_short", arrange: func(*testing.T) { p.writePointer(shop, web, newAlias) }, code: pointer.CodeMalformed},
		{name: "two_lines", arrange: func(*testing.T) { p.writePointer(shop, web, newAlias+"\n"+oldAlias+"\n") }, code: pointer.CodeMalformed},
		{name: "no_host_name", arrange: func(*testing.T) { p.writePointer(shop, web, "{env.HOME}\n") }, code: pointer.CodeMalformed},
		{name: "too_large", arrange: func(*testing.T) { p.writePointer(shop, web, strings.Repeat("a", 1<<20)+"\n") }, code: pointer.CodeTooLarge},
		{name: "missing", arrange: remove, code: pointer.CodeMissing},
		{
			name: "link", code: pointer.CodeNotRegular,
			arrange: func(t *testing.T) {
				t.Helper()
				remove(t)
				if err := os.Symlink(outside, file); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "directory", code: pointer.CodeNotRegular,
			arrange: func(t *testing.T) {
				t.Helper()
				remove(t)
				if err := os.Mkdir(file, 0o750); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	faulty := func(t *testing.T, code string) {
		t.Helper()
		state := p.stateOf(shop)
		if state == nil || state.Current == nil || *state.Current != before {
			t.Errorf("current target: got %+v, want %+v unchanged", state, before)
		}
		if state.Fault == nil || state.Fault.Code != code || !strings.Contains(state.Fault.Message, shop+"/"+web) {
			t.Errorf("fault of the service: got %+v, want the code %s and the name of the file", state.Fault, code)
		}
		p.serves("/", oldAlias)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.arrange(t)
			p.loadFails(http.StatusUnprocessableEntity, tt.code)
			faulty(t, tt.code)
		})
	}

	// A reload of the configuration reads the file as well, and keeps the
	// target when it cannot.
	layout := one()
	layout.second = true
	p.run(layout)
	faulty(t, pointer.CodeNotRegular)

	// The file is written new: the fault is gone.
	if err := os.RemoveAll(file); err != nil {
		t.Fatal(err)
	}
	answer := p.switchTo(newAlias)
	if answer.Replaced == nil || answer.Replaced.ID != before.ID {
		t.Errorf("replaced target after the repair: got %+v, want %s", answer.Replaced, before.ID)
	}
	if got := p.stateOf(shop); got.Fault != nil {
		t.Errorf("fault after the repair: got %+v, want none", got.Fault)
	}
	p.serves("/", newAlias)
}

// An ingress starts with a pointer file that is missing or damaged. The
// configuration is loaded all the same, the routes of that service answer
// 503 until the file is read with success, and other services are not
// affected.
//
// Spec: ING-019, ING-049
func TestDamagedFile_AtTheStart(t *testing.T) {
	tests := []struct {
		name    string
		content string
		missing bool
		code    string
	}{
		{name: "missing", missing: true, code: pointer.CodeMissing},
		{name: "cut_short", content: oldAlias, code: pointer.CodeMalformed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, port := startBackends(t, oldAlias, newAlias)
			p := newProxy(t, port)
			p.writePointer(blog, web, newAlias+"\n")
			if !tt.missing {
				p.writePointer(shop, web, tt.content)
			}
			p.run(layout{routes: []served{{prefix: "/blog", app: blog, service: web}, {app: shop, service: web}}})

			got, err := p.get(t.Context(), "/", "x")
			if err != nil || got.status != http.StatusServiceUnavailable {
				t.Errorf("request for a service without a target: got %+v and error %v, want status 503", got, err)
			}
			state := p.stateOf(shop)
			if state == nil || state.Current != nil || len(state.Draining) != 0 || state.Fault == nil || state.Fault.Code != tt.code {
				t.Errorf("state of the service: got %+v, want no target and the fault %s", state, tt.code)
			}
			// The service of the other application answers.
			p.serves("/blog", newAlias)

			answer := p.switchTo(oldAlias)
			if answer.Replaced != nil {
				t.Errorf("first load: got the replaced target %+v, want none", answer.Replaced)
			}
			p.serves("/", oldAlias)
		})
	}
}

// A route is removed and added again by two changes of the configuration
// while a request of the removed route is in progress. The module reports
// the request until it has ended.
//
// Spec: ING-049
func TestRouteRemovedAndAddedAgain(t *testing.T) {
	removed := layout{second: true}

	t.Run("upgraded_connection_that_outlasts_the_route", func(t *testing.T) {
		backends, port := startBackends(t, oldAlias, newAlias)
		p := newProxy(t, port)
		// The reverse proxy keeps the upgraded connections of a
		// configuration that is no longer in use for this time. The test
		// closes its connection long before.
		p.streamCloseDelay = 4 * patience
		p.writePointer(shop, web, oldAlias+"\n")
		p.run(one())
		before := p.current()
		connection := p.upgrade(backends[oldAlias])
		connection.echo("before the removal")

		// The route is removed. No configuration names the service now, and
		// its connection keeps it in the table.
		p.run(removed)
		if got := p.stateOf(shop); got == nil || got.Current == nil || *got.Current != (targetInfo{ID: before.ID, Upstream: oldAlias, Leases: 1}) {
			t.Fatalf("state while the route is removed: got %+v, want the target with the lease of the connection", got)
		}
		p.held(before.ID)
		connection.echo("while the route is removed")

		// The route returns and finds the same entry with its lease.
		p.run(one())
		if got := p.current(); got != (targetInfo{ID: before.ID, Upstream: oldAlias, Leases: 1}) {
			t.Errorf("current target after the route returned: got %+v, want the same target with its lease", got)
		}
		answer := p.switchTo(newAlias)
		if answer.Replaced == nil || *answer.Replaced != (targetInfo{ID: before.ID, Upstream: oldAlias, Leases: 1}) {
			t.Errorf("replaced target: got %+v, want the old target with 1 lease", answer.Replaced)
		}
		p.held(before.ID)
		connection.echo("after the switch")
		connection.close()
		p.freed(before.ID)
	})

	t.Run("connection_that_ends_while_the_route_is_removed", func(t *testing.T) {
		backends, port := startBackends(t, oldAlias, newAlias)
		p := newProxy(t, port)
		p.streamCloseDelay = 4 * patience
		p.writePointer(shop, web, oldAlias+"\n")
		p.run(one())
		before := p.current()
		instance := p.state().Instance
		connection := p.upgrade(backends[oldAlias])

		p.run(removed)
		p.held(before.ID)
		connection.close()
		p.freed(before.ID)
		// The last request has ended: the service leaves the table, and the
		// table is empty.
		for deadline := time.Now().Add(patience); ; {
			state := p.state()
			if len(state.Services) == 0 && state.Instance == "" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("state after the last request of a removed route: got %+v, want an empty table", state)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := p.idleOf(shop, before.ID, MaxWait); !got.Idle || got.Known {
			t.Errorf("idle for a service that is not in the table: got %+v, want idle and not known", got)
		}
		p.loadFails(http.StatusNotFound, codeUnknownService)

		// The route returns: a new entry reads the pointer file.
		p.writePointer(shop, web, newAlias+"\n")
		p.run(one())
		current := p.current()
		if current.Upstream != newAlias || current.ID == before.ID || strings.HasPrefix(current.ID, instance) {
			t.Errorf("current target after the route returned: got %+v, want %s with a new identity", current, newAlias)
		}
		p.serves("/", newAlias)
		if got := p.idleOf(shop, before.ID, 0); !got.Idle || got.Known {
			t.Errorf("idle of the target of the earlier entry: got %+v, want idle and not known", got)
		}
	})

	t.Run("response_in_progress", func(t *testing.T) {
		backends, port := startBackends(t, oldAlias, newAlias)
		p := start(t, port)
		before := p.current()
		rest := p.stream(t.Context())

		// Caddy gives the handler of the removed route up while its
		// response is still passed on.
		p.run(removed)
		if got := p.stateOf(shop); got == nil || got.Current == nil || *got.Current != (targetInfo{ID: before.ID, Upstream: oldAlias, Leases: 1}) {
			t.Fatalf("state while the route is removed: got %+v, want the target with the lease of the response", got)
		}
		p.held(before.ID)

		p.run(one())
		if got := p.current(); got != (targetInfo{ID: before.ID, Upstream: oldAlias, Leases: 1}) {
			t.Errorf("current target after the route returned: got %+v, want the same target with its lease", got)
		}
		p.switchTo(newAlias)
		p.held(before.ID)
		backends[oldAlias].end()
		if got, err := rest(); err != nil || got != "last "+oldAlias+"\n" {
			t.Errorf("rest of the stream: got %q and error %v, want the last line of %s", got, err, oldAlias)
		}
		p.freed(before.ID)
	})
}

// Two projects have a service of the same name. Neither sees the targets,
// the counts or the pointer file of the other, and no name reaches a file
// outside its own.
//
// Spec: ING-049
func TestTwoProjects(t *testing.T) {
	backends, port := startBackends(t, oldAlias, newAlias, thirdAlias)
	p := newProxy(t, port)
	p.writePointer(shop, web, oldAlias+"\n")
	p.writePointer(blog, web, newAlias+"\n")
	both := layout{routes: []served{{prefix: "/blog", app: blog, service: web}, {app: shop, service: web}}}
	p.run(both)

	p.serves("/", oldAlias)
	p.serves("/blog", newAlias)
	state := p.state()
	if len(state.Services) != 2 || state.Services[0].App != blog || state.Services[1].App != shop ||
		state.Services[0].File != blog+"/"+web || state.Services[1].File != shop+"/"+web {
		t.Fatalf("services of the state: got %+v, want the service of each application with its own file", state.Services)
	}
	ofBlog, ofShop := *state.Services[0].Current, *state.Services[1].Current
	if ofBlog.ID == ofShop.ID {
		t.Errorf("identities of the two targets: got %q twice, want two", ofBlog.ID)
	}

	// A connection of the blog is open while the shop is switched.
	connection := p.upgradeAt("/blog/upgrade", backends[newAlias])
	// The pointer file of the blog is replaced, and only the shop is
	// loaded: the load of one service reads no file of another.
	p.writePointer(blog, web, thirdAlias+"\n")
	answer := p.switchOf(shop, web, thirdAlias)
	if answer.Replaced == nil || answer.Replaced.ID != ofShop.ID || len(answer.Draining) != 0 {
		t.Errorf("answer to the load of the shop: got %+v, want its own target replaced and nothing draining", answer)
	}
	p.serves("/", thirdAlias)
	p.serves("/blog", newAlias)
	if got := p.stateOf(blog); got == nil || *got.Current != (targetInfo{ID: ofBlog.ID, Upstream: newAlias, Leases: 1}) {
		t.Errorf("state of the blog after the switch of the shop: got %+v, want its target unchanged with the lease of its connection", got)
	}
	connection.echo("after the switch of the other application")

	// A question of one application for the target of the other learns
	// nothing about it.
	if got := p.idleOf(shop, ofBlog.ID, 0); got.Known || got.Leases != 0 {
		t.Errorf("idle of the target of the blog, asked for the shop: got %+v, want not known and no count", got)
	}
	if got := p.idleOf(blog, ofBlog.ID, 0); !got.Known || !got.Current || got.Leases != 1 {
		t.Errorf("idle of the target of the blog: got %+v, want current with 1 lease", got)
	}
	connection.close()

	// No name leaves the directory of its application.
	for _, name := range []string{"../" + blog, blog + "/../" + shop, ".", "..", ".hidden", "/etc", shop + "/" + web, "Shop", ""} {
		status, _, content := p.call(http.MethodPost, pathLoad+query(name, web), nil)
		var refused errorAnswer
		decode(t, content, &refused)
		if status != http.StatusBadRequest || refused.Error.Code != codeApp {
			t.Errorf("load with the application %q: got status %d and %+v, want status 400 and the code %s", name, status, refused, codeApp)
		}
		status, _, content = p.call(http.MethodPost, pathLoad+query(shop, name), nil)
		decode(t, content, &refused)
		if status != http.StatusBadRequest || refused.Error.Code != codeService {
			t.Errorf("load with the service %q: got status %d and %+v, want status 400 and the code %s", name, status, refused, codeService)
		}
	}
	// A directory of an application that is a link to that of another is
	// refused.
	if err := os.RemoveAll(filepath.Join(p.directory, shop)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(blog, filepath.Join(p.directory, shop)); err != nil {
		t.Fatal(err)
	}
	p.loadFails(http.StatusUnprocessableEntity, pointer.CodeNotRegular)
	p.serves("/", thirdAlias)

	// A configuration with such a name, with another directory or of
	// another line is refused as a whole, and the running one stays.
	refused := []struct {
		name   string
		layout layout
		want   string
	}{
		{name: "application_with_separator", layout: layout{routes: []served{{app: "../" + blog, service: web}}}, want: "name of the application"},
		{name: "service_with_dot", layout: layout{routes: []served{{app: shop, service: ".web"}}}, want: "name of the service"},
		{name: "second_directory", layout: layout{routes: both.routes, directory: t.TempDir()}, want: "another directory"},
		{name: "relative_directory", layout: layout{routes: both.routes, directory: "upstreams"}, want: "absolute path"},
		{name: "another_line", layout: layout{routes: both.routes, line: Line + 1}, want: "line 2"},
		{name: "no_line", layout: layout{routes: both.routes, line: -1}, want: "line -1"},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			err := p.load(tt.layout)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("load of the configuration: got error %v, want one that names %q", err, tt.want)
			}
			p.serves("/blog", newAlias)
			p.serves("/", thirdAlias)
		})
	}
	if got := p.state(); len(got.Services) != 2 {
		t.Errorf("services after the refused configurations: got %+v, want the two services", got.Services)
	}
}

// starshift is killed after it replaced the pointer file and before it asked
// the ingress to load it. The module forwards to the old container until the
// next request to load, a reload or a restart, each of which has the same
// effect; a request in progress on the old container is counted throughout.
//
// Spec: ING-015, ING-030, ING-049
func TestCrashBetweenRenameAndLoad(t *testing.T) {
	// arrange leaves a request in progress on the old container and the
	// pointer file on the new one, which nothing has loaded.
	arrange := func(t *testing.T) (p *proxy, old targetInfo, finish func()) {
		t.Helper()
		backends, port := startBackends(t, oldAlias, newAlias)
		p = start(t, port)
		old = p.current()
		rest := p.stream(t.Context())
		p.writePointer(shop, web, newAlias+"\n")
		p.serves("/", oldAlias)
		if got := p.current(); got != (targetInfo{ID: old.ID, Upstream: oldAlias, Leases: 1}) {
			t.Fatalf("current target before the load: got %+v, want the old target with the lease of the response", got)
		}
		return p, old, func() {
			t.Helper()
			backends[oldAlias].end()
			if got, err := rest(); err != nil || got != "last "+oldAlias+"\n" {
				t.Errorf("rest of the stream: got %q and error %v, want the last line of %s", got, err, oldAlias)
			}
		}
	}

	t.Run("the_next_run_asks_to_load", func(t *testing.T) {
		p, old, finish := arrange(t)
		answer := p.loadOf(shop, web)
		if answer.Current.Upstream != newAlias || answer.Replaced == nil || *answer.Replaced != (targetInfo{ID: old.ID, Upstream: oldAlias, Leases: 1}) {
			t.Fatalf("answer to the load: got %+v, want %s current and the old target replaced with 1 lease", answer, newAlias)
		}
		p.serves("/", newAlias)
		// A run that asks once more learns the former target from the
		// draining ones.
		again := p.loadOf(shop, web)
		if again.Replaced != nil || again.Current != answer.Current || len(again.Draining) != 1 || again.Draining[0] != *answer.Replaced {
			t.Errorf("answer to a second load: got %+v, want nothing replaced and the old target draining", again)
		}
		p.held(old.ID)
		finish()
		p.freed(old.ID)
	})

	t.Run("a_reload_reads_the_file", func(t *testing.T) {
		p, old, finish := arrange(t)
		layout := one()
		layout.second = true
		p.run(layout)
		if got := p.current(); got.Upstream != newAlias || got.ID == old.ID {
			t.Errorf("current target after the reload: got %+v, want %s", got, newAlias)
		}
		p.serves("/", newAlias)
		p.held(old.ID)
		// The run that follows asks to load and finds the former target
		// draining.
		answer := p.loadOf(shop, web)
		if answer.Replaced != nil || len(answer.Draining) != 1 || answer.Draining[0] != (targetInfo{ID: old.ID, Upstream: oldAlias, Leases: 1}) {
			t.Errorf("answer to the load after the reload: got %+v, want the old target draining with 1 lease", answer)
		}
		finish()
		p.freed(old.ID)
	})

	t.Run("a_restart_reads_the_file", func(t *testing.T) {
		p, old, finish := arrange(t)
		// The request ends before the stop, as the stop of the ingress
		// container would end it.
		finish()
		for deadline := time.Now().Add(patience); p.current().Leases != 0; {
			if time.Now().After(deadline) {
				t.Fatalf("the count of the request did not end within %s", patience)
			}
			time.Sleep(10 * time.Millisecond)
		}
		p.stop()
		p.run(one())
		if got := p.current(); got.Upstream != newAlias || got.Leases != 0 {
			t.Errorf("current target after the restart: got %+v, want %s without a lease", got, newAlias)
		}
		p.serves("/", newAlias)
		if got := p.idleOf(shop, old.ID, 0); !got.Idle || got.Known {
			t.Errorf("idle of the old target after the restart: got %+v, want idle and not known", got)
		}
	})
}
