//go:build integration

package remote

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// freeBound is the time within which a lock must be free after its client
// was killed or its connection was cut: the bound of about 35 seconds of
// the design, with room for a slow machine.
const freeBound = 45 * time.Second

// Spec: STA-011
func (w *world) testClientKilled(t *testing.T) {
	t.Parallel()
	w.killedClient(t, false)
}

// Spec: STA-011
func (w *world) testClientKilledOnDeadPath(t *testing.T) {
	t.Parallel()
	w.killedClient(t, true)
}

// killedClient starts a second process that takes the lock as an operation
// in its rollout does, kills it with SIGKILL and measures the time until
// the lock is free. With dead set, the path between the process and the
// server stops passing data at the same moment, so that the server learns
// nothing of the end of the process.
func (w *world) killedClient(t *testing.T, dead bool) {
	t.Helper()
	ctx := within(t, 4*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	operation := newOperation(t)
	files := shop(t).Lock()

	// The helper reaches the server directly or through a relay of this
	// test. Its files lie in a folder of this test.
	target := w.direct(web1, 0)
	var path *relay
	if dead {
		target, path = w.relayed(ctx, t, web1, 0)
	}
	folder := t.TempDir()
	helper := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestKilledClientHelper$", "-test.v") //nolint:gosec // The program is the test binary itself.
	helper.Env = append(os.Environ(),
		helperVariable+"="+strings.Join([]string{
			target.host, strconv.Itoa(target.port), target.server.Account, target.server.IdentityFile, target.server.HostKey, p.root, operation,
		}, "\t"),
		"TMPDIR="+folder,
	)
	stdout, err := helper.StdoutPipe()
	if err != nil {
		t.Fatalf("pipe of the helper: got %v, want no error", err)
	}
	if err := helper.Start(); err != nil {
		t.Fatalf("start the helper: got %v, want no error", err)
	}
	// Whatever the helper leaves is ended when the test ends, also when the
	// test fails before it has looked.
	t.Cleanup(func() { endProcessesIn(t, folder) })

	locked := false
	var lines []string
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
		if scanner.Text() == "locked" {
			locked = true
			break
		}
	}
	if !locked {
		_ = helper.Process.Kill()
		_ = helper.Wait()
		t.Fatalf("helper: got no lock, want one; the helper wrote:\n%s", strings.Join(lines, "\n"))
	}
	p.wantHeld(ctx, files, holderOf(operation))
	// The client is killed shortly after a heartbeat, so that the lifetime
	// of the session has nearly its whole length to run.
	time.Sleep(lock.HeartbeatInterval + time.Second)

	if dead {
		path.freeze()
	}
	if err := helper.Process.Kill(); err != nil {
		t.Fatalf("kill the helper: got %v, want no error", err)
	}
	killed := time.Now()
	_, _ = io.Copy(io.Discard, stdout)
	_ = helper.Wait()

	await(t, "free lock after the client was killed", freeBound, func() bool { return p.free(ctx, files.File) })
	freed := time.Since(killed)
	if dead {
		t.Logf("STA-011: the lock was free %s after the client was killed with SIGKILL and its path stopped passing data (bound of the design: about 35s)", freed.Round(100*time.Millisecond))
		// Nothing told the server that the client is gone. Only the
		// lifetime of the session, 30 seconds after its last heartbeat,
		// frees the lock.
		if freed < 10*time.Second {
			t.Errorf("lock on a dead path: got it free after %s, want it held until the lifetime of the session has passed", freed.Round(100*time.Millisecond))
		}
	} else {
		t.Logf("STA-011: the lock was free %s after the client was killed with SIGKILL (bound of the design: about 35s)", freed.Round(10*time.Millisecond))
	}
	// The session ended in order: the holder file names nobody.
	if got, _ := p.read(ctx, files.HolderFile); got != "" {
		t.Errorf("holder file after the client was killed: got %q, want it empty", got)
	}
	// What the killed operation had written stays.
	if got, _ := p.read(ctx, shop(t).ServicesDir()+"/web.json"); got != "written by the helper" {
		t.Errorf("file of the killed operation: got %q, want it as written", got)
	}

	// No waiting time follows: the next operation takes the lock at once.
	next := requestOf(t, newOperation(t))
	begin := time.Now()
	set := take(ctx, t, next, p.server())
	if elapsed := time.Since(begin); elapsed > 20*time.Second {
		t.Errorf("Take after the lock became free: got the lock after %s, want it at once", elapsed.Round(time.Millisecond))
	}
	if err := set.Release(ctx); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}

	// The killed process left the master of its connection, which ends by
	// itself within a minute, and on a dead path the clients of its
	// sessions. The test ends them and checks that none is left.
	left := endProcessesIn(t, folder)
	t.Logf("the killed client left %d processes of the OpenSSH client on the machine; the test ended them", left)
}

