package output

import (
	"bytes"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// The names of the sample deployment.
const (
	sampleRelease   = "20261229-101502-8b1f4e7a"
	sampleBefore    = "20261228-170233-0d4e5f6c"
	sampleVersion   = "3f9a1c2b"
	sampleOperation = "5c1e9a0b7d3f4e2a8b6c1d0e9f7a5b3c"
	sampleLogFile   = "/home/op/.local/state/starshift/logs/20261229T101502Z-deploy-5c1e9a0b.jsonl"
)

// sampleStart is the start of every recorded invocation.
func sampleStart() time.Time {
	return time.Date(2026, time.December, 29, 10, 15, 2, 0, time.UTC)
}

// sampleServers returns the servers of the sample deployment.
func sampleServers() []string {
	return []string{"web-1", "web-2", "web-3"}
}

// moment is one entry of a recorded sequence: an event at a time after
// the start of the invocation, or a tick of the clock when event is nil.
type moment struct {
	at    time.Duration
	event Event
}

// scenario is a recorded sequence of events with the end of its command.
type scenario struct {
	name    string
	script  []moment
	final   Final
	finalAt time.Duration
}

// recorder writes a recorded sequence.
type recorder struct {
	at     time.Duration
	script []moment
}

// after lets time pass and records the events at the new time.
func (r *recorder) after(d time.Duration, events ...Event) {
	r.at += d
	for _, e := range events {
		r.script = append(r.script, moment{at: r.at, event: e})
	}
}

// tick lets time pass and records a tick of the clock.
func (r *recorder) tick(d time.Duration) {
	r.at += d
	r.script = append(r.script, moment{at: r.at})
}

// step records a step that takes a time and ends as stated.
func (r *recorder) step(d time.Duration, place Place, step Step, state State) {
	r.after(0, StepStarted{Place: place, Step: step})
	r.after(d, StepFinished{Place: place, Step: step, State: state})
}

// onAll records the start of a step on every server and, after a time,
// its end.
func (r *recorder) onAll(d time.Duration, phase Phase, step Step) {
	for _, server := range sampleServers() {
		r.after(0, StepStarted{Place: Place{Phase: phase, Server: server}, Step: step})
	}
	r.at += d
	for _, server := range sampleServers() {
		r.after(0, StepFinished{Place: Place{Phase: phase, Server: server}, Step: step, State: StateDone})
	}
}

// phase records a phase around what do records.
func (r *recorder) phase(phase Phase, state State, do func()) {
	r.after(0, PhaseStarted{Phase: phase})
	do()
	r.after(0, PhaseFinished{Phase: phase, State: state})
}

// opening records the validate phase and the targets, and the phases
// build, check and publish as skipped: a deployment of a version that
// exists.
func (r *recorder) opening() {
	r.phase(PhaseValidate, StateDone, func() { r.at += 200 * time.Millisecond })
	r.after(0, OperationStarted{Servers: sampleServers(), Services: []string{"web"}, Release: sampleRelease, Version: sampleVersion})
	for _, phase := range []Phase{PhaseBuild, PhaseCheck, PhasePublish} {
		r.after(0, PhaseFinished{Phase: phase, State: StateSkipped})
	}
}

// locking records the lock phase and the preflight phase with a plan.
func (r *recorder) locking(plan string) {
	r.phase(PhaseLock, StateDone, func() { r.onAll(400*time.Millisecond, PhaseLock, StepTakeLock) })
	r.phase(PhasePreflight, StateDone, func() {
		r.onAll(2*time.Second, PhasePreflight, StepPullImage)
		r.after(0, Notice{Place: Place{Phase: PhasePreflight}, Text: plan})
	})
}

// closing records the finalise phase.
func (r *recorder) closing() {
	r.phase(PhaseFinalise, StateDone, func() { r.onAll(300*time.Millisecond, PhaseFinalise, StepReleaseLock) })
}

// replace records the replacement of the service web on a server, with a
// wait for readiness of the given time.
func (r *recorder) replace(server string, wait time.Duration) {
	place := Place{Phase: PhaseRollout, Server: server, Service: "web"}
	r.after(0, ServiceStarted{Place: place})
	r.step(time.Second, place, StepCreateContainer, StateDone)
	r.after(0, StepStarted{Place: place, Step: StepWaitReady, Waits: "readiness", Limit: 30 * time.Second})
	r.tick(wait / 2)
	r.after(wait-wait/2, StepFinished{Place: place, Step: StepWaitReady, State: StateDone})
	r.step(300*time.Millisecond, place, StepApplyRoute, StateDone)
	r.step(700*time.Millisecond, place, StepRemoveContainer, StateDone)
	r.after(0, ServiceFinished{Place: place, Outcome: ServiceDone})
}

// end returns the scenario of the recorded sequence.
func (r *recorder) end(name string, final Final) scenario {
	return scenario{name: name, script: r.script, final: final, finalAt: r.at + 100*time.Millisecond}
}

const samplePlan = "Plan:\n  web-1: web replace\n  web-2: web replace\n  web-3: web replace"

// succeeded is a deployment that builds and succeeds on three servers in
// two batches.
func succeeded() scenario {
	r := &recorder{}
	r.phase(PhaseValidate, StateDone, func() { r.at += 200 * time.Millisecond })
	r.after(0, OperationStarted{Servers: sampleServers(), Services: []string{"web"}, Release: sampleRelease, Version: sampleVersion})

	build := Place{Phase: PhaseBuild}
	r.phase(PhaseBuild, StateDone, func() {
		r.after(0,
			StepStarted{Place: build, Step: "build_image"},
			CommandRun{Place: build, Arguments: []string{"docker", "buildx", "build", "--tag", "registry.example/shop:" + sampleVersion, "."}},
		)
		r.after(4*time.Second, StepOutput{Place: build, Step: "build_image", Line: "#5 [2/4] RUN make build"})
		r.tick(26 * time.Second)
		r.after(14*time.Second, StepOutput{Place: build, Step: "build_image", Line: "#6 exporting to image"})
		r.after(time.Second, StepFinished{Place: build, Step: "build_image", State: StateDone})
	})
	check := Place{Phase: PhaseCheck}
	r.phase(PhaseCheck, StateDone, func() {
		r.after(0, HookStarted{Place: check, Point: "post-build", Entry: "post-build[1]"})
		r.after(time.Second, HookOutput{Place: check, Point: "post-build", Entry: "post-build[1]", Line: "the image has 3 layers"})
		r.after(time.Second, HookFinished{Place: check, Point: "post-build", Entry: "post-build[1]", State: StateDone, Exited: true})
	})
	publish := Place{Phase: PhasePublish}
	r.phase(PhasePublish, StateDone, func() {
		r.after(0, StepStarted{Place: publish, Step: "push_image"})
		r.after(2*time.Second, StepProgress{Place: publish, Step: "push_image", Bytes: 35 << 20, Total: 120 << 20})
		r.tick(time.Second)
		r.after(2*time.Second, StepFinished{Place: publish, Step: "push_image", State: StateDone})
	})
	r.phase(PhaseLock, StateDone, func() {
		r.onAll(400*time.Millisecond, PhaseLock, StepTakeLock)
		r.after(0, Diagnostic{Place: Place{Phase: PhaseLock, Server: "web-1"}, Text: "the connection to web-1 is shared by 2 sessions"})
	})
	r.phase(PhasePreflight, StateDone, func() {
		r.onAll(2*time.Second, PhasePreflight, StepPullImage)
		r.after(0, Notice{Place: Place{Phase: PhasePreflight}, Text: samplePlan})
	})
	r.phase(PhasePrepare, StateDone, func() { r.onAll(300*time.Millisecond, PhasePrepare, StepWriteRecord) })

	r.phase(PhaseRollout, StateDone, func() {
		first, second := Place{Phase: PhaseRollout, Server: "web-1"}, Place{Phase: PhaseRollout, Server: "web-2"}
		web1, web2 := Place{Phase: PhaseRollout, Server: "web-1", Service: "web"}, Place{Phase: PhaseRollout, Server: "web-2", Service: "web"}
		r.after(0,
			ServerStarted{Place: first, Batch: 1, Batches: 2},
			ServerStarted{Place: second, Batch: 1, Batches: 2},
			ServiceStarted{Place: web1},
			StepStarted{Place: web1, Step: StepCreateContainer},
			ServiceStarted{Place: web2},
			StepStarted{Place: web2, Step: StepCreateContainer},
		)
		r.after(time.Second,
			StepFinished{Place: web1, Step: StepCreateContainer, State: StateDone},
			StepStarted{Place: web1, Step: StepWaitReady, Waits: "readiness", Limit: time.Minute},
			StepFinished{Place: web2, Step: StepCreateContainer, State: StateDone},
			StepStarted{Place: web2, Step: StepWaitReady, Waits: "readiness", Limit: time.Minute},
		)
		r.tick(12 * time.Second)
		r.after(500*time.Millisecond, StepFinished{Place: web1, Step: StepWaitReady, State: StateDone})
		r.step(300*time.Millisecond, web1, StepApplyRoute, StateDone)
		r.step(700*time.Millisecond, web1, StepRemoveContainer, StateDone)
		r.after(0,
			ServiceFinished{Place: web1, Outcome: ServiceDone},
			ServerFinished{Place: first, Outcome: ServerSucceeded, Release: sampleRelease, Before: sampleBefore},
		)
		r.tick(16500 * time.Millisecond)
		r.after(5*time.Second, StepFinished{Place: web2, Step: StepWaitReady, State: StateDone})
		r.step(300*time.Millisecond, web2, StepApplyRoute, StateDone)
		r.step(700*time.Millisecond, web2, StepRemoveContainer, StateDone)
		r.after(0,
			ServiceFinished{Place: web2, Outcome: ServiceDone},
			ServerFinished{Place: second, Outcome: ServerSucceeded, Release: sampleRelease, Before: sampleBefore},
		)
		third := Place{Phase: PhaseRollout, Server: "web-3"}
		r.after(0, ServerStarted{Place: third, Batch: 2, Batches: 2})
		r.replace("web-3", 5*time.Second)
		r.after(0, ServerFinished{Place: third, Outcome: ServerSucceeded, Release: sampleRelease, Before: sampleBefore})
	})
	r.closing()
	return r.end("succeeded", Final{Class: exit.Success, Outcome: OutcomeSucceeded, StateAfter: AfterChanged})
}

// notReady returns the error of a container that did not become ready.
func notReady(server string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     "rollout.not_ready",
		Message:  "the new container of web did not become ready",
		Scope:    exit.Scope{Server: server, Service: "web", Release: sampleRelease, Operation: sampleOperation, Phase: string(PhaseRollout)},
		Cause:    "the readiness check failed 6 times in 30s: GET /up returned 503",
		Observed: "the new container was removed and its log tail kept; release " + sampleBefore + " is still serving",
		Next:     []exit.Action{{Action: "fix the cause and deploy again", Command: "starshift deploy"}},
	}
}

