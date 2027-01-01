package fault

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// Files reads the state directory of a server. A path is relative to the
// state directory. A file or directory that is missing is an error that
// wraps fs.ErrNotExist.
type Files interface {
	// ReadFile returns the content of a file.
	ReadFile(ctx context.Context, name string) ([]byte, error)
	// ReadDir returns the names of the entries of a directory.
	ReadDir(ctx context.Context, name string) ([]string, error)
}

// The labels by which the objects of a project and environment are found.
// Their names are owned by docs/spec/00-overview.md, section 4.4.
const (
	labelProject     = "dev.starshift.project"
	labelEnvironment = "dev.starshift.environment"
	labelService     = "dev.starshift.service"
	labelRelease     = "dev.starshift.release"
	labelHash        = "dev.starshift.config-hash"
	labelOperation   = "dev.starshift.operation"
	labelRun         = "dev.starshift.run"
	labelAnonymous   = "com.docker.volume.anonymous"
)

// serviceKey names one service of one project and environment on a
// server.
type serviceKey struct {
	project     string
	environment string
	service     string
}

// String names the service as project, environment and service.
func (k serviceKey) String() string {
	return k.project + "/" + k.environment + "/" + k.service
}

// keyOf returns the service that the labels of a container name. It
// reports false for a container that belongs to no service and for a task
// container, which carries the label of its run and is no container of a
// service in the sense of rule R2.
func keyOf(labels map[string]string) (serviceKey, bool) {
	key := serviceKey{labels[labelProject], labels[labelEnvironment], labels[labelService]}
	if _, task := labels[labelRun]; task || key.project == "" || key.environment == "" || key.service == "" {
		return serviceKey{}, false
	}
	return key, true
}

// record is what the record of a service states, for an application
// service and for a stateful service alike.
type record struct {
	file     string
	stateful bool
	wanted   string
	// container is the identifier of the container that the record
	// names, or empty.
	container string
	replacing bool
	// hash and image are the definition hash and the image of the
	// authorised definition of a stateful service, and updating states
	// that its record shows an open update.
	hash     string
	image    string
	updating bool
	// release is the release that the record of an application service
	// states.
	release string
	// routed states that the site record of the live ingress generation
	// has an entry with an upstream for the service, and pointed is then
	// the identifier of the container that carries the upstream alias of
	// its pointer file, or empty.
	routed  bool
	pointed string
}

// current returns the identifier of the current container of the service
// (design, section 4.2), or the empty string when it has none. Where the
// site record of the live ingress generation has an entry with an
// upstream for the service, the container that carries the upstream alias
// of the pointer file is the current one, and the container that the
// record of the service names does not count.
func (r record) current() string {
	if r.routed {
		return r.pointed
	}
	return r.container
}

// releaseRecord is what a release record states, as far as the checks of
// the release records need it.
type releaseRecord struct {
	// namespace is the directory of the project and environment.
	namespace string
	seq       uint64
	release   string
	status    string
	// content is the content of the file.
	content string
}

// observation is what a server shows at one moment: the containers in
// every state, and the records of the services that can be read.
type observation struct {
	containers []engine.ContainerSummary
	records    map[serviceKey]record
	// releases holds the release records that can be read, by the path
	// of their file, and broken the files of those that cannot.
	releases map[string]releaseRecord
	broken   map[string]bool
	// highest holds the highest sequence number that the name of a
	// release record states, by the directory of its project and
	// environment.
	highest map[string]uint64
	// pending are the files of the release records with the status
	// pending.
	pending []string
	// unreadable are the state files that cannot be parsed, each with
	// what is wrong. A file in the directory of the kept log tails whose
	// name is not that of a tail is one of them.
	unreadable []string
	// tails holds the service of every kept log tail, by the path of its
	// file.
	tails map[string]serviceKey
}

// observe reads the containers and the state files of a server. It makes
// its requests to the engine directly, not through an injector: an
// observation is no step of a run.
func observe(ctx context.Context, eng engine.Engine, files Files) (observation, error) {
	containers, err := eng.ContainerList(ctx, nil)
	if err != nil {
		return observation{}, fmt.Errorf("list the containers: %w", err)
	}
	o := observation{
		containers: containers,
		records:    map[serviceKey]record{},
		releases:   map[string]releaseRecord{},
		broken:     map[string]bool{},
		highest:    map[string]uint64{},
		tails:      map[string]serviceKey{},
	}
	err = eachNamespace(ctx, files, func(namespace state.Namespace) error {
		return o.readNamespace(ctx, files, namespace)
	})
	if err != nil {
		return observation{}, err
	}
	current, err := routed(ctx, files, containers)
	if err != nil {
		return observation{}, fmt.Errorf("read the ingress configuration: %w", err)
	}
	mark(o.records, current)
	return o, nil
}