// TestKilledClientHelper is the process that the tests of a killed client
// kill. It connects to the test server, takes the lock, changes a file
// under it, reports the lock and stays, with its heartbeats.
func TestKilledClientHelper(t *testing.T) {
	value := os.Getenv(helperVariable)
	if value == "" {
		t.Skip("runs only as the helper process of another test")
	}
	fields := strings.Split(value, "\t")
	if len(fields) != 7 {
		t.Fatalf("helper: got %d fields, want 7", len(fields))
	}
	port, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("helper: %v", err)
	}
	ctx := context.Background()
	// The temporary directory of this process is a folder of the test that
	// started it, so everything the helper creates lies in there.
	client, err := transport.FindClient(ctx, transport.NewEnvironment(func(name string) string {
		if name == "PATH" {
			return os.Getenv("PATH")
		}
		return ""
	}))
	if err != nil {
		t.Fatalf("FindClient: %v", err)
	}
	w := &world{client: client}
	server := &testserver.Server{Address: fields[0], Port: port, Account: fields[2], IdentityFile: fields[3], HostKey: fields[4]}
	s := w.newSite(t, address{name: web1, server: server, host: fields[0], port: port})
	connection := s.connect(ctx, web1)
	request := requestOf(t, fields[6])
	set, err := lock.Take(ctx, request, []lock.Server{{Name: web1, Account: fields[2], Runner: runner(t, connection), Root: fields[5]}})
	if err != nil {
		t.Fatalf("helper: Take: %v", err)
	}
	guard := set.Guards()[0]
	if err := guard.MakeDir(ctx, request.Namespace.ServicesDir()); err != nil {
		t.Fatalf("helper: MakeDir: %v", err)
	}
	if err := guard.WriteFile(ctx, request.Namespace.ServicesDir()+"/web.json", []byte("written by the helper")); err != nil {
		t.Fatalf("helper: WriteFile: %v", err)
	}
	if _, err := os.Stdout.WriteString("locked\n"); err != nil {
		t.Fatalf("helper: %v", err)
	}
	// The process is killed here.
	time.Sleep(5 * time.Minute)
}

