package deploy

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	// The package is named rendered here, because the tests of this
	// package have a function definition.
	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
)

// The files of the user database of an image, against which the user and
// the group of a container are resolved (docs/spec/12-secrets.md, SCT-018),
// and the most that is read of each.
const (
	passwdFile   = "/etc/passwd"
	groupFile    = "/etc/group"
	maxUserFile  = 1 << 20
	secretsMode  = 0o500
	parentMode   = 0o755
	rootIdentity = 0
)

// owner is the user and the group that a container runs as, by number.
type owner struct {
	uid, gid int
}

// placed is one secret file with what the check of its destination found:
// the deepest directory of its path that exists in the container, into
// which the archive is extracted, and the directories below it that do
// not exist and are created.
type placed struct {
	file File
	// base is the deepest existing directory of the path.
	base string
	// missing holds the directories between base and the file that do
	// not exist, from the top down.
	missing []string
}

// deliver copies the secret files of a definition into a container that
// was created and not started (rule R3, step 3; docs/spec/12-secrets.md,
// SCT-018 and SCT-019). It reads the container to learn its mounts and
// its user, resolves the user and the group against the user database of
// the image, and checks each destination: no component of the path is a
// symbolic link, and the destination lies at or inside no mount of the
// container. Then it extracts one archive into each deepest existing
// directory, which holds the files with their content, their mode and
// their owner, and the directories that are missing.
//
// A refusal and a failed copy return a *failure that names the secret
// and the destination, after which the caller clears the container. The
// value of a secret is in the archive alone, never in a text.
func (r *run) deliver(ctx context.Context, c created, files []File) error {
	observed, err := r.inspect(ctx, c.id)
	if err != nil {
		if lostServer(err) {
			return r.unknown(stepCopy, err)
		}
		return &failure{kind: failedCreate, message: r.undelivered(files), text: fmt.Sprintf("the new container could not be inspected: %v; the container %s was not started", err, c.name)}
	}
	who, err := r.ownerOf(ctx, c.id, observed.User)
	var unknownOwner *failure
	if errors.As(err, &unknownOwner) {
		unknownOwner.message = r.undelivered(files)
		unknownOwner.text += "; the container " + c.name + " was not started"
	}
	if err != nil {
		return err
	}
	var all []placed
	for _, file := range files {
		p, err := r.destination(ctx, c, file, observed.Mounts)
		if err != nil {
			return err
		}
		all = append(all, p)
	}
	for _, base := range bases(all) {
		archive, err := archiveOf(base, all, who, r.server.now())
		if err != nil {
			return &failure{kind: failedCreate, text: fmt.Sprintf("the archive of the secret files could not be made: %v", err)}
		}
		if err := r.allowed(ctx, stepCopy); err != nil {
			return err
		}
		requestCtx, cancel := r.deadline(ctx)
		err = r.server.Engine.ContainerUpload(requestCtx, c.id, base, bytes.NewReader(archive))
		cancel()
		if err != nil {
			if lostServer(err) {
				return r.unknown(stepCopy, err)
			}
			return &failure{kind: failedCreate, message: r.undelivered(filesIn(base, all)), text: fmt.Sprintf("the copy into %s failed: %v; the container %s was not started", base, err, c.name)}
		}
	}
	return nil
}

// undelivered returns the message of a delivery that failed for the
// files: it names each secret with its destination and the service.
func (r *run) undelivered(files []File) string {
	var parts []string
	for _, file := range files {
		parts = append(parts, file.Secret+" to "+file.Path)
	}
	subject := "the secret "
	if len(files) > 1 {
		subject = "the secrets "
	}
	return subject + strings.Join(parts, ", ") + " could not be delivered in the new container of " + r.target.Name
}

// refusedDestination returns the failure of a destination that the check
// refuses: it names the service, the secret, the destination and what
// was found there (SCT-019).
func (r *run) refusedDestination(c created, file File, found string) *failure {
	return &failure{
		kind:    failedCreate,
		message: "the secret " + file.Secret + " cannot be delivered to " + file.Path + " in the new container of " + r.target.Name,
		text:    found + "; a secret file is never written through a symbolic link or into a mount, where it could outlive the container; the container " + c.name + " was not started",
	}
}

