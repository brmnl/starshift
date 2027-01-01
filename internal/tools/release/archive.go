package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"time"
)

// archiveFile is a file of an archive.
type archiveFile struct {
	name    string
	mode    int64
	content []byte
}

// makeArchive returns a gzip-compressed tar archive of the files, in the
// given order, at the top level of the archive. Nothing of the machine
// enters it: every file has the time at, the owner and group 0 without
// names, and the compressed stream has no name and no time, so that the
// archive depends only on the files, at and the version of Go (DST-007).
func makeArchive(at time.Time, files []archiveFile) ([]byte, error) {
	var b bytes.Buffer
	compressed, err := gzip.NewWriterLevel(&b, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	archive := tar.NewWriter(compressed)
	for _, f := range files {
		header := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     f.name,
			Mode:     f.mode,
			Size:     int64(len(f.content)),
			ModTime:  at.UTC().Truncate(time.Second),
			Format:   tar.FormatUSTAR,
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

// archiveEntry is a file that an archive holds.
type archiveEntry struct {
	header  *tar.Header
	content []byte
}

// readArchive returns the entries of a gzip-compressed tar archive.
func readArchive(archive []byte) ([]archiveEntry, error) {
	compressed, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	defer func() { _ = compressed.Close() }()
	reader := tar.NewReader(compressed)
	var entries []archiveEntry
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		// A binary of more than 32 MiB is refused later; the bound keeps
		// a damaged archive from filling the memory.
		const maxEntry = 256 << 20
		if header.Size > maxEntry {
			return nil, fmt.Errorf("%s: %d bytes, more than the %d that a check reads", header.Name, header.Size, maxEntry)
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", header.Name, err)
		}
		entries = append(entries, archiveEntry{header: header, content: content})
	}
}
