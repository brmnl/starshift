package config

import (
	"slices"
	"strconv"
	"strings"
)

// The rules of this file concern what a service or task has in its file
// system: volumes and bind mounts, provisioned files, secret files,
// temporary file systems and the asset folder.

// secretsFolder is the folder of the secret files whose target is a file
// name.
const secretsFolder = "/run/secrets/"

// mount is a volume entry of a service or task as the rules see it.
type mount struct {
	v value
	// bind is true for a bind mount, whose source is a path on the server.
	bind   bool
	source string
	target string
	// writable is false for a mount with read_only or with the access ro.
	writable bool
	external bool
	shared   bool
}

// mountsOf reads the volume entries of a service or task: those in the
// string form SOURCE:TARGET[:ACCESS], and those written as a map, each key
// of which has its value of the effective configuration.
func mountsOf(d *defaulter, holder value) []mount {
	volumes, _ := holder.child("volumes")
	var mounts []mount
	for _, entry := range volumes.elements() {
		m := mount{v: entry}
		if text, isString := entry.word(); isString {
			fields := strings.Split(text, ":")
			if len(fields) < 2 {
				continue
			}
			m.source, m.target = fields[0], fields[1]
			m.writable = len(fields) < 3 || fields[2] != "ro"
			// In the string form a source that starts with "/" is a bind
			// mount of that path.
			m.bind = strings.HasPrefix(m.source, "/")
		} else if entry.isMap() {
			m.source, m.target = entry.wordAt(keySource), entry.wordAt(keyTarget)
			m.writable = d.word(entry, "read_only") != wordTrue
			m.external = d.word(entry, "external") == wordTrue
			m.shared = d.word(entry, "shared") == wordTrue
			m.bind = d.word(entry, "type") == "bind"
		} else {
			continue
		}
		mounts = append(mounts, m)
	}
	return mounts
}

// protectedPaths returns the paths of a server that no bind mount names,
// lies inside or contains (SEC-018).
func protectedPaths() []string {
	return []string{
		"/etc", "/proc", "/sys", "/dev", "/run", "/var/run", "/var/lib/docker", "/var/lib/starshift", "/root", "/home", "/boot",
	}
}

// inside reports whether the path inner is the path outer or lies inside
// it.
func inside(inner, outer string) bool {
	if outer == "/" {
		return strings.HasPrefix(inner, "/")
	}
	return inner == outer || strings.HasPrefix(inner, outer+"/")
}

// place is a path in the container of a service or task that something
// occupies.
type place struct {
	v    value
	path string
	what string
}

// places holds the paths that are occupied in one container, by their
// path. The first that occupies a path is kept.
type places map[string]place

// add notes a place, unless its path is occupied.
func (p places) add(at place) {
	if _, taken := p[at.path]; !taken {
		p[at.path] = at
	}
}

// around returns the place that is at a path or contains it, and whether
// there is one.
func (p places) around(path string) (place, bool) {
	for at := path; ; at = parentOf(at) {
		if found, taken := p[at]; taken {
			return found, true
		}
		if at == "/" || at == "" {
			return place{}, false
		}
	}
}

// parentOf returns the path of the folder that holds a path, and "/" for a
// path directly below the root.
func parentOf(path string) string {
	slash := strings.LastIndexByte(path, '/')
	if slash <= 0 {
		if slash == 0 && path != "/" {
			return "/"
		}
		return ""
	}
	return path[:slash]
}

// storage checks the volumes, provisioned files, secret files, temporary
// file systems and the asset folder of a service or task (DAT-021,
// DAT-031, SCT-017, SVC-040, SVC-045, SEC-018). svc is nil for a task.
func (s *semantics) storage(holder value, svc *serviceView) {
	mounts := mountsOf(s.defaults, holder)
	hasAssets := holder.has("assets")
	occupied := places{}
	occupy := func(at place) {
		if other, taken := occupied[at.path]; taken {
			s.fault(codeNameDuplicate, at.v, "the target is also the target of "+other.what+" of the same service or task")
		}
		occupied.add(at)
	}
	for _, m := range mounts {
		s.mount(m, holder.name(), hasAssets, svc != nil)
		if m.target != "" {
			target, _ := m.v.child(keyTarget)
			if !m.v.isMap() {
				target = m.v
			}
			occupy(place{v: target, path: m.target, what: "a volume"})
		}
	}
	files, _ := holder.child("files")
	for _, file := range files.elements() {
		if !file.isMap() {
			continue
		}
		switch hasSource, hasContent := file.has(keySource), file.has("content"); {
		case hasSource && hasContent:
			s.fault(codeKeyConflict, file, "the file has a source and a content; required is exactly one of them")
		case !hasSource && !hasContent:
			s.fault(codeKeyMissing, file, "the file has neither a source nor a content; required is exactly one of them")
		}
		if target, ok := s.require(file, keyTarget); ok {
			path, _ := target.word()
			occupy(place{v: target, path: path, what: "a provisioned file"})
		}
	}
	assets, _ := holder.child("assets")
	if assets.isMap() {
		if path, ok := s.require(assets, keyPath); ok {
			assets = path
		} else {
			assets = value{}
		}
		s.keptAssets(holder)
	}
	assetPath, hasAssetPath := assets.word()

	// A temporary file system lies in no volume, provisioned file or asset
	// folder.
	temporary, _ := holder.child("tmpfs")
	memory := places{}
	for _, entry := range temporary.elements() {
		at := entry
		if entry.isMap() {
			found := false
			if at, found = s.require(entry, keyPath); !found {
				continue
			}
		}
		path, ok := at.word()
		if !ok {
			continue
		}
		memory.add(place{v: at, path: path, what: "a temporary file system"})
		if other, found := occupied.around(path); found {
			s.fault(codeKeyConflict, at, "the path of the temporary file system is the target of "+other.what+" of the service or lies inside it")
		}
		if hasAssetPath && inside(path, assetPath) {
			s.fault(codeKeyConflict, at, "the path of the temporary file system is the asset folder of the service or lies inside it")
		}
	}
	// The asset folder shares no path with a volume, a provisioned file or
	// a temporary file system.
	if hasAssetPath {
		other, shares := occupied.around(assetPath)
		if !shares {
			other, shares = memory.around(assetPath)
		}
		for _, all := range []places{occupied, memory} {
			for _, path := range sortedPaths(all) {
				if !shares && inside(path, assetPath) {
					other, shares = all[path], true
				}
			}
		}
		if shares {
			s.fault(codeKeyConflict, assets, "the asset folder equals, contains or lies inside the target of "+other.what+" of the service")
		}
	}
	for path, at := range memory {
		if _, taken := occupied[path]; !taken {
			occupied[path] = at
		}
	}
	s.secretFiles(holder, occupied)
}