// destination checks the destination of one secret file in a container
// (SCT-019): it finds the deepest directory of the path that exists and
// refuses a path that lies at or inside a mount, one with a component
// that is a symbolic link, one with a component above the file that is
// no directory, and one that is a directory.
func (r *run) destination(ctx context.Context, c created, file File, mounts []engine.Mount) (placed, error) {
	for _, mount := range mounts {
		if within(file.Path, mount.Target) {
			kind := "a mount"
			switch mount.Type {
			case engine.MountVolume:
				kind = "the volume"
			case engine.MountBind:
				kind = "the bind mount"
			case engine.MountTmpfs:
				kind = "the temporary filesystem"
			}
			return placed{}, r.refusedDestination(c, file, "the destination lies in "+kind+" at "+mount.Target)
		}
	}
	components := strings.Split(strings.TrimPrefix(file.Path, "/"), "/")
	p := placed{file: file, base: "/"}
	for i := range components {
		current := "/" + strings.Join(components[:i+1], "/")
		last := i == len(components)-1
		requestCtx, cancel := r.deadline(ctx)
		stat, err := r.server.Engine.ContainerStatPath(requestCtx, c.id, current)
		cancel()
		var response *engine.ResponseError
		switch {
		case errors.As(err, &response) && response.Status == 404:
			// This component and every one below it do not exist: the
			// directories among them are created.
			p.missing = slices.Clone(components[i : len(components)-1])
			for j := range p.missing {
				p.missing[j] = "/" + strings.Join(components[:i+j+1], "/")
			}
			return p, nil
		case lostServer(err):
			return placed{}, r.unknown(stepCopy, err)
		case err != nil:
			return placed{}, &failure{kind: failedCreate, message: r.undelivered([]File{file}), text: fmt.Sprintf("the destination %s could not be checked: %v; the container %s was not started", current, err, c.name)}
		case stat.Mode&fs.ModeSymlink != 0:
			target := stat.LinkTarget
			if target == "" {
				target = "a path that the engine did not state"
			}
			return placed{}, r.refusedDestination(c, file, current+" is a symbolic link to "+target)
		case !last && !stat.Mode.IsDir():
			return placed{}, r.refusedDestination(c, file, current+" is no directory")
		case last && stat.Mode.IsDir():
			return placed{}, r.refusedDestination(c, file, current+" is a directory")
		case !last:
			p.base = current
		}
	}
	return p, nil
}

// within reports whether a path lies at or inside another path.
func within(p, top string) bool {
	top = strings.TrimSuffix(top, "/")
	return p == top || top == "" || strings.HasPrefix(p, top+"/")
}

// bases returns the deepest existing directories of the files, each once,
// in ascending order.
func bases(all []placed) []string {
	var found []string
	for _, p := range all {
		if !slices.Contains(found, p.base) {
			found = append(found, p.base)
		}
	}
	slices.Sort(found)
	return found
}

// filesIn returns the files that are extracted into a directory.
func filesIn(base string, all []placed) []File {
	var files []File
	for _, p := range all {
		if p.base == base {
			files = append(files, p.file)
		}
	}
	return files
}