// failedOnOne is a deployment in batches of one server that succeeds on
// the first server, fails on the second and does not start the third.
func failedOnOne() scenario {
	r := &recorder{}
	r.opening()
	r.locking(samplePlan)
	r.phase(PhasePrepare, StateDone, func() { r.onAll(300*time.Millisecond, PhasePrepare, StepWriteRecord) })
	r.phase(PhaseRollout, StateFailed, func() {
		first := Place{Phase: PhaseRollout, Server: "web-1"}
		r.after(0, ServerStarted{Place: first, Batch: 1, Batches: 3})
		r.replace("web-1", 6*time.Second)
		r.after(0, ServerFinished{Place: first, Outcome: ServerSucceeded, Release: sampleRelease, Before: sampleBefore})

		second := Place{Phase: PhaseRollout, Server: "web-2"}
		web := Place{Phase: PhaseRollout, Server: "web-2", Service: "web"}
		r.after(0, ServerStarted{Place: second, Batch: 2, Batches: 3}, ServiceStarted{Place: web})
		r.step(time.Second, web, StepCreateContainer, StateDone)
		r.after(0, StepStarted{Place: web, Step: StepWaitReady, Waits: "readiness", Limit: 30 * time.Second})
		r.tick(12 * time.Second)
		r.after(18*time.Second,
			StepFinished{Place: web, Step: StepWaitReady, State: StateFailed, Detail: "the readiness check failed 6 times in 30s"},
			ContainerOutput{Place: web, Container: "shop-production-web-" + sampleRelease + "-k3x9", Stream: "stderr", Line: "listen tcp :8080: bind: address already in use"},
			ContainerOutput{Place: web, Container: "shop-production-web-" + sampleRelease + "-k3x9", Stream: "stderr", Line: "exit status 1"},
		)
		r.step(600*time.Millisecond, web, StepRemoveContainer, StateDone)
		r.after(0,
			ServiceFinished{Place: web, Outcome: ServiceFailed},
			Errored{Err: notReady("web-2")},
			ServerFinished{Place: second, Outcome: ServerFailed, Release: sampleBefore, Before: sampleBefore, Detail: "web: the new container did not become ready"},
			ServerFinished{Place: Place{Phase: PhaseRollout, Server: "web-3"}, Outcome: ServerNotStarted, Release: sampleBefore, Before: sampleBefore},
		)
	})
	final := Place{Phase: PhaseFinalise}
	r.phase(PhaseFinalise, StateDone, func() {
		r.onAll(300*time.Millisecond, PhaseFinalise, StepReleaseLock)
		r.after(0, HookStarted{Place: final, Point: "on-failure", Entry: "notify"})
		r.after(time.Second, HookFinished{Place: final, Point: "on-failure", Entry: "notify", State: StateDone, Exited: true})
	})
	return r.end("failed", Final{
		Class:      exit.Partial,
		Outcome:    OutcomePartial,
		StateAfter: AfterPartial,
		Next: []exit.Action{
			{Action: "continue the release on the servers that did not reach it", Command: "starshift deploy --version " + sampleVersion + " --servers web-2,web-3"},
			{Action: "or return the server that succeeded to the release it had before", Command: "starshift rollback " + sampleBefore + " --servers web-1"},
		},
	})
}