// eachNamespace calls f for every project and environment that has a
// directory in the state directory.
func eachNamespace(ctx context.Context, files Files, f func(state.Namespace) error) error {
	projects, err := readDir(ctx, files, state.ProjectsDir)
	if err != nil {
		return err
	}
	for _, project := range projects {
		environments, err := readDir(ctx, files, state.ProjectsDir+"/"+project)
		if err != nil {
			return err
		}
		for _, environment := range environments {
			namespace, err := state.NewNamespace(project, environment)
			if err != nil {
				return fmt.Errorf("directory of a project and environment: %w", err)
			}
			if err := f(namespace); err != nil {
				return err
			}
		}
	}
	return nil
}

// readDir returns the entries of a directory in ascending order, without
// the temporary file that an interrupted fixed script may have left. A
// directory that is missing has no entries.
func readDir(ctx context.Context, files Files, name string) ([]string, error) {
	names, err := files.ReadDir(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the directory %s: %w", name, err)
	}
	names = slices.DeleteFunc(names, func(entry string) bool { return strings.HasPrefix(entry, ".") })
	slices.Sort(names)
	return names, nil
}

// readNamespace reads the records of one project and environment.
func (o *observation) readNamespace(ctx context.Context, files Files, namespace state.Namespace) error {
	kinds := []struct {
		dir  string
		kind state.Kind
	}{
		{namespace.ServicesDir(), state.KindService},
		{namespace.StatefulDir(), state.KindStateful},
		{namespace.ReleasesDir(), state.KindRelease},
		{namespace.HooksDir(), state.KindGate},
	}
	for _, kind := range kinds {
		names, err := readDir(ctx, files, kind.dir)
		if err != nil {
			return err
		}
		for _, name := range names {
			file := kind.dir + "/" + name
			data, err := files.ReadFile(ctx, file)
			if err != nil {
				return fmt.Errorf("read %s: %w", file, err)
			}
			if kind.kind == state.KindRelease {
				// The name of a record states its sequence number, also
				// when its content cannot be read.
				if seq, _, ok := state.ParseReleaseFile(name); ok {
					o.highest[namespace.Dir()] = max(o.highest[namespace.Dir()], seq)
				}
			}
			if err := o.readFile(namespace, kind.kind, file, name, data); err != nil {
				o.unreadable = append(o.unreadable, err.Error())
				if kind.kind == state.KindRelease {
					o.broken[file] = true
				}
			}
		}
	}
	// A kept log tail is plain text, so only its name has a form: the
	// time, the service and the container (design, section 3.1). It
	// belongs to the project and environment of its directory.
	names, err := readDir(ctx, files, namespace.LogsDir())
	if err != nil {
		return err
	}
	for _, name := range names {
		file := namespace.LogsDir() + "/" + name
		_, service, _, ok := state.ParseLogFile(name)
		if !ok {
			o.unreadable = append(o.unreadable, file+": the name is not that of a kept log tail")
			continue
		}
		o.tails[file] = serviceKey{namespace.Project(), namespace.Environment(), service}
	}
	return nil
}

// tailCounts returns the number of kept log tails of every project and
// environment that has one, by the directory of the tails.
func (o observation) tailCounts() map[string]int {
	counts := map[string]int{}
	for file := range o.tails {
		counts[file[:strings.LastIndexByte(file, '/')]]++
	}
	return counts
}