// archiveOf returns the archive that is extracted into one directory: the
// directories that are missing below it, then the files, each with its
// path relative to the directory. The directory /run/secrets belongs to
// the owner of the files and has the mode 0500, with read and search
// access for the group or for others where a file in it grants read
// access to them; another directory belongs to root and has the mode 0755
// (SCT-018). An existing directory is not in the archive and stays as it
// is.
func archiveOf(base string, all []placed, who owner, now time.Time) ([]byte, error) {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	var directories []string
	for _, p := range all {
		if p.base != base {
			continue
		}
		for _, directory := range p.missing {
			if !slices.Contains(directories, directory) {
				directories = append(directories, directory)
			}
		}
	}
	// A directory precedes the directories and the files below it.
	slices.SortFunc(directories, func(a, b string) int { return strings.Count(a, "/") - strings.Count(b, "/") })
	for _, directory := range directories {
		header := &tar.Header{Typeflag: tar.TypeDir, Name: relative(base, directory) + "/", Mode: parentMode, Uid: rootIdentity, Gid: rootIdentity, ModTime: now, Format: tar.FormatPAX}
		if directory == rendered.SecretsFolder {
			header.Mode, header.Uid, header.Gid = int64(secretsFolderMode(all)), who.uid, who.gid
		}
		if err := w.WriteHeader(header); err != nil {
			return nil, err
		}
	}
	for _, p := range all {
		if p.base != base {
			continue
		}
		content := p.file.Value.Reveal()
		header := &tar.Header{Typeflag: tar.TypeReg, Name: relative(base, p.file.Path), Mode: int64(p.file.Mode.Perm()), Uid: who.uid, Gid: who.gid, Size: int64(len(content)), ModTime: now, Format: tar.FormatPAX}
		if err := w.WriteHeader(header); err != nil {
			return nil, err
		}
		if _, err := w.Write(content); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// secretsFolderMode returns the mode of the directory /run/secrets where
// it is created: 0500, with read and search access for the group and for
// others where a file in it grants read access to them (SCT-018).
func secretsFolderMode(all []placed) fs.FileMode {
	mode := fs.FileMode(secretsMode)
	for _, p := range all {
		if path.Dir(p.file.Path) != rendered.SecretsFolder {
			continue
		}
		if p.file.Mode&0o040 != 0 {
			mode |= 0o050
		}
		if p.file.Mode&0o004 != 0 {
			mode |= 0o005
		}
	}
	return mode
}

// relative returns a path below a directory relative to it.
func relative(base, p string) string {
	if base == "/" {
		return strings.TrimPrefix(p, "/")
	}
	return strings.TrimPrefix(p, base+"/")
}

// ownerOf returns the user and the group that a container runs as, by
// number: its user, as the configuration or the image states it, resolved
// against the user database of the image, or root where it states none
// (SCT-018). A user is a name or a number, optionally followed by a colon
// and a group, which is a name or a number as well. A user without a
// group has the group of its entry in the user database, or the group 0
// where a number has none. A name that the user database does not hold
// refuses the delivery, as the engine refuses the start of such a
// container.
func (r *run) ownerOf(ctx context.Context, id, user string) (owner, error) {
	if user == "" {
		return owner{}, nil
	}
	userPart, groupPart, grouped := strings.Cut(user, ":")
	who := owner{}
	uid, numeric := number(userPart)
	if numeric && grouped {
		if gid, ok := number(groupPart); ok {
			// Both are numbers: the user database is not needed.
			return owner{uid: uid, gid: gid}, nil
		}
	}
	accounts, err := r.userFile(ctx, id, passwdFile)
	if err != nil {
		return owner{}, err
	}
	entry, found := lookup(accounts, userPart, numeric, uid)
	switch {
	case found:
		who.uid, who.gid = entry[0], entry[1]
	case numeric:
		who.uid = uid
	default:
		return owner{}, &failure{kind: failedCreate, text: "the container runs as the user " + strconv.Quote(userPart) + ", which " + passwdFile + " of the image does not hold, so the owner of the files is not known"}
	}
	if !grouped {
		return who, nil
	}
	if gid, ok := number(groupPart); ok {
		who.gid = gid
		return who, nil
	}
	groups, err := r.userFile(ctx, id, groupFile)
	if err != nil {
		return owner{}, err
	}
	group, found := lookup(groups, groupPart, false, 0)
	if !found {
		return owner{}, &failure{kind: failedCreate, text: "the container runs with the group " + strconv.Quote(groupPart) + ", which " + groupFile + " of the image does not hold, so the owner of the files is not known"}
	}
	who.gid = group[0]
	return who, nil
}

// userFile returns the entries of a file of the user database of the
// image of a container: for /etc/passwd the name, the user and the group
// of each account, for /etc/group the name and the group of each group.
// A file that does not exist has no entry. A symbolic link is followed
// once, to the target that the engine states.
func (r *run) userFile(ctx context.Context, id, file string) ([][]string, error) {
	read := file
	for range 2 {
		requestCtx, cancel := r.deadline(ctx)
		stat, content, err := r.server.Engine.ContainerReadFile(requestCtx, id, read, maxUserFile)
		cancel()
		var response *engine.ResponseError
		switch {
		case errors.As(err, &response) && response.Status == 404:
			return nil, nil
		case err != nil:
			if lostServer(err) {
				return nil, r.unknown(stepCopy, err)
			}
			return nil, &failure{kind: failedCreate, text: fmt.Sprintf("%s of the image could not be read: %v", file, err)}
		case stat.Mode&fs.ModeSymlink != 0 && stat.LinkTarget != "" && read == file:
			read = stat.LinkTarget
			continue
		case !stat.Mode.IsRegular() || stat.Size > maxUserFile:
			return nil, &failure{kind: failedCreate, text: file + " of the image is no regular file of at most 1 MiB, so the owner of the files is not known"}
		}
		return entries(string(content), file == passwdFile), nil
	}
	return nil, &failure{kind: failedCreate, text: file + " of the image leads through more than one symbolic link, so the owner of the files is not known"}
}

// entries reads the lines of a file of the user database: name:x:uid:gid
// for /etc/passwd, name:x:gid for /etc/group. A line that is empty, a
// comment or not of that form is passed over.
func entries(text string, accounts bool) [][]string {
	var found [][]string
	for line := range strings.Lines(text) {
		fields := strings.Split(strings.TrimRight(line, "\r\n"), ":")
		if len(fields) < 3 || fields[0] == "" || strings.HasPrefix(fields[0], "#") {
			continue
		}
		entry := []string{fields[0], fields[2]}
		if accounts {
			if len(fields) < 4 {
				continue
			}
			entry = append(entry, fields[3])
		}
		found = append(found, entry)
	}
	return found
}

// lookup finds an entry by its name, or by its number where byNumber is
// set, and returns its numbers: the user and the group of an account, the
// group of a group. The first entry that matches counts, as for the C
// library.
func lookup(found [][]string, name string, byNumber bool, id int) ([]int, bool) {
	for _, entry := range found {
		var numbers []int
		for _, field := range entry[1:] {
			n, ok := number(field)
			if !ok {
				numbers = nil
				break
			}
			numbers = append(numbers, n)
		}
		if numbers == nil {
			continue
		}
		if (byNumber && numbers[0] == id) || (!byNumber && entry[0] == name) {
			return numbers, true
		}
	}
	return nil, false
}

// number reads a decimal number of a user or a group: digits only, at
// most 10 of them.
func number(text string) (int, bool) {
	if text == "" || len(text) > 10 {
		return 0, false
	}
	for i := range len(text) {
		if text[i] < '0' || text[i] > '9' {
			return 0, false
		}
	}
	// Atoi returns an int and needs no conversion; ten digits fit it on
	// every platform of the operator machine, and a user or group number
	// is at most 2^32 - 1.
	n, err := strconv.Atoi(text)
	if err != nil || int64(n) > math.MaxUint32 {
		return 0, false
	}
	return n, true
}