// interrupted is a deployment to three servers at the same time that a
// signal interrupts while it waits for readiness.
func interrupted() scenario {
	r := &recorder{}
	r.opening()
	r.locking(samplePlan)
	r.phase(PhasePrepare, StateDone, func() { r.onAll(300*time.Millisecond, PhasePrepare, StepWriteRecord) })
	r.phase(PhaseRollout, StateFailed, func() {
		for _, server := range sampleServers() {
			place := Place{Phase: PhaseRollout, Server: server, Service: "web"}
			r.after(0,
				ServerStarted{Place: Place{Phase: PhaseRollout, Server: server}, Batch: 1, Batches: 1},
				ServiceStarted{Place: place},
				StepStarted{Place: place, Step: StepCreateContainer},
			)
		}
		r.at += time.Second
		for _, server := range sampleServers() {
			place := Place{Phase: PhaseRollout, Server: server, Service: "web"}
			r.after(0,
				StepFinished{Place: place, Step: StepCreateContainer, State: StateDone},
				StepStarted{Place: place, Step: StepWaitReady, Waits: "readiness", Limit: 30 * time.Second},
			)
		}
		r.tick(4 * time.Second)
		r.after(4*time.Second, SignalReceived{Signal: "SIGINT", Count: 1})
		for _, server := range sampleServers() {
			place := Place{Phase: PhaseRollout, Server: server, Service: "web"}
			r.after(0,
				StepFinished{Place: place, Step: StepWaitReady, State: StateFailed, Detail: "the wait was cancelled by the signal"},
				StepStarted{Place: place, Step: StepRemoveContainer},
			)
		}
		r.at += 600 * time.Millisecond
		for _, server := range sampleServers() {
			place := Place{Phase: PhaseRollout, Server: server, Service: "web"}
			r.after(0,
				StepFinished{Place: place, Step: StepRemoveContainer, State: StateDone},
				ServiceFinished{Place: place, Outcome: ServiceFailed},
				ServerFinished{
					Place: Place{Phase: PhaseRollout, Server: server}, Outcome: ServerFailed, Release: sampleBefore, Before: sampleBefore,
					Detail: "web: interrupted before the new container was ready",
				},
			)
		}
	})
	r.after(0, Errored{Err: &exit.StructuredError{
		Class:    exit.Interrupted,
		Code:     "interrupted.signal",
		Message:  "the deployment was interrupted by SIGINT",
		Scope:    exit.Scope{Release: sampleRelease, Operation: sampleOperation, Phase: string(PhaseRollout)},
		Cause:    "the signal SIGINT was received while the deployment waited for readiness",
		Observed: "the new containers were removed and their log tails kept; release " + sampleBefore + " is still serving on every server",
		Next:     []exit.Action{{Action: "deploy again", Command: "starshift deploy --version " + sampleVersion}},
	}})
	r.closing()
	return r.end("interrupted", Final{Class: exit.Interrupted, Outcome: OutcomeInterrupted, StateAfter: AfterUnchanged})
}

