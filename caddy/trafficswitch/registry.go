package trafficswitch

import (
	"context"
	"errors"
	"fmt"

	"github.com/caddyserver/caddy/v2"

	"github.com/brmnl/starshift/caddy/internal/pointer"
	"github.com/brmnl/starshift/caddy/internal/table"
)

// services is the table of the module: the entry of each service, by the
// names of its application and of the service, and the instance that names
// the targets. It belongs to the process and not to one configuration, so
// that a reload of the configuration keeps the targets and the leases of the
// requests that began before it. Caddy documents the usage pool for state
// that outlasts a configuration. It is the one variable of the package that
// changes, and nothing reaches it except through the functions of this file.
var services = caddy.NewUsagePool() //nolint:gochecknoglobals // State that outlasts a reload of the configuration lives in a usage pool of the process, as Caddy documents it.

// serviceKey is the key of the entry of a service in the pool.
type serviceKey struct {
	app     string
	service string
}

// instanceKey is the key of the instance in the pool.
type instanceKey struct{}

// instance is the instance of the pool, with the one directory of pointer
// files of the process. Every entry holds a place of the instance in the
// pool, so it lasts as long as any service is in the table.
type instance struct {
	*table.Instance
	directory string
}

// Destruct lets the pool hold the instance. Nothing is freed.
func (*instance) Destruct() error {
	return nil
}

// entry is the entry of one service in the pool.
type entry struct {
	key      serviceKey
	file     pointer.File
	service  *table.Service
	instance *instance
}

// Destruct gives up the place that the entry holds of the instance. The pool
// calls it when the last place of the entry was given up.
func (e *entry) Destruct() error {
	_, err := services.Delete(instanceKey{})
	return err
}

// errDirectory is the refusal of a second directory of pointer files.
var errDirectory = errors.New("another directory of pointer files is in use in this process; all routes name one directory, and it does not change while a service is in the table")

// acquireInstance takes a place of the instance in the pool, and makes the
// instance when the table is empty.
func acquireInstance(directory string) (*instance, error) {
	value, _, err := services.LoadOrNew(instanceKey{}, func() (caddy.Destructor, error) {
		drawn, err := table.NewInstance()
		if err != nil {
			return nil, err
		}
		return &instance{Instance: drawn, directory: directory}, nil
	})
	if err != nil {
		return nil, err
	}
	found, ok := value.(*instance)
	if !ok || found.directory != directory {
		_, err := services.Delete(instanceKey{})
		return nil, errors.Join(errDirectory, err)
	}
	return found, nil
}

// acquire takes a place of the entry of a service in the pool, and makes the
// entry when the service is not in the table. The caller gives the place up
// with release.
func acquire(directory, app, service string) (*entry, error) {
	file, err := pointer.New(directory, app, service)
	if err != nil {
		return nil, err
	}
	key := serviceKey{app: app, service: service}
	value, _, err := services.LoadOrNew(key, func() (caddy.Destructor, error) {
		// The constructor of one key runs while the pool is not locked, so
		// it may take the place of the instance.
		owner, err := acquireInstance(directory)
		if err != nil {
			return nil, err
		}
		return &entry{key: key, file: file, service: table.NewService(owner.Instance), instance: owner}, nil
	})
	if err != nil {
		return nil, err
	}
	found, ok := value.(*entry)
	if !ok || found.file.Directory() != directory {
		return nil, errors.Join(errDirectory, release(key))
	}
	return found, nil
}

// release gives up one place of the entry of a service in the pool.
func release(key serviceKey) error {
	_, err := services.Delete(key)
	return err
}

// lookup returns the entry of a service, or nil when the service is not in
// the table. It takes no place: the entry may leave the table afterwards,
// and what is asked of it then concerns a service without a lease.
func lookup(app, service string) *entry {
	var found *entry
	services.Range(func(key, value any) bool {
		if key == (serviceKey{app: app, service: service}) {
			found, _ = value.(*entry)
		}
		return found == nil
	})
	return found
}

// snapshot returns the instance and the entries of the table, or nil and
// none when the table is empty.
func snapshot() (*instance, []*entry) {
	var owner *instance
	var entries []*entry
	services.Range(func(_, value any) bool {
		switch v := value.(type) {
		case *instance:
			owner = v
		case *entry:
			entries = append(entries, v)
		}
		return true
	})
	return owner, entries
}

// loaded is the outcome of the load of a pointer file.
type loaded struct {
	// change is the result of a load that succeeded.
	change table.Switch
	// fault is the failure of the file, or nil.
	fault *table.Fault
}

// load reads the pointer file of the entry and makes its content the current
// target. A file that is missing or damaged changes nothing. The error is
// that of a context that ended while an earlier load of the service ran.
func (e *entry) load(ctx context.Context) (loaded, error) {
	change, fault, err := e.service.Load(ctx, func() (string, *table.Fault) {
		alias, err := e.file.Read()
		if err == nil {
			return alias, nil
		}
		var failure *pointer.Error
		if errors.As(err, &failure) {
			return "", &table.Fault{Code: failure.Code, Detail: failure.Detail}
		}
		return "", &table.Fault{Code: pointer.CodeUnreadable, Detail: fmt.Sprintf("pointer file %s: cannot be read", e.file.Name())}
	})
	return loaded{change: change, fault: fault}, err
}
