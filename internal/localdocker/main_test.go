package localdocker

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The files of a stand-in, in the directory of the stand-in.
const (
	repliesFile = "replies.json"
	startsFile  = "starts.jsonl"
)

// standInHang is the longest time that a stand-in which gives no answer
// stays. Every test ends it long before.
const standInHang = 2 * time.Minute

// TestMain runs the tests. When the test binary was started under the
// name of the docker program, it acts as a stand-in for the program: no
// test starts the docker program of the machine.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == Program {
		standIn()
		return
	}
	m.Run()
}

// reply is what a stand-in does for one query.
type reply struct {
	// Stdout and Stderr are written to the two output streams, and
	// Status is the exit status.
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Status int    `json:"status"`
	// Repeat writes Stdout that many times more.
	Repeat int `json:"repeat"`
	// Hang makes the stand-in stay until it is killed, without an answer.
	Hang bool `json:"hang"`
	// Signal makes the stand-in end itself with SIGKILL.
	Signal bool `json:"signal"`
}

// started is how a stand-in was started.
type started struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
}

// standIn acts as the docker program. It records how it was started in
// its own directory and then answers the query from the file beside it,
// which holds a reply for each query by its arguments, joined with
// spaces. It reaches no Docker Engine and changes nothing else.
func standIn() {
	directory, err := os.OpenRoot(filepath.Dir(os.Args[0]))
	if err != nil {
		panic(err)
	}
	record, err := json.Marshal(started{Args: os.Args[1:], Env: os.Environ()})
	if err != nil {
		panic(err)
	}
	starts, err := directory.OpenFile(startsFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	if _, err := starts.Write(append(record, '\n')); err != nil {
		panic(err)
	}
	if err := starts.Close(); err != nil {
		panic(err)
	}
	data, err := directory.ReadFile(repliesFile)
	if err != nil {
		panic(err)
	}
	replies := map[string]reply{}
	if err := json.Unmarshal(data, &replies); err != nil {
		panic(err)
	}
	r, known := replies[strings.Join(os.Args[1:], " ")]
	if !known {
		r = reply{Stderr: "the stand-in has no reply for these arguments\n", Status: 64}
	}
	if r.Hang {
		time.Sleep(standInHang)
		syscall.Exit(70)
	}
	if r.Signal {
		if err := syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
			panic(err)
		}
		time.Sleep(standInHang)
	}
	for range r.Repeat + 1 {
		if _, err := os.Stdout.WriteString(r.Stdout); err != nil {
			panic(err)
		}
	}
	if _, err := os.Stderr.WriteString(r.Stderr); err != nil {
		panic(err)
	}
	// The stand-in is a process of its own. It ends here, without the
	// pause that the race detector adds to the orderly end of a process.
	syscall.Exit(r.Status)
}

// fake is a folder with a stand-in for the docker program, and a Client
// whose search path holds that folder alone.
type fake struct {
	t *testing.T
	// folder is the directory of the stand-in.
	folder string
	client *Client
}

// environmentOf returns a function that reads the variables of a test.
func environmentOf(variables map[string]string) func(string) string {
	return func(name string) string { return variables[name] }
}

// newFake places a stand-in that answers with the replies and returns a
// Client that finds it. The home directory of the Client is a folder of
// the test.
func newFake(t *testing.T, replies map[string]reply, timeout time.Duration) *fake {
	t.Helper()
	f := &fake{t: t, folder: t.TempDir()}
	f.reply(replies)
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: got error %v, want none", err)
	}
	if err := os.Symlink(binary, filepath.Join(f.folder, Program)); err != nil {
		t.Fatalf("place the stand-in: got error %v, want none", err)
	}
	f.client = New(NewEnvironment(environmentOf(map[string]string{"PATH": f.folder, "HOME": t.TempDir()})), timeout)
	return f
}

// reply states what the stand-in answers from now on.
func (f *fake) reply(replies map[string]reply) {
	f.t.Helper()
	data, err := json.Marshal(replies)
	if err != nil {
		f.t.Fatalf("encode the replies of the stand-in: got error %v, want none", err)
	}
	if err := os.WriteFile(filepath.Join(f.folder, repliesFile), data, 0o600); err != nil {
		f.t.Fatalf("write the replies of the stand-in: got error %v, want none", err)
	}
}

// starts returns how the stand-in was started, in the order of its
// starts.
func (f *fake) starts() []started {
	f.t.Helper()
	return startsIn(f.t, f.folder)
}

// startsIn returns the starts that a stand-in recorded in a folder.
func startsIn(t *testing.T, folder string) []started {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(folder, startsFile)) //nolint:gosec // The file lies in a temporary directory of the test.
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read the starts of the stand-in: got error %v, want none", err)
	}
	var starts []started
	for line := range strings.Lines(string(data)) {
		var start started
		if err := json.Unmarshal([]byte(line), &start); err != nil {
			t.Fatalf("decode a start of the stand-in: got error %v, want none", err)
		}
		starts = append(starts, start)
	}
	return starts
}

// testdata returns the content of a file of the test data: an output of
// the docker program as it was observed, with the names of the machine
// replaced.
func testdata(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name)) //nolint:gosec // The file is one of the test data of the package.
	if err != nil {
		t.Fatalf("read the test data: got error %v, want none", err)
	}
	return string(data)
}

// The keys of the replies: the two queries of the package.
func infoKey() string     { return strings.Join(infoQuery(), " ") }
func buildersKey() string { return strings.Join(buildersQuery(), " ") }
