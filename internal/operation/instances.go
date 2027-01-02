package operation

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
)

// A stateful service exists on one server at most
// (docs/spec/09-stateful-services-and-storage.md, DAT-044; design,
// locking.md, section 6, item 2). An operation that creates one for the
// first time makes these steps:
//
//   - join, before the lock phase: it reaches and checks the servers of
//     the inventory that it does not target. The lock phase then takes the
//     lock of every server of the inventory, all or none.
//   - sole, under the locks: it looks on every other server for a
//     container and a record of the service. One that is found refuses the
//     operation, and so does a server that cannot be searched.
//   - part, when the service was created, and so its record written: it
//     gives up the locks of the servers that it does not target.
//
// Every other operation that creates the service for the first time needs
// the same locks, that of the server of this one among them.

// creation is the first creation of a stateful service on a server.
type creation struct {
	site    *site
	service string
}

// creations returns the first creations of the run, from the last
// comparison of the stateful services with what their servers hold. A
// rollback makes none (DAT-008).
func (d *deployment) creations() []creation {
	if d.rollback != nil {
		return nil
	}
	var found []creation
	for _, s := range d.sites {
		for _, service := range d.request.Plan.Scope.Services {
			if s.stateful[service.Name].Action == deploy.ActionCreate {
				found = append(found, creation{site: s, service: service.Name})
			}
		}
	}
	return found
}

// foreseen returns the first creations of a run that shows no plan before
// its locks are taken: it reads the targeted servers without a lock. It
// reads nothing where the operation targets every server of the inventory
// or no stateful service, because the locks are then known. A server whose
// answer is missing gives no creation: the plan that is computed under the
// lock states what is wrong with it. It returns false when the targeted
// servers could not be reached.
func (d *deployment) foreseen(ctx context.Context) ([]creation, bool) {
	if d.rollback != nil || len(d.untargeted()) == 0 {
		return nil, true
	}
	var found []creation
	for _, service := range d.request.Plan.Scope.Services {
		if !service.Stateful {
			continue
		}
		if !d.connect(ctx) {
			return nil, false
		}
		for _, s := range d.sites {
			if !slices.Contains(service.Servers, s.server.Name) {
				continue
			}
			first, err := s.reached.FirstCreation(ctx, deploy.Target{Namespace: d.namespace, Name: service.Name})
			if err == nil && first {
				found = append(found, creation{site: s, service: service.Name})
			}
		}
	}
	return found, true
}

// untargeted returns the servers of the inventory that the operation does
// not target.
func (d *deployment) untargeted() []inventory.Server {
	return slices.DeleteFunc(slices.Clone(d.request.Plan.Inventory.Servers), func(server inventory.Server) bool {
		return slices.ContainsFunc(d.sites, func(s *site) bool { return s.server.Name == server.Name })
	})
}

// locked returns the servers whose lock the operation takes, in the order
// of the inventory: those that it targets, and those of join.
func (d *deployment) locked() []*site {
	if len(d.others) == 0 {
		return d.sites
	}
	place := func(s *site) int {
		return slices.IndexFunc(d.request.Plan.Inventory.Servers, func(server inventory.Server) bool { return server.Name == s.server.Name })
	}
	all := slices.Concat(d.sites, d.others)
	slices.SortStableFunc(all, func(a, b *site) int { return place(a) - place(b) })
	return all
}

// join reaches and checks the servers of the inventory that the operation
// does not target, for the given first creations. Without one it does
// nothing: no further server is contacted. It is called before the lock
// phase, which then takes the locks of these servers as well.
func (d *deployment) join(ctx context.Context, first []creation) bool {
	servers := d.untargeted()
	if len(first) == 0 || len(servers) == 0 {
		return true
	}
	names := make([]string, 0, len(servers))
	for _, server := range servers {
		d.others = append(d.others, &site{server: server})
		names = append(names, server.Name)
	}
	var words []string
	for _, c := range first {
		words = append(words, c.service+" on "+c.site.server.Name)
	}
	d.joined = strings.Join(words, ", ")
	d.emit(output.Notice{
		Place: output.Place{Phase: d.phase},
		Text:  "first creation of " + d.joined + ": the lock is taken on " + strings.Join(names, ", ") + " as well, and these servers are searched for an earlier instance; nothing is changed on them",
	})
	// No image is pulled there, so no registry is checked.
	return d.contact(ctx, d.others, nil)
}

// sole looks on every other server of the inventory for a container and a
// record of each service that the run creates for the first time, and
// refuses the operation where one is found or a server cannot be searched.
// Its answer counts under the locks of all of them; before they are taken
// it only saves a question.
func (d *deployment) sole(ctx context.Context, first []creation) bool {
	if len(first) == 0 {
		return true
	}
	if d.stopped(ctx) {
		return false
	}
	if len(d.others) < len(d.untargeted()) {
		// The service was there before the locks were taken and is gone
		// now, so the locks of the other servers are missing.
		for _, c := range first {
			d.fail(d.unforeseen(c))
		}
		return false
	}
	all := d.locked()
	alone := true
	for _, c := range first {
		found := make([]deploy.Instance, len(all))
		errs := each(all, func(s *site) error {
			if s == c.site {
				return nil
			}
			instance, err := s.reached.InstanceOf(ctx, deploy.Target{Namespace: d.namespace, Name: c.service})
			found[slices.Index(all, s)] = instance
			return err
		})
		if d.stopped(ctx) {
			return false
		}
		for index, s := range all {
			switch {
			case errs[index] != nil:
				alone = false
				d.fail(d.unsearched(c, s, errs[index]))
			case found[index].Found():
				alone = false
				d.fail(d.elsewhere(c, s, found[index]))
			}
		}
	}
	return alone
}

