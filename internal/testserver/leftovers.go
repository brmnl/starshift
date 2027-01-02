//go:build integration

package testserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// This file removes what a test process left that was killed, or that go
// test ended at its time limit: such a process runs no clean-up.
//
// Each test process that creates an object holds a lock on a file of its
// own for its whole life, and every object names that file in a label. The
// kernel releases the lock at any end of the process. Before its first
// object, a process therefore looks for lock files that it can lock: their
// owners have ended, and what names them is removed. An object is never
// removed for its name alone.

const (
	// ownerLabel names the lock file of the process that created an object.
	// It lies outside the namespace of the labels of starshift.
	ownerLabel = "starshift-test.owner"

	ownerPrefix = namePrefix + "owner-"
	ownerSuffix = ".lock"

	// sweepTimeout bounds one look for what ended processes left.
	sweepTimeout = 3 * time.Minute
)

// ownerFile matches the name of a lock file.
var ownerFile = regexp.MustCompile(`^` + ownerPrefix + `[0-9a-f]{16}` + regexp.QuoteMeta(ownerSuffix) + `$`)

// owner is the locked file of a test process.
type owner struct {
	file *os.File
	// name is the name of the file without its directory.
	name string
}

// self holds the lock of this process. The file stays open for the life of
// the process, and nothing closes it.
var self struct { //nolint:gochecknoglobals // The lock belongs to the process and not to one of its tests.
	sync.Mutex
	owner *owner
}

// create runs a docker command that creates an object, with the label that
// names this process after the words of the command, such as "network
// create". The program inherits the lock: it goes on when the test process
// is killed, and the object that it then creates must not appear after its
// owner counts as ended. No other program inherits it.
func create(ctx context.Context, t *testing.T, timeout time.Duration, command string, args ...string) error {
	t.Helper()
	own, err := ownLock(ctx, t)
	if err != nil {
		return err
	}
	words := append(strings.Fields(command), "--label", ownerLabel+"="+own.name)
	_, _, err = runHolding(ctx, timeout, own.file, "", "docker", append(words, args...)...)
	return err
}

// ownLock returns the locked file of this process. The first call creates
// it and removes what ended processes left. A failure of that removal is
// logged and is no failure of the test.
func ownLock(ctx context.Context, t *testing.T) (*owner, error) {
	t.Helper()
	self.Lock()
	defer self.Unlock()
	if self.owner != nil {
		return self.owner, nil
	}
	own, err := newOwner(os.TempDir())
	if err != nil {
		return nil, fmt.Errorf("lock file of the test process: %w", err)
	}
	self.owner = own
	removed, _, err := sweep(ctx, os.TempDir())
	for _, object := range removed {
		t.Logf("testserver: removed the %s, which a test process that has ended left", object)
	}
	if err != nil {
		t.Logf("testserver: what ended test processes left was not removed completely: %v", err)
	}
	return own, nil
}

// newOwner creates a lock file in the directory and locks it. The file
// gets its name only when it is locked, so that a lock file without a lock
// always belongs to a process that has ended.
func newOwner(directory string) (*owner, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	name := ownerPrefix + hex.EncodeToString(random) + ownerSuffix
	unlocked := filepath.Join(directory, name+".new")
	file, err := os.OpenFile(unlocked, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // The name is a constant with random digits, in the temporary directory.
	if err != nil {
		return nil, err
	}
	err = lock(file)
	if err == nil {
		err = os.Rename(unlocked, filepath.Join(directory, name))
	}
	if err != nil {
		return nil, errors.Join(err, file.Close(), os.Remove(unlocked))
	}
	return &owner{file: file, name: name}, nil
}

// lock takes the exclusive lock of an open file without waiting for it.
// The lock belongs to the open file: it ends when the last process that
// holds the descriptor has closed it or has ended.
func lock(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// sweep removes the objects of every process that has a lock file in the
// directory and has ended, and then its lock file. It returns what it
// removed, and false when another process sweeps at the moment. A lock file
// stays when one of its objects could not be removed, so that a later sweep
// tries again.
func sweep(ctx context.Context, directory string) (removed []string, swept bool, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
	defer cancel()
	single := filepath.Join(directory, namePrefix+"sweep-"+strconv.Itoa(os.Getuid())+ownerSuffix)
	one, err := os.OpenFile(single, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // The name is a constant with the number of the account, in the temporary directory.
	if err != nil {
		return nil, false, err
	}
	defer func() { err = errors.Join(err, one.Close()) }()
	if err := lock(one); errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, true, err
	}
	var failures []error
	for _, entry := range entries {
		if !ownerFile.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		objects, err := sweepOwner(ctx, directory, entry.Name())
		removed = append(removed, objects...)
		if err != nil {
			failures = append(failures, err)
		}
	}
	return removed, true, errors.Join(failures...)
}

// sweepOwner removes the objects that name the lock file, and the lock
// file, when its process has ended. The lock is held meanwhile.
func sweepOwner(ctx context.Context, directory, name string) (removed []string, err error) {
	path := filepath.Join(directory, name)
	file, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0) //nolint:gosec // The name has the form of a lock file, and no link is followed.
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		// The file of another account says nothing to this one.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if err := lock(file); errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	// A container uses the image, the volume and the network.
	var failures []error
	for _, kind := range []struct {
		name, format string
		list, remove []string
	}{
		{name: "container", format: "{{.Names}}", list: []string{"--all"}, remove: []string{"--force", "--volumes"}},
		{name: "image", format: "{{.Repository}}:{{.Tag}}"},
		{name: "volume", format: "{{.Name}}"},
		{name: "network", format: "{{.Name}}"},
	} {
		list := append([]string{kind.name, "ls", "--filter", "label=" + ownerLabel + "=" + name, "--format", kind.format}, kind.list...)
		output, err := docker(ctx, commandTimeout, list...)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		for _, object := range strings.Fields(output) {
			if !strings.HasPrefix(object, namePrefix) {
				continue
			}
			remove := append([]string{kind.name, "rm"}, kind.remove...)
			if _, err := docker(ctx, removeTimeout, append(remove, "--", object)...); err != nil {
				failures = append(failures, err)
				continue
			}
			removed = append(removed, kind.name+" "+object)
		}
	}
	if len(failures) > 0 {
		return removed, errors.Join(failures...)
	}
	return removed, os.Remove(path)
}