// readFile decodes one state file and keeps what the checks need of it.
// It returns an error for a file that cannot be parsed or whose name does
// not fit its content.
func (o *observation) readFile(namespace state.Namespace, kind state.Kind, file, name string, data []byte) error {
	base, isJSON := strings.CutSuffix(name, ".json")
	if !isJSON {
		return fmt.Errorf("%s: the name is not that of a %s", file, kind)
	}
	key := serviceKey{namespace.Project(), namespace.Environment(), base}
	switch kind {
	case state.KindService:
		decoded, err := state.DecodeService(file, data)
		if err != nil {
			return err
		}
		if decoded.Service != base {
			return fmt.Errorf("%s: the record names the service %q", file, decoded.Service)
		}
		r := record{file: file, wanted: decoded.Wanted, replacing: decoded.Replacing, release: decoded.Release}
		if decoded.Container != nil {
			r.container = decoded.Container.ID
		}
		o.records[key] = r
	case state.KindStateful:
		// The gate of the pre_update entries lies beside the record of
		// its service.
		if strings.HasSuffix(base, ".hooks") {
			_, err := state.DecodeGate(file, data)
			return err
		}
		decoded, err := state.DecodeStateful(file, data)
		if err != nil {
			return err
		}
		if decoded.Service != base {
			return fmt.Errorf("%s: the record names the service %q", file, decoded.Service)
		}
		r := record{
			file: file, stateful: true, wanted: decoded.Wanted, replacing: decoded.Replacing,
			hash: decoded.Current.DefinitionHash, image: decoded.Current.Image, updating: decoded.Updating,
		}
		if decoded.Container != nil {
			r.container = decoded.Container.ID
		}
		o.records[key] = r
	case state.KindRelease:
		decoded, err := state.DecodeRelease(file, data)
		if err != nil {
			return err
		}
		seq, release, ok := state.ParseReleaseFile(name)
		if !ok || seq != decoded.Seq || release != decoded.Release {
			return fmt.Errorf("%s: the name does not state the sequence number and the release of the record", file)
		}
		if decoded.Status == state.StatusPending {
			o.pending = append(o.pending, file)
		}
		if o.releases != nil {
			o.releases[file] = releaseRecord{
				namespace: namespace.Dir(), seq: decoded.Seq, release: decoded.Release,
				status: decoded.Status, content: string(data),
			}
		}
	default:
		_, err := state.DecodeGate(file, data)
		return err
	}
	return nil
}

// leftovers returns the containers that are leftovers (design, section
// 4.2): each container of a service that is not the current container of
// that service. A service without a record has no current container. A
// task container is no leftover.
func (o observation) leftovers() []engine.ContainerSummary {
	var found []engine.ContainerSummary
	for _, c := range o.containers {
		key, ok := keyOf(c.Labels)
		if ok && o.records[key].current() != c.ID {
			found = append(found, c)
		}
	}
	return found
}

// Settled reports what shows that a run has not completed on a server: a
// leftover, the mark of a service that is being replaced, a release
// record that is pending, and a state file that cannot be parsed. After a
// command that ran to its end without an interruption it returns nothing
// (plan 0002, "The test of one scenario", step 5).
//
// It is SettledAfter for a command that continues the open update of a
// stateful service: nothing is left out.
func Settled(ctx context.Context, eng engine.Engine, files Files) ([]string, error) {
	return SettledAfter(ctx, eng, files, Options{StatefulUpdate: true})
}

// SettledAfter reports what shows that a run of a command has not
// completed on a server, as Settled does, with one exception that follows
// from what the command is.
//
// The mark of a stateful service whose record shows an open update is no
// sign of a run that has not completed, unless the command is an explicit
// update or "service start": every other command leaves such a service as
// it is, and only those two continue its update (design, sections 5.4 and
// 5.7, row 3). After a deployment that ran to its end the mark is
// therefore still there, as it was before. The mark of a creation, whose
// record shows no open update, is reported for every command. That a run
// which is no update opens none, closes none and creates no container
// while one is open is checked by the Monitor (invariant 7), so the
// exception cannot hide a mark that the run itself has set.
func SettledAfter(ctx context.Context, eng engine.Engine, files Files, options Options) ([]string, error) {
	o, err := observe(ctx, eng, files)
	if err != nil {
		return nil, err
	}
	continues := options.StatefulUpdate || options.ServiceStart
	var open []string
	for _, c := range o.leftovers() {
		key, _ := keyOf(c.Labels)
		open = append(open, fmt.Sprintf("leftover: the container %s of %s, %s", c.Name, key, c.State))
	}
	for key, r := range o.records {
		if r.replacing && (continues || !r.stateful || !r.updating) {
			open = append(open, fmt.Sprintf("mark: %s is being replaced", key))
		}
	}
	for _, file := range o.pending {
		open = append(open, "pending: the release record "+file)
	}
	for _, problem := range o.unreadable {
		open = append(open, "unreadable: "+problem)
	}
	slices.Sort(open)
	return open, nil
}

