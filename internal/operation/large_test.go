package operation

import (
	"fmt"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The configuration crowd has crowdServices services on one server, each
// with crowdSettings variables in its environment. Its release record is
// larger than one run of the script that reads a file returns.
const (
	crowdServices = 20
	crowdSettings = 40
)

// crowd returns the configuration of a project with many services on one
// server.
func crowd() string {
	var text strings.Builder
	text.WriteString("version: 1\nproject: shop\nservers:\n  web1: {host: 203.0.113.11, user: deploy}\nservices:\n")
	for service := range crowdServices {
		fmt.Fprintf(&text, "  service-%02d:\n    servers: [web1]\n    command: [bin/service, \"%d\"]\n    environment:\n", service, service)
		for setting := range crowdSettings {
			fmt.Fprintf(&text, "      SETTING_%02d: \"value %d of the service %d\"\n", setting, setting, service)
		}
	}
	return text.String()
}

// A project whose release record is larger than one piece of a read
// deploys, is listed and rolls back: every record is written whole, and
// it is read again through the fixed script, piece by piece.
//
// Spec: REL-004, REL-005, REL-038, REL-040, REL-041
func TestDeploy_RecordOfSeveralPieces(t *testing.T) {
	t.Parallel()
	w := newWorld(t, crowd())
	server := w.servers[web1]
	reader := &deploy.Server{Name: web1, Reader: script.Reader{Runner: server.Runner(), Root: server.Files().Root()}}

	// listed returns the release records of the server as the fixed
	// scripts return them, the newest first. Every file is larger than
	// one piece and arrives as it is in the state directory.
	listed := func() []state.Release {
		t.Helper()
		history, err := reader.History(t.Context(), w.namespace)
		if err != nil || len(history.Uncounted) != 0 {
			t.Fatalf("History: got %v and the uncounted files %+v, want every record read", err, history.Uncounted)
		}
		for _, record := range history.Records {
			file, err := w.namespace.ReleaseFile(record.Seq, record.Release)
			if err != nil {
				t.Fatalf("ReleaseFile: got %v, want no error", err)
			}
			direct, err := server.Files().ReadFile(t.Context(), file)
			if err != nil {
				t.Fatalf("read %s: got %v, want no error", file, err)
			}
			through, err := reader.Reader.ReadFile(t.Context(), file)
			if err != nil || string(through) != string(direct) {
				t.Errorf("read %s through the fixed script: got %d bytes and %v, want the %d bytes of the file", file, len(through), err, len(direct))
			}
			if len(record.Services) != crowdServices || len(direct) <= script.MaxRead {
				t.Errorf("record %d: got %d services in %d bytes, want %d services in more than the %d bytes of one piece", record.Seq, len(record.Services), len(direct), crowdServices, script.MaxRead)
			}
		}
		return history.Records
	}
	// serving returns the release of the containers of the server when
	// one running container of every service carries it.
	serving := func() string {
		t.Helper()
		parts := strings.Fields(w.serving(web1))
		release := ""
		for index, part := range parts {
			fields := strings.Split(part, ":")
			if len(fields) != 3 || fields[0] != fmt.Sprintf("service-%02d", index) || fields[2] != "running" || (release != "" && fields[1] != release) {
				t.Fatalf("containers: got %q, want one running container of each service, all of one release", parts)
			}
			release = fields[1]
		}
		if len(parts) != crowdServices {
			t.Fatalf("containers: got %d, want %d", len(parts), crowdServices)
		}
		return release
	}

	// The first deployment, through the fixed scripts and the lock.
	result, events := w.deployOnce(1, w.one())
	if result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded {
		t.Fatalf("deployment: got the exit class %d and the outcome %s with %v, want 0 and succeeded", result.Class, result.Outcome, events.errorsOf())
	}
	if records := listed(); len(records) != 1 || records[0].Status != state.StatusSucceeded {
		t.Fatalf("records after the deployment: got %d, want one succeeded record", len(records))
	}
	if got := serving(); got != "one" {
		t.Errorf("containers after the deployment: got the release %q, want one", got)
	}

	// The second release is the starting state of the rollback, which
	// creates every container from the record of the first release: it
	// reads that record through the fixed script.
	w.seed(2, w.two())
	if got := serving(); got != "two" {
		t.Fatalf("containers after the second release: got the release %q, want two", got)
	}
	result, events = w.rollbackOnce(3, "", nil)
	if result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded {
		t.Fatalf("rollback: got the exit class %d and the outcome %s with %v, want 0 and succeeded", result.Class, result.Outcome, events.errorsOf())
	}
	if got := serving(); got != "one" {
		t.Errorf("containers after the rollback: got the release %q, want one", got)
	}
	if records := listed(); len(records) != 3 {
		t.Errorf("records after the rollback: got %d, want 3", len(records))
	}
	if got, want := w.records(web1), rolledBack; got != want {
		t.Errorf("records after the rollback: got %q, want %q", got, want)
	}
}