// The connection of an operation is cut: the server learns it at once,
// the lock session ends in order, and the operation makes no further
// change on that server.
//
// Spec: STA-011, STA-012, HST-041
func (w *world) testConnectionCut(t *testing.T) {
	t.Parallel()
	ctx := within(t, 4*time.Minute)
	witness := w.newSite(t, w.direct(web1, 0))
	seen := newPlace(ctx, t, witness, web1)
	through, path := w.relayed(ctx, t, web1, 0)
	s := w.newSite(t, through)
	connection := s.connect(ctx, web1)
	server := lock.Server{Name: web1, Account: testserver.Account, Runner: runner(t, connection), Root: seen.root}

	request := requestOf(t, newOperation(t))
	namespace := request.Namespace
	files := namespace.Lock()
	set := take(ctx, t, request, server)
	guard := set.Guards()[0]
	file := namespace.ServicesDir() + "/web.json"
	if err := guard.MakeDir(ctx, namespace.ServicesDir()); err != nil {
		t.Fatalf("MakeDir: got %v, want no error", err)
	}
	if err := guard.WriteFile(ctx, file, []byte("before the cut")); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	seen.wantHeld(ctx, files, holderOf(request.Operation))

	path.cut()
	cut := time.Now()
	await(t, "free lock after the connection was cut", freeBound, func() bool { return seen.free(ctx, files.File) })
	t.Logf("STA-011: the lock was free %s after the connection was cut (bound of the design: about 35s)", time.Since(cut).Round(10*time.Millisecond))
	if got, _ := seen.read(ctx, files.HolderFile); got != "" {
		t.Errorf("holder file after the connection was cut: got %q, want it empty: the session ended by the end of its input", got)
	}
	before := seen.snapshot(ctx)

	// A change that is attempted now cannot be sent: its error states the
	// lost connection, and so an unknown outcome, and no failed script.
	err := guard.WriteFile(ctx, file, []byte("after the cut"))
	var lostConnection *transport.ConnectionLostError
	var lostLock *lock.LostError
	if !errors.As(err, &lostConnection) && !errors.As(err, &lostLock) {
		t.Errorf("WriteFile after the cut: got %v, want a lost connection or a lost lock", err)
	}
	var failed *script.FailedError
	if errors.As(err, &failed) {
		t.Errorf("WriteFile after the cut: got the failed script %v, want none: no script ran", err)
	}

	// The Guard knows of the loss at once, from the change that met the
	// lost connection where no heartbeat had failed before, and refuses
	// every further change from then on.
	if got := guard.State(); got != lock.Lost {
		t.Errorf("state of the server at once after the change that met the lost connection: got %s, want lost", got)
	}
	noticed := await(t, "lost server after the connection was cut", time.Minute, func() bool { return guard.State() == lock.Lost })
	t.Logf("STA-012: the operation knew its lock lost %s after the connection was cut (%s after the test began to wait for it)",
		time.Since(cut).Round(100*time.Millisecond), noticed.Round(100*time.Millisecond))
	refused := map[string]error{
		"Check":          guard.Check(ctx),
		"WriteFile":      guard.WriteFile(ctx, file, []byte("after the loss")),
		"MakeDir":        guard.MakeDir(ctx, namespace.ReleasesDir()),
		"RemoveFile":     guard.RemoveFile(ctx, file),
		"TakeServerWide": guard.TakeServerWide(ctx),
	}
	for name, err := range refused {
		if !errors.As(err, &lostLock) || lostLock.Server != web1 {
			t.Errorf("%s on the lost server: got %v, want a lost lock on %s", name, err, web1)
		}
	}
	seen.unchanged(ctx, before)
	if err := set.Release(ctx); err != nil {
		t.Errorf("Release of a lost lock: got %v, want no error", err)
	}
	select {
	case <-connection.Lost():
	case <-time.After(time.Minute):
		t.Errorf("Lost: got an open channel a minute after the connection was cut, want a lost connection")
	}
}