// Snapshot describes the state of a server in lines that two runs of the
// same command can be compared by. What is new by design in every run is
// left out: identifiers and names of containers, operation identifiers
// and times. The lines are in ascending order.
//
// A container is described by its service, its role, its image, its
// definition hash, its release and its state; a volume and a network by
// its name and labels; a state file by its content. Lock files, holder
// files and the audit log are not described. The files of the ingress
// configuration are added with milestone M6.
//
// The kept log tails are not described either. A run that clears a
// leftover keeps its log tail (design, rule R2, step 2), so the tails of
// a run after an interruption are new by design, and the plan does not
// list them among what must be equal (plan 0002, "The test of one
// scenario", step 5). They are checked in other ways: the name of every
// tail has its form (Settled, and Monitor.Check for invariant 9), a new
// tail names a service that the run knows (Monitor.Check), and a run
// leaves no fewer tails than the run without an interruption (the test of
// a scenario).
func Snapshot(ctx context.Context, eng engine.Engine, files Files) ([]string, error) {
	lines, _, err := describe(ctx, eng, files, false)
	return lines, err
}

// describe describes the state of a server as Snapshot does. With
// history, the release records are described as a command across several
// servers leaves them (Scenario.History):
//
//   - A failed record is not described. The number of failed records is
//     returned by the directory of the records.
//   - Every other record is described without its sequence number and
//     without the name of its file, which states that number.
//   - One line names the current release of each project and environment:
//     the release of the succeeded record with the highest sequence
//     number.
func describe(ctx context.Context, eng engine.Engine, files Files, history bool) (lines []string, failed map[string]int, err error) {
	lines, err = describeObjects(ctx, eng, files)
	if err != nil {
		return nil, nil, err
	}
	stateLines, failed, err := describeFiles(ctx, files, history)
	if err != nil {
		return nil, nil, err
	}
	lines = append(lines, stateLines...)
	slices.Sort(lines)
	return lines, failed, nil
}

// describeObjects returns the lines of the containers, the volumes and
// the networks of a server.
func describeObjects(ctx context.Context, eng engine.Engine, files Files) ([]string, error) {
	o, err := observe(ctx, eng, files)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, c := range o.containers {
		lines = append(lines, describeContainer(o, c))
	}
	volumes, err := eng.VolumeList(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list the volumes: %w", err)
	}
	for _, v := range volumes {
		if _, anonymous := v.Labels[labelAnonymous]; anonymous {
			lines = append(lines, "volume, anonymous")
			continue
		}
		lines = append(lines, "volume "+v.Name+describeLabels(v.Labels))
	}
	networks, err := eng.NetworkList(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list the networks: %w", err)
	}
	for _, n := range networks {
		lines = append(lines, fmt.Sprintf("network %s internal=%t%s", n.Name, n.Internal, describeLabels(n.Labels)))
	}
	return lines, nil
}

// describeContainer returns the line of a container.
func describeContainer(o observation, c engine.ContainerSummary) string {
	key, ok := keyOf(c.Labels)
	if _, task := c.Labels[labelRun]; task {
		return fmt.Sprintf("container of %s/%s/%s, task: image=%s state=%s",
			c.Labels[labelProject], c.Labels[labelEnvironment], c.Labels[labelService], c.Image, c.State)
	}
	if !ok {
		return fmt.Sprintf("container %s, not of a service: image=%s state=%s", c.Name, c.Image, c.State)
	}
	role := "leftover"
	if o.records[key].current() == c.ID {
		role = "current"
	}
	return fmt.Sprintf("container of %s, %s: image=%s hash=%s release=%s state=%s",
		key, role, c.Image, c.Labels[labelHash], c.Labels[labelRelease], c.State)
}