// part gives up the locks of the servers that the operation does not
// target. A lock that could not be released in an orderly way is reported
// by the finalise phase, as every other one.
func (d *deployment) part(ctx context.Context) {
	var left []*site
	for _, s := range slices.Backward(d.others) {
		place := output.Place{Phase: d.phase, Server: s.server.Name}
		d.emit(output.StepStarted{Place: place, Step: output.StepReleaseLock})
		err := s.guard.Release(context.WithoutCancel(ctx))
		d.emit(output.StepFinished{Place: place, Step: output.StepReleaseLock, State: stateOf(err)})
		if err != nil {
			if d.unreleased == nil {
				d.unreleased = map[string]*lock.ReleaseError{}
			}
			d.unreleased[s.server.Name] = releaseError(s.server.Name, err)
			left = append(left, s)
		}
	}
	d.others = left
}

// releaseError returns the error of a lock that was not released in an
// orderly way.
func releaseError(server string, err error) *lock.ReleaseError {
	var failure *lock.ReleaseError
	if errors.As(err, &failure) {
		return failure
	}
	return &lock.ReleaseError{Server: server, Cause: err}
}

// beside completes an error of a server that the operation does not
// target: the operator did not name that server, so the cause states why
// it was needed.
func (d *deployment) beside(e *exit.StructuredError) *exit.StructuredError {
	if !slices.ContainsFunc(d.others, func(s *site) bool { return s.server.Name == e.Scope.Server }) {
		return e
	}
	reported := *e
	reported.Cause += "; the first creation of " + d.joined + " needs the lock of every server of the inventory and searches each for an earlier instance"
	switch reported.Code {
	case exit.SSHIdentitySecretUnsupported:
		// To leave the server out with --servers does not help here.
		reported.Next = []exit.Action{{Action: "give the server an identity file or use the SSH agent, in the configuration, then run the command again"}}
	case exit.ServerUnreachable:
		reported.Next = []exit.Action{
			{Action: "make the server reachable and check it", Command: "starshift server check --servers " + e.Scope.Server},
			{Action: "or, when the server is lost for good, remove it from the inventory (docs/guides/stateful-services.md), then run the command again"},
		}
	}
	return &reported
}

// unforeseen returns the refusal of a first creation that was not known
// when the locks were taken.
func (d *deployment) unforeseen(c creation) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.PlanNotConfirmed,
		Message:  "the plan holds a change that was not foreseen: the first creation of " + c.service + " on " + c.site.server.Name,
		Scope:    exit.Scope{Server: c.site.server.Name, Service: c.service, Phase: string(output.PhasePreflight)},
		Cause:    "the record and the container of the service were removed after the server was read and before its lock was taken, and a first creation needs the lock of every server of the inventory",
		Observed: nothingChanged,
		Next:     []exit.Action{{Action: "run the command again", Command: d.command()}},
	}
}

// unsearched returns the refusal of a first creation because a server
// could not be searched: a service is never created on a check that could
// not be made.
func (d *deployment) unsearched(c creation, s *site, err error) *exit.StructuredError {
	reported := d.notObserved
	var lost *deploy.UnknownError
	if errors.As(err, &lost) {
		reported = func(server string, err error) *exit.StructuredError {
			return d.lostBefore(server, err, output.PhasePreflight)
		}
	}
	failure := *reported(s.server.Name, err)
	failure.Message = c.service + " is not created on " + c.site.server.Name + ", because " + s.server.Name + " could not be searched for an earlier instance: " + failure.Message
	return &failure
}

// elsewhere returns the refusal of a first creation because another server
// holds the service.
func (d *deployment) elsewhere(c creation, s *site, found deploy.Instance) *exit.StructuredError {
	var holds []string
	if len(found.Containers) > 0 {
		word := "the container "
		if len(found.Containers) > 1 {
			word = "the containers "
		}
		holds = append(holds, word+strings.Join(found.Containers, ", "))
	}
	if found.Record {
		holds = append(holds, "a record of the service")
	}
	from, to := s.server.Name, c.site.server.Name
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ServiceOnAnotherServer,
		Message:  "the stateful service " + c.service + " exists on " + from + " and is not created on " + to,
		Scope:    exit.Scope{Server: to, Service: c.service, Phase: string(output.PhasePreflight)},
		Cause:    from + " holds " + strings.Join(holds, " and ") + ", and the configuration places the service on " + to + "; a stateful service has one instance, and its data is not moved with it",
		Observed: "nothing was created on any server, and " + from + " keeps what it holds",
		Next: []exit.Action{
			{Action: "to keep the service where it is, set its key servers to " + from},
			{Action: "to move it, follow \"Move a stateful service to another server\" in docs/guides/stateful-services.md: back up its data and restore it on " + to + " first"},
			{Action: "after that, remove the service from " + from + "; its volumes stay", Command: "starshift remove --servers " + from + " --services " + c.service},
		},
	}
}