// withWarnings is a deployment to three servers in one batch that
// succeeds with warnings and creates a stateful service.
func withWarnings() scenario {
	r := &recorder{}
	r.opening()
	r.phase(PhaseLock, StateDone, func() { r.onAll(400*time.Millisecond, PhaseLock, StepTakeLock) })
	r.phase(PhasePreflight, StateDone, func() {
		r.onAll(2*time.Second, PhasePreflight, StepPullImage)
		r.after(0,
			Notice{Place: Place{Phase: PhasePreflight}, Text: samplePlan + "\n  web-1: db create, with new and empty volumes"},
			Warned{
				Place: Place{Phase: PhasePreflight, Service: "web"}, Code: "image.uncovered_volume",
				Message: "the image of web declares the volume path /var/cache, which no volume covers",
			},
		)
	})
	db := Place{Phase: PhasePrepare, Server: "web-1", Service: "db"}
	r.phase(PhasePrepare, StateDone, func() {
		r.onAll(300*time.Millisecond, PhasePrepare, StepWriteRecord)
		r.step(2*time.Second, db, StepCreateContainer, StateDone)
		r.after(0, StatefulFinished{Place: db, Outcome: "created"})
	})
	r.phase(PhaseRollout, StateDone, func() {
		for _, server := range sampleServers() {
			r.after(0, ServerStarted{Place: Place{Phase: PhaseRollout, Server: server}, Batch: 1, Batches: 1})
			r.replace(server, 4*time.Second)
			r.after(0, ServerFinished{Place: Place{Phase: PhaseRollout, Server: server}, Outcome: ServerSucceeded, Release: sampleRelease, Before: sampleBefore})
		}
	})
	r.phase(PhaseFinalise, StateDone, func() {
		image := Place{Phase: PhaseFinalise, Server: "web-2"}
		r.step(400*time.Millisecond, image, StepRemoveImage, StateFailed)
		r.after(0, Warned{Place: image, Code: "retention.image_not_removed", Message: "an image beyond the retention limit could not be removed: it is in use"})
		r.onAll(300*time.Millisecond, PhaseFinalise, StepReleaseLock)
	})
	return r.end("warnings", Final{Class: exit.Success, Outcome: OutcomeSucceeded, StateAfter: AfterChanged})
}