// The path of an operation stops passing data, and the SSH service of the
// server has no keep-alive: the lifetime of the lock session frees the
// lock, the operation finds its lock lost when a heartbeat stays without
// an answer, and it makes no further change.
//
// Spec: STA-011, STA-012
func (w *world) testPathDead(t *testing.T) {
	t.Parallel()
	ctx := within(t, 5*time.Minute)
	witness := w.newSite(t, w.direct(web1, 0))
	seen := newPlace(ctx, t, witness, web1)
	through, path := w.relayed(ctx, t, web1, 0)
	s := w.newSite(t, through)
	connection := s.connect(ctx, web1)
	server := lock.Server{Name: web1, Account: testserver.Account, Runner: runner(t, connection), Root: seen.root}

	request := requestOf(t, newOperation(t))
	namespace := request.Namespace
	files := namespace.Lock()
	set := take(ctx, t, request, server)
	guard := set.Guards()[0]
	file := namespace.ServicesDir() + "/web.json"
	if err := guard.MakeDir(ctx, namespace.ServicesDir()); err != nil {
		t.Fatalf("MakeDir: got %v, want no error", err)
	}
	if err := guard.WriteFile(ctx, file, []byte("before the loss")); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	// The heartbeats run for a while before the path dies.
	time.Sleep(lock.HeartbeatInterval + 2*time.Second)
	if err := guard.Check(ctx); err != nil {
		t.Fatalf("Check before the path died: got %v, want no error", err)
	}

	path.freeze()
	frozen := time.Now()
	var lostAfter, freeAfter time.Duration
	await(t, "lost server and free lock after the path died", 90*time.Second, func() bool {
		if lostAfter == 0 && guard.State() == lock.Lost {
			lostAfter = time.Since(frozen)
		}
		if freeAfter == 0 && seen.free(ctx, files.File) {
			freeAfter = time.Since(frozen)
		}
		return lostAfter != 0 && freeAfter != 0
	})
	t.Logf("STA-011: the lock was free %s after the path stopped passing data (bound of the design: about 35s)", freeAfter.Round(100*time.Millisecond))
	t.Logf("STA-012: the operation knew its lock lost %s after the path stopped passing data (a heartbeat every 10s, an answer within 20s)", lostAfter.Round(100*time.Millisecond))
	if freeAfter > freeBound {
		t.Errorf("free lock: got it %s after the path died, want it within about 35s", freeAfter.Round(100*time.Millisecond))
	}
	if freeAfter < 10*time.Second {
		t.Errorf("free lock: got it %s after the path died, want it held until the lifetime of the session has passed", freeAfter.Round(100*time.Millisecond))
	}
	// The operation stops before the lock can be free: at most 30 seconds
	// after the last answered heartbeat, which is the lifetime of the
	// session.
	if lostAfter > lock.HeartbeatInterval+lock.AnswerLimit+5*time.Second {
		t.Errorf("lost server: got it %s after the path died, want it within a heartbeat interval and the time for an answer, 30s", lostAfter.Round(100*time.Millisecond))
	}
	if got, _ := seen.read(ctx, files.HolderFile); got != "" {
		t.Errorf("holder file after the lifetime: got %q, want it empty", got)
	}
	before := seen.snapshot(ctx)

	var lost *lock.LostError
	var noAnswer *lock.NoAnswerError
	err := guard.Check(ctx)
	if !errors.As(err, &lost) || !errors.As(err, &noAnswer) {
		t.Errorf("Check on the lost server: got %v, want a lost lock because a heartbeat stayed without an answer", err)
	}
	refused := map[string]error{
		"WriteFile":  guard.WriteFile(ctx, file, []byte("after the loss")),
		"MakeDir":    guard.MakeDir(ctx, namespace.ReleasesDir()),
		"RemoveFile": guard.RemoveFile(ctx, file),
	}
	for name, err := range refused {
		if !errors.As(err, &lost) {
			t.Errorf("%s on the lost server: got %v, want a lost lock", name, err)
		}
	}
	seen.unchanged(ctx, before)

	// The release ends the session of the lost lock, also on a path that
	// passes nothing.
	begin := time.Now()
	if err := set.Release(ctx); err != nil {
		t.Errorf("Release of a lost lock: got %v, want no error", err)
	}
	t.Logf("the release of the lost lock on the dead path took %s", time.Since(begin).Round(100*time.Millisecond))
}