// sortedPaths returns the paths of the places in ascending order.
func sortedPaths(p places) []string {
	paths := make([]string, 0, len(p))
	for path := range p {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

// mount checks one volume entry (DAT-021, SEC-018).
func (s *semantics) mount(m mount, owner string, hasAssets, isService bool) {
	entry := m.v
	source := entry
	if entry.isMap() {
		found := false
		source, found = s.require(entry, keySource)
		s.require(entry, keyTarget)
		if !found {
			return
		}
		absolute := strings.HasPrefix(m.source, "/")
		if kind, has := entry.child("type"); has && m.bind != absolute {
			s.fault(codeKeyConflict, kind, "the type does not fit the source: a bind mount has an absolute path on the server as its source, and a volume a name")
			return
		}
		if external, has := entry.child("external"); has && m.external && m.bind {
			s.fault(codeKeyConflict, external, "external is allowed with a volume only, and the entry is a bind mount")
		}
	}
	switch {
	case m.bind && slices.Contains(dockerSockets(), m.source):
		if !isService {
			s.fault(codeKeyConflict, source, "a task cannot mount the socket of the Docker Engine: the exception docker_socket exists for a service only")
		}
	case m.bind:
		var contained []string
		for _, protected := range protectedPaths() {
			if inside(m.source, protected) {
				s.fault(codeValueInvalid, source, "the source of the bind mount is the protected path "+protected+" of the server or lies inside it")
				return
			}
			if inside(protected, m.source) {
				contained = append(contained, protected)
			}
		}
		switch len(contained) {
		case 0:
		case 1:
			s.fault(codeValueInvalid, source, "the source of the bind mount contains the protected path "+contained[0]+" of the server")
		default:
			s.fault(codeValueInvalid, source, "the source of the bind mount contains the protected paths "+list(contained)+" of the server")
		}
	case !m.external && !isManagedVolume(m.source):
		s.fault(codeValueInvalid, source, "the name of a managed volume has 1 to 40 characters from lower-case letters, digits, - and _, the first a letter or a digit; "+
			"a volume with another name is declared with external: true")
	case !m.external && hasAssets && m.source == owner+"-assets":
		s.fault(codeNameReserved, source, "the volume "+m.source+" is the asset volume of the service "+owner)
	}
}

// keptAssets checks the number of releases whose asset files are kept
// (SVC-045): at most the number of releases that are kept for rollback.
func (s *semantics) keptAssets(holder value) {
	assets, _ := holder.child("assets")
	kept, found := assets.child("keep_releases")
	number, err := strconv.Atoi(assets.wordAt("keep_releases"))
	if !found || err != nil {
		return
	}
	// The limit is a value that the file holds and that is valid, or the
	// default of the table, so it is a number.
	limit, _ := strconv.Atoi(s.defaults.scalar("deploy", "keep_releases"))
	if number > limit {
		s.fault(codeValueInvalid, kept, subject(kept, "value")+" is above deploy.keep_releases, which is "+strconv.Itoa(limit))
	}
}

// secretFiles checks the secrets that a service or task receives as files
// (SCT-017): each names a defined secret, no two have the same target
// path, and no target path lies at or below a mount or a provisioned file.
func (s *semantics) secretFiles(holder value, occupied places) {
	secrets, _ := holder.child(keySecrets)
	seen := map[string]bool{}
	for _, entry := range secrets.elements() {
		name, at := entry, entry
		target := ""
		if entry.isMap() {
			found := false
			if name, found = s.require(entry, keySource); !found {
				continue
			}
			if entry.unusable(keyTarget) {
				s.secretName(name)
				continue
			}
			if explicit, has := entry.child(keyTarget); has {
				at = explicit
			}
			target = s.word(entry, keyTarget)
		}
		s.secretName(name)
		if target == "" {
			// An entry that is a secret name equals a map with only the
			// source, whose target is that name.
			target, _ = name.word()
		}
		if target == "" {
			continue
		}
		if !strings.HasPrefix(target, "/") {
			target = secretsFolder + target
		}
		if seen[target] {
			s.fault(codeNameDuplicate, at, "two secret files of the same service or task have this target path")
			continue
		}
		seen[target] = true
		if other, found := occupied.around(target); found {
			s.fault(codeKeyConflict, at, "the target path of the secret file lies at or below the path of "+other.what+" of the service or task")
		}
	}
}