// unchanged is a deployment in which every server runs the release
// already.
func unchanged() scenario {
	r := &recorder{}
	r.opening()
	r.locking("Plan: nothing to change\n  web-1: web unchanged\n  web-2: web unchanged\n  web-3: web unchanged")
	for _, server := range sampleServers() {
		r.after(0, ServerFinished{Place: Place{Phase: PhasePreflight, Server: server}, Outcome: ServerUnchanged, Release: sampleRelease, Before: sampleRelease})
	}
	r.closing()
	return r.end("unchanged", Final{Class: exit.Success, Outcome: OutcomeUnchanged, StateAfter: AfterUnchanged})
}

// scenarios returns the recorded sequences.
func scenarios() []scenario {
	return []scenario{succeeded(), failedOnOne(), interrupted(), withWarnings(), unchanged()}
}

// sampleHeader returns the header of the sample deployment.
func sampleHeader() Header {
	return Header{
		ToolVersion: "1.4.0",
		Command:     "deploy",
		Arguments:   []string{"deploy", "--version", sampleVersion},
		Project:     "shop",
		Environment: "production",
		Platform:    "linux/amd64",
		Operation:   sampleOperation,
	}
}

// played is what a recorded sequence wrote.
type played struct {
	stdout  string
	stderr  string
	log     string
	summary Summary
}

// play gives a recorded sequence to a run with the settings and returns
// what the run wrote.
func play(t *testing.T, s scenario, settings Settings, width int) played {
	t.Helper()
	var stdout, stderr, log bytes.Buffer
	clock := sampleStart()
	run := NewRun(RunSetup{
		Header:   sampleHeader(),
		Settings: settings,
		Stdout:   &stdout,
		Stderr:   &stderr,
		Logs:     []LogSink{{Name: sampleLogFile, Writer: &log}},
		LogFile:  sampleLogFile,
		Now:      func() time.Time { return clock },
		Width:    func() int { return width },
	})
	for _, m := range s.script {
		clock = sampleStart().Add(m.at)
		if m.event == nil {
			run.Tick()
			continue
		}
		run.Emit(m.event)
	}
	clock = sampleStart().Add(s.finalAt)
	summary, err := run.Finish(s.final)
	if err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	return played{stdout: stdout.String(), stderr: stderr.String(), log: log.String(), summary: summary}
}