// A fixed script that is running when the connection is cut has an unknown
// outcome for the operation. On the server it either completed its change
// or left the file as it was: the file never holds a part, and no
// temporary file stays.
//
// Spec: HST-041, STA-012
func (w *world) testScriptCut(t *testing.T) {
	t.Parallel()
	ctx := within(t, 5*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	request := requestOf(t, newOperation(t))
	namespace := request.Namespace
	files := namespace.Lock()
	// The lock session lives on a connection that stays; only the
	// connection of the fixed script is cut.
	set := take(ctx, t, request, p.server())
	guard := set.Guards()[0]
	file := namespace.ServicesDir() + "/web.json"
	if err := guard.MakeDir(ctx, namespace.ServicesDir()); err != nil {
		t.Fatalf("MakeDir: got %v, want no error", err)
	}
	const size = 2 << 20
	current := bytes.Repeat([]byte{'0'}, size)
	begin := time.Now()
	if err := guard.WriteFile(ctx, file, current); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	// The connection is cut at moments that are spread over the time that
	// a write takes on this machine, and a little beyond it.
	whole := time.Since(begin)
	const steps = 12
	delays := make([]time.Duration, 0, steps+2)
	for step := range steps + 2 {
		delays = append(delays, whole*time.Duration(step)/steps)
	}
	var completed, kept, unknown int
	for i, delay := range delays {
		through, path := w.relayed(ctx, t, web1, 0)
		cutSite := w.newSite(t, through)
		connection := cutSite.connect(ctx, web1)
		directory := script.Directory{
			Runner:    runner(t, connection),
			Root:      p.root,
			Operation: request.Operation,
			Locks:     []script.Lock{lockOf(files)},
		}
		fresh := bytes.Repeat([]byte{byte('a' + i)}, size)
		result := make(chan error, 1)
		go func() { result <- directory.WriteFile(ctx, file, fresh) }()
		time.Sleep(delay)
		path.cut()
		err := <-result

		var lost *transport.ConnectionLostError
		var failed *script.FailedError
		switch {
		case err == nil:
		case errors.As(err, &lost):
			unknown++
		case errors.As(err, &failed):
			t.Errorf("cut after %s: got the failed script %v, want a lost connection: the outcome is not known", delay, err)
		default:
			t.Errorf("cut after %s: got %v, want no error or a lost connection", delay, err)
		}

		// The script may still run on the server. It holds the step lock
		// until it has ended.
		p.quiet(ctx, files)
		got, _ := p.read(ctx, file)
		switch {
		case got == string(fresh):
			completed++
			current = fresh
		case got == string(current):
			kept++
			if err == nil {
				t.Errorf("cut after %s: got the old content after a script that reported the change as made, want the new content", delay)
			}
		default:
			t.Errorf("cut after %s: got %d bytes that are neither the old nor the new content, want one of the two as a whole", delay, len(got))
		}
		listing := p.snapshot(ctx)
		for path := range listing {
			if strings.HasSuffix(path, ".tmp") {
				t.Errorf("cut after %s: got the temporary file %q after the script has ended, want none", delay, path)
			}
		}
		if _, exists := listing[file]; !exists {
			t.Errorf("cut after %s: got no file %s, want the old or the new one", delay, file)
		}
		cutSite.close()
	}
	t.Logf("HST-041: a write takes %s here; of %d writes whose connection was cut within %s, %d were reported with an unknown outcome and %d as made; on the server %d had completed the change and %d had left the old file",
		whole.Round(time.Millisecond), len(delays), delays[len(delays)-1].Round(time.Millisecond), unknown, len(delays)-unknown, completed, kept)
	if completed+kept != len(delays) {
		t.Errorf("outcomes on the server: got %d completed and %d kept, want %d in all", completed, kept, len(delays))
	}

	// The lock and its connection are untouched.
	if err := guard.WriteFile(ctx, file, []byte("after the cuts")); err != nil {
		t.Errorf("WriteFile on the connection that stayed: got %v, want no error", err)
	}
	if err := set.Release(ctx); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
}

// A server is restarted while an operation holds the lock: when it is up
// again, the lock is free, although the holder file still names the
// operation, and the next operation takes it without waiting.
//
// Spec: STA-011
func (w *world) testServerRestarted(t *testing.T) {
	ctx := within(t, 5*time.Minute)
	index := 1
	name := w.objects[index]
	s := w.newSite(t, w.direct(web2, index))
	p := newPlace(ctx, t, s, web2)
	request := requestOf(t, newOperation(t))
	namespace := request.Namespace
	files := namespace.Lock()
	session, err := script.StartSession(ctx, p.runner, script.SessionRequest{
		Root:      p.root,
		Operation: request.Operation,
		Info:      []string{"kind=deploy"},
		Lock:      lockOf(files),
		EvictFile: files.EvictFile,
		Lifetime:  lock.Lifetime,
		StepWait:  5 * time.Second,
		EndWait:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartSession: got %v, want a session", err)
	}
	if err := session.Acquire(ctx); err != nil {
		t.Fatalf("Acquire: got %v, want the lock", err)
	}
	p.wantHeld(ctx, files, request.Operation+"\nkind=deploy\n")

	// The container is killed, as a server that loses its power, and
	// started again.
	if _, err := docker(ctx, "container", "kill", "--", name); err != nil {
		t.Fatalf("kill the test server: got %v, want no error", err)
	}
	killed := time.Now()
	if _, err := docker(ctx, "container", "start", "--", name); err != nil {
		t.Fatalf("start the test server: got %v, want no error", err)
	}
	// The session of the operation ends with its connection.
	closing, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := session.Close(closing); err == nil {
		t.Errorf("Close of the session after the restart: got no error, want one: the session did not end in order")
	}

	// The port of the SSH service is published anew.
	published, err := docker(ctx, "container", "port", "--", name, "22/tcp")
	if err != nil {
		t.Fatalf("read the published port: got %v, want no error", err)
	}
	line, _, _ := strings.Cut(published, "\n")
	_, portText, err := net.SplitHostPort(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("read the published port: got %v from %q, want an address", err, published)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("read the published port: got %v, want a number", err)
	}
	restarted := address{name: web2, server: w.servers[index], host: w.servers[index].Address, port: port}
	await(t, "SSH service after the restart", 2*time.Minute, func() bool { return greets(ctx, restarted) })
	t.Logf("the SSH service of the test server answered %s after the server was killed", time.Since(killed).Round(10*time.Millisecond))

	again := w.newSite(t, restarted)
	after := &place{t: t, name: web2, root: p.root}
	after.connection = again.connect(ctx, web2)
	after.runner = runner(t, after.connection)
	// The place of the connection that the restart ended cannot look for
	// processes any more; the new one does it.
	p.abandoned = true
	t.Cleanup(after.noProcess)

	if !after.free(ctx, files.File) {
		t.Errorf("kernel lock after the restart: got it held, want it free")
	}
	if got, _ := after.read(ctx, files.HolderFile); got != request.Operation+"\nkind=deploy\n" {
		t.Errorf("holder file after the restart: got %q, want it stale: it was written durably and names the operation still", got)
	}
	next := requestOf(t, newOperation(t))
	begin := time.Now()
	set := take(ctx, t, next, after.server())
	if elapsed := time.Since(begin); elapsed > 20*time.Second {
		t.Errorf("Take after the restart: got the lock after %s, want it at once", elapsed.Round(time.Millisecond))
	}
	after.wantHeld(ctx, files, holderOf(next.Operation))
	if err := set.Release(ctx); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	after.wantFree(ctx, files)
}

// greets reports whether an SSH service sends its protocol version on the
// address.
func greets(ctx context.Context, a address) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var dialer net.Dialer
	connection, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(a.host, strconv.Itoa(a.port)))
	if err != nil {
		return false
	}
	defer func() { _ = connection.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		if err := connection.SetReadDeadline(deadline); err != nil {
			return false
		}
	}
	line, err := bufio.NewReader(io.LimitReader(connection, 256)).ReadString('\n')
	return err == nil && strings.HasPrefix(line, "SSH-2.0-")
}
