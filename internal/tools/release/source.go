package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// vendorTimeout bounds one run of "go mod vendor".
	vendorTimeout = 10 * time.Minute
	// maxSource bounds the size of the tree of the commit that git
	// archive writes, so that a damaged repository cannot fill the memory.
	maxSource = 512 << 20
)

// sourceArchiveName returns the file name of the source archive of a
// version (DST-002).
func sourceArchiveName(version string) string {
	return fmt.Sprintf("starshift_%s_source.tar.gz", version)
}

// sourceFile is a file of the source archive, with its path below the
// top folder of the archive.
type sourceFile struct {
	name       string
	executable bool
	content    []byte
}

// sourceArchive returns the source archive of a version: every file of
// the commit HEAD of the repository, as git stores it, and the folder
// vendor that "go mod vendor" writes for the module of the repository,
// below the folder starshift-<version>, so that "go build -mod=vendor
// ./cmd/starshift" builds the program from it without the network
// (DST-002). Nothing of the machine enters it: the files are in the
// order of their paths, every file has the time at, the owner 0 and the
// mode 0644, or 0755 where git records an executable file, and the
// compressed stream has no name and no time. The archive depends only on
// the commit, on at and on the version of Go (DST-007).
func sourceArchive(ctx context.Context, repo, version string, at time.Time) ([]byte, error) {
	files, err := commitFiles(ctx, repo)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.name == "vendor" || strings.HasPrefix(f.name, "vendor/") {
			return nil, fmt.Errorf("the commit holds %s: the folder vendor of the source archive is the one that go mod vendor writes", f.name)
		}
	}
	vendored, err := vendorFiles(ctx, repo)
	if err != nil {
		return nil, err
	}
	files = append(files, vendored...)
	slices.SortFunc(files, func(a, b sourceFile) int { return strings.Compare(a.name, b.name) })
	return makeSourceTar("starshift-"+version, at, files)
}

// commitFiles returns the files of the commit HEAD as git archive writes
// them. A symbolic link or a submodule is refused: the source archive
// holds regular files only.
func commitFiles(ctx context.Context, repo string) ([]sourceFile, error) {
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "-c", "tar.umask=0022", "archive", "--format=tar", "HEAD") //nolint:gosec // The arguments are fixed, except the folder of the person who runs the command.
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "GIT_") {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git archive: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if stdout.Len() > maxSource {
		return nil, fmt.Errorf("git archive wrote %d bytes, more than the %d of a source archive", stdout.Len(), maxSource)
	}
	reader := tar.NewReader(&stdout)
	var files []sourceFile
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("the output of git archive: %w", err)
		}
		switch header.Typeflag {
		case tar.TypeXGlobalHeader, tar.TypeDir:
			continue
		case tar.TypeReg:
		default:
			return nil, fmt.Errorf("the commit holds %s, which is no regular file: the source archive holds regular files only", header.Name)
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", header.Name, err)
		}
		files = append(files, sourceFile{name: header.Name, executable: header.Mode&0o111 != 0, content: content})
	}
}

// vendorFiles returns the files that "go mod vendor" writes for the module
// of the repository, with paths below vendor/. It writes them into a
// temporary folder and leaves the repository unchanged. A module without
// a dependency gives no file (F-1137).
func vendorFiles(ctx context.Context, repo string) ([]sourceFile, error) {
	work, err := os.MkdirTemp("", "starshift-vendor-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(work) }()
	dir := filepath.Join(work, "vendor")
	ctx, cancel := context.WithTimeout(ctx, vendorTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "mod", "vendor", "-o", dir) //nolint:gosec // The folder is one that this command made.
	cmd.Dir = repo
	cmd.Env = append(goEnvironment(), "GOFLAGS=", "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go mod vendor: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var files []sourceFile
	tree := os.DirFS(dir)
	err = fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			if errors.Is(err, fs.ErrNotExist) && name == "." {
				// No dependency: go mod vendor writes no folder.
				return fs.SkipAll
			}
			return err
		case entry.IsDir():
			return nil
		case !entry.Type().IsRegular():
			return fmt.Errorf("vendor/%s is no regular file", name)
		}
		content, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		files = append(files, sourceFile{name: path.Join("vendor", name), content: content})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// makeSourceTar returns a gzip-compressed tar archive of the files below
// the folder top, with the properties that sourceArchive states. A path
// that does not fit the USTAR format is written in the PAX format, which
// records no time beyond the one of the header.
func makeSourceTar(top string, at time.Time, files []sourceFile) ([]byte, error) {
	var b bytes.Buffer
	compressed, err := gzip.NewWriterLevel(&b, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	archive := tar.NewWriter(compressed)
	for _, f := range files {
		mode := int64(0o644)
		if f.executable {
			mode = 0o755
		}
		header := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     top + "/" + f.name,
			Mode:     mode,
			Size:     int64(len(f.content)),
			ModTime:  at.UTC().Truncate(time.Second),
		}
		if err := archive.WriteHeader(header); err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
		if _, err := archive.Write(f.content); err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	if err := compressed.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// checkSourceArchive returns a problem when the source archive of a
// release is not the one that the commit HEAD of the repository and "go
// mod vendor" give at the commit time (DST-002, DST-007). A missing file
// is a problem of checkAssets.
func checkSourceArchive(ctx context.Context, repo, version, assets string) ([]string, error) {
	name := sourceArchiveName(version)
	got, err := os.ReadFile(filepath.Join(assets, name)) //nolint:gosec // The path is an argument of the person who runs the command.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	at, err := commitTime(ctx, repo)
	if err != nil {
		return nil, err
	}
	want, err := sourceArchive(ctx, repo, version, at)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(got, want) {
		return nil, nil
	}
	problem := name + " is not the source of the commit with the modules of go mod vendor (DST-002)"
	gotNames, gotErr := archiveNames(got)
	wantNames, _ := archiveNames(want)
	switch {
	case gotErr != nil:
		problem += ": the archive cannot be read: " + gotErr.Error()
	default:
		var differ []string
		for _, n := range gotNames {
			if !slices.Contains(wantNames, n) {
				differ = append(differ, "further file "+n)
			}
		}
		for _, n := range wantNames {
			if !slices.Contains(gotNames, n) {
				differ = append(differ, "missing file "+n)
			}
		}
		if len(differ) > 0 {
			problem += ": " + strings.Join(differ, ", ")
		}
	}
	return []string{problem}, nil
}

// archiveNames returns the names of the entries of a gzip-compressed tar
// archive.
func archiveNames(archive []byte) ([]string, error) {
	entries, err := readArchive(archive)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.header.Name)
	}
	return names, nil
}

// commitTime returns the commit time of HEAD.
func commitTime(ctx context.Context, repo string) (time.Time, error) {
	stamp, err := git(ctx, repo, "show", "--no-patch", "--format=%cI", "HEAD")
	if err != nil {
		return time.Time{}, err
	}
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return time.Time{}, fmt.Errorf("the commit time %q: %w", stamp, err)
	}
	return at.UTC(), nil
}