// describeLabels returns the labels of an object without the operation
// that created it, in ascending order.
func describeLabels(labels map[string]string) string {
	var parts []string
	for name, value := range labels {
		if name != labelOperation {
			parts = append(parts, " "+name+"="+value)
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, "")
}

// describeFiles returns one line for every state file outside the
// ingress configuration and the locks. With history it describes the
// release records as describe states, and returns the number of failed
// records by the directory of the records.
func describeFiles(ctx context.Context, files Files, history bool) ([]string, map[string]int, error) {
	var lines []string
	failed := map[string]int{}
	read := func(file string) ([]byte, bool, error) {
		data, err := files.ReadFile(ctx, file)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("read %s: %w", file, err)
		}
		return data, true, nil
	}
	plain := func(file string) error {
		data, found, err := read(file)
		switch {
		case found && file == state.VersionFile:
			// The engine identity is that of one server: it is new for
			// every server of a test and no run writes it.
			lines = append(lines, "file "+file+": "+normaliseWithout(data, "engine_id"))
		case found:
			lines = append(lines, "file "+file+": "+normalise(data))
		}
		return err
	}
	// records describes the release records of one directory as a
	// history.
	records := func(dir string, names []string) error {
		// The current release is that of the succeeded record with the
		// highest sequence number.
		current, newest := "", uint64(0)
		for _, name := range names {
			file := dir + "/" + name
			data, found, err := read(file)
			if err != nil {
				return err
			}
			if !found {
				continue
			}
			record, err := state.DecodeRelease(file, data)
			switch {
			case err != nil:
				// A record that cannot be read is described as it is.
				lines = append(lines, "file "+file+": "+normalise(data))
			case record.Status == state.StatusFailed:
				failed[dir]++
			default:
				lines = append(lines, "release record in "+dir+": "+normaliseWithout(data, "seq"))
				if record.Status == state.StatusSucceeded && record.Seq >= newest {
					current, newest = record.Release, record.Seq
				}
			}
		}
		if current != "" {
			lines = append(lines, "current release in "+dir+": "+current)
		}
		return nil
	}
	for _, file := range []string{state.VersionFile, state.ServerLock().FreezeFile, state.ServerLock().EvictFile} {
		if err := plain(file); err != nil {
			return nil, nil, err
		}
	}
	err := eachNamespace(ctx, files, func(namespace state.Namespace) error {
		lock := namespace.Lock()
		for _, file := range []string{lock.FreezeFile, lock.EvictFile} {
			if err := plain(file); err != nil {
				return err
			}
		}
		for _, dir := range []string{namespace.ReleasesDir(), namespace.ServicesDir(), namespace.StatefulDir(), namespace.HooksDir()} {
			names, err := readDir(ctx, files, dir)
			if err != nil {
				return err
			}
			if history && dir == namespace.ReleasesDir() {
				if err := records(dir, names); err != nil {
					return err
				}
				continue
			}
			for _, name := range names {
				if err := plain(dir + "/" + name); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return lines, failed, nil
}

// normalise returns the content of a state file in a form that does not
// depend on what is new in every run: in a JSON object the operation and
// the times are replaced by a word, and so are the identifier and the
// name of the container that a record names. Content that is no JSON
// value is described by its digest.
func normalise(data []byte) string {
	return normaliseWithout(data, "")
}

// normaliseWithout returns the content of a state file as normalise
// does, with the top-level member of the given name replaced by a word
// as well, and with it the action of every stateful service: a run after
// a closed record writes a record of its own, which states what that run
// did with a stateful service that the run before it may have created. An
// empty name replaces no further member.
func normaliseWithout(data []byte, member string) string {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		sum := sha256.Sum256(data)
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	if object, isObject := value.(map[string]any); isObject && member != "" {
		if _, held := object[member]; held {
			object[member] = "not compared"
		}
		if stateful, isMap := object["stateful"].(map[string]any); isMap {
			for _, entry := range stateful {
				if service, isObject := entry.(map[string]any); isObject && service["action"] != nil {
					service["action"] = "not compared"
				}
			}
		}
	}
	blank(value, false)
	normalised, err := json.Marshal(value)
	if err != nil {
		return "not encodable: " + err.Error()
	}
	return string(normalised)
}

// blank replaces in place the members of a JSON value that are new in
// every run. inContainer states that the value is the container of a
// record.
func blank(value any, inContainer bool) {
	switch typed := value.(type) {
	case map[string]any:
		for name, member := range typed {
			switch {
			case member == nil:
			case slices.Contains([]string{"operation", "time", "created", "finished", "started", "written"}, name),
				inContainer && (name == "id" || name == "name"):
				typed[name] = "new in every run"
			default:
				blank(member, name == "container")
			}
		}
	case []any:
		for _, element := range typed {
			blank(element, false)
		}
	}
}

// Diff returns the lines that two snapshots do not share: those that only
// the wanted one has, each after a minus sign, and those that only the
// other has, each after a plus sign. Equal snapshots have an empty
// difference.
func Diff(want, got []string) []string {
	count := map[string]int{}
	for _, line := range want {
		count[line]++
	}
	var diff []string
	for _, line := range got {
		if count[line] > 0 {
			count[line]--
		} else {
			diff = append(diff, "+ "+line)
		}
	}
	for _, line := range want {
		if count[line] > 0 {
			count[line]--
			diff = append(diff, "- "+line)
		}
	}
	slices.Sort(diff)
	return diff
}
