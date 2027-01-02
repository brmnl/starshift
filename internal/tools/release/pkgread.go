package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
)

// The readers of this file read what release check needs from a package:
// its fields, its scripts and its files with their modes, owners and
// content. They read the packages that nFPM writes with gzip compression
// and refuse any other compression.

// maxPackageEntry bounds the content of one file of a package, as
// maxEntry does for an archive.
const maxPackageEntry = 256 << 20

// packageEntry is a file, folder or link that a package installs.
type packageEntry struct {
	// path is absolute and clean, without a final slash.
	path       string
	mode       int64 // the permission bits
	dir        bool
	regular    bool
	owner      string
	group      string
	uid, gid   int
	licence    bool // an RPM file marked as a licence
	content    []byte
	linkTarget string
}

// packageContent is what release check reads from a package.
type packageContent struct {
	name, version, release, arch string
	depends, recommends          []string
	// scripts names every script that runs at installation, upgrade,
	// removal or by a trigger, and every other member of the control data
	// of a Debian package but its fields and its checksums.
	scripts []string
	// entries are the files and folders that the package installs.
	entries []packageEntry
}

// readDeb reads a Debian package: an ar archive of debian-binary,
// control.tar.gz and data.tar.gz.
func readDeb(content []byte) (packageContent, error) {
	members, err := readAr(content)
	if err != nil {
		return packageContent{}, err
	}
	var names []string
	for _, m := range members {
		names = append(names, m.name)
	}
	if want := []string{"debian-binary", "control.tar.gz", "data.tar.gz"}; strings.Join(names, " ") != strings.Join(want, " ") {
		return packageContent{}, fmt.Errorf("the package holds the members %q, not %q", names, want)
	}
	if string(members[0].content) != "2.0\n" {
		return packageContent{}, fmt.Errorf("debian-binary is %q, not the format 2.0", members[0].content)
	}
	var out packageContent
	control, err := readTarGz(members[1].content)
	if err != nil {
		return packageContent{}, fmt.Errorf("control.tar.gz: %w", err)
	}
	var fields map[string]string
	for _, e := range control {
		switch {
		case e.dir && e.path == "/":
		case e.path == "/control":
			fields = parseControl(string(e.content))
		case e.path == "/md5sums":
		default:
			out.scripts = append(out.scripts, strings.TrimPrefix(e.path, "/"))
		}
	}
	if fields == nil {
		return packageContent{}, errors.New("control.tar.gz holds no file control")
	}
	out.name, out.version, out.arch = fields["Package"], fields["Version"], fields["Architecture"]
	out.depends, out.recommends = splitList(fields["Depends"]), splitList(fields["Recommends"])
	if out.entries, err = readTarGz(members[2].content); err != nil {
		return packageContent{}, fmt.Errorf("data.tar.gz: %w", err)
	}
	return out, nil
}

// arMember is a member of an ar archive.
type arMember struct {
	name    string
	content []byte
}

// readAr reads an ar archive in the common format, whose names have at most
// 16 bytes.
func readAr(content []byte) ([]arMember, error) {
	const magic = "!<arch>\n"
	if !bytes.HasPrefix(content, []byte(magic)) {
		return nil, errors.New("the file is no ar archive")
	}
	rest := content[len(magic):]
	var members []arMember
	for len(rest) > 0 {
		if len(rest) < 60 {
			return nil, errors.New("the ar archive ends inside a header")
		}
		header := rest[:60]
		if string(header[58:60]) != "`\n" {
			return nil, errors.New("an ar header has no end marker")
		}
		size, err := strconv.ParseInt(strings.TrimSpace(string(header[48:58])), 10, 64)
		if err != nil || size < 0 || size > int64(len(rest)-60) {
			return nil, fmt.Errorf("an ar header has the size %q", header[48:58])
		}
		name := strings.TrimSuffix(strings.TrimSpace(string(header[:16])), "/")
		members = append(members, arMember{name: name, content: rest[60 : 60+size]})
		next := 60 + size
		if next%2 == 1 && next < int64(len(rest)) {
			next++
		}
		rest = rest[next:]
	}
	return members, nil
}

// readTarGz reads the entries of a gzip-compressed tar archive of a
// package.
func readTarGz(content []byte) ([]packageEntry, error) {
	compressed, err := gzip.NewReader(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	defer func() { _ = compressed.Close() }()
	reader := tar.NewReader(compressed)
	var entries []packageEntry
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		if header.Size > maxPackageEntry {
			return nil, fmt.Errorf("%s: %d bytes, more than the %d that a check reads", header.Name, header.Size, maxPackageEntry)
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", header.Name, err)
		}
		entries = append(entries, packageEntry{
			path: path.Clean("/" + header.Name), mode: header.Mode & 0o7777,
			dir: header.Typeflag == tar.TypeDir, regular: header.Typeflag == tar.TypeReg,
			owner: header.Uname, group: header.Gname, uid: header.Uid, gid: header.Gid,
			content: data, linkTarget: header.Linkname,
		})
	}
}

// parseControl returns the fields of a control file of a Debian package.
// A continuation line is added to the field before it.
func parseControl(text string) map[string]string {
	fields := map[string]string{}
	last := ""
	for line := range strings.SplitSeq(text, "\n") {
		if line == "" {
			continue
		}
		if (line[0] == ' ' || line[0] == '\t') && last != "" {
			fields[last] += "\n" + strings.TrimSpace(line)
			continue
		}
		name, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		last = name
		fields[name] = strings.TrimSpace(value)
	}
	return fields
}

// splitList returns the entries of a list of packages of a control file.
func splitList(list string) []string {
	var out []string
	for item := range strings.SplitSeq(list, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// The tags of an RPM header that release check reads.
const (
	rpmTagName              = 1000
	rpmTagVersion           = 1001
	rpmTagRelease           = 1002
	rpmTagArch              = 1022
	rpmTagFileModes         = 1030
	rpmTagFileFlags         = 1037
	rpmTagFileUserName      = 1039
	rpmTagFileGroupName     = 1040
	rpmTagRequireName       = 1049
	rpmTagFileLinkTos       = 1036
	rpmTagDirIndexes        = 1116
	rpmTagBaseNames         = 1117
	rpmTagDirNames          = 1118
	rpmTagPayloadFormat     = 1124
	rpmTagPayloadCompressor = 1125
	rpmTagRecommendName     = 5046

	// rpmFileLicence is the flag of a file that is a licence.
	rpmFileLicence = 1 << 7
)

// rpmScriptTags returns the tags of an RPM header that hold a script or
// the program of a script: those of installation, removal and the
// transaction, of verification, and of triggers and file triggers, with
// the numbers of rpm 4.19.
func rpmScriptTags() map[int32]string {
	return map[int32]string{
		1023: "%pre", 1024: "%post", 1025: "%preun", 1026: "%postun",
		1085: "%pre program", 1086: "%post program", 1087: "%preun program", 1088: "%postun program",
		1151: "%pretrans", 1152: "%posttrans", 1153: "%pretrans program", 1154: "%posttrans program",
		1065: "%trigger", 1092: "%trigger program", 1079: "%verifyscript", 1091: "%verifyscript program",
		5066: "%filetrigger", 5067: "%filetrigger program", 5076: "%transfiletrigger", 5077: "%transfiletrigger program",
		5103: "%preuntrans", 5104: "%postuntrans", 5105: "%preuntrans program", 5106: "%postuntrans program",
	}
}

// rpmValue is the value of a tag of an RPM header.
type rpmValue struct {
	strings []string
	ints    []int64
}

// readRPM reads an RPM package: the lead, the signature header, the header
// and the payload, a cpio archive compressed with gzip.
func readRPM(content []byte) (packageContent, error) {
	if len(content) < 96 || !bytes.Equal(content[:4], []byte{0xed, 0xab, 0xee, 0xdb}) {
		return packageContent{}, errors.New("the file is no RPM package")
	}
	_, size, err := readRPMHeader(content[96:])
	if err != nil {
		return packageContent{}, fmt.Errorf("the signature header: %w", err)
	}
	offset := 96 + size
	offset += (8 - offset%8) % 8
	if offset > len(content) {
		return packageContent{}, errors.New("the package ends inside the signature header")
	}
	tags, size, err := readRPMHeader(content[offset:])
	if err != nil {
		return packageContent{}, fmt.Errorf("the header: %w", err)
	}
	payload := content[offset+size:]
	first := func(tag int32) string {
		if v := tags[tag].strings; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	out := packageContent{
		name: first(rpmTagName), version: first(rpmTagVersion), release: first(rpmTagRelease), arch: first(rpmTagArch),
		recommends: tags[rpmTagRecommendName].strings,
	}
	for _, r := range tags[rpmTagRequireName].strings {
		// The features of rpm itself that the package needs.
		if !strings.HasPrefix(r, "rpmlib(") {
			out.depends = append(out.depends, r)
		}
	}
	for tag, name := range rpmScriptTags() {
		if _, found := tags[tag]; found {
			out.scripts = append(out.scripts, name)
		}
	}
	if f := first(rpmTagPayloadFormat); f != "cpio" {
		return packageContent{}, fmt.Errorf("the payload has the format %q, not cpio", f)
	}
	if c := first(rpmTagPayloadCompressor); c != "gzip" {
		return packageContent{}, fmt.Errorf("the payload is compressed with %q, not gzip", c)
	}
	base, dirs, indexes := tags[rpmTagBaseNames].strings, tags[rpmTagDirNames].strings, tags[rpmTagDirIndexes].ints
	modes, flags := tags[rpmTagFileModes].ints, tags[rpmTagFileFlags].ints
	users, groups, links := tags[rpmTagFileUserName].strings, tags[rpmTagFileGroupName].strings, tags[rpmTagFileLinkTos].strings
	for _, list := range []int{len(indexes), len(modes), len(flags), len(users), len(groups), len(links)} {
		if list != len(base) {
			return packageContent{}, errors.New("the lists of files of the header have different lengths")
		}
	}
	files, err := readCpioGz(payload)
	if err != nil {
		return packageContent{}, fmt.Errorf("the payload: %w", err)
	}
	for i, name := range base {
		if indexes[i] < 0 || int(indexes[i]) >= len(dirs) {
			return packageContent{}, fmt.Errorf("the file %s has no folder", name)
		}
		p := path.Clean(dirs[indexes[i]] + name)
		mode := modes[i] & 0xffff
		e := packageEntry{
			path: p, mode: mode & 0o7777, dir: mode&0o170000 == 0o040000, regular: mode&0o170000 == 0o100000,
			owner: users[i], group: groups[i], licence: flags[i]&rpmFileLicence != 0, linkTarget: links[i],
		}
		if e.regular {
			data, found := files[p]
			if !found {
				return packageContent{}, fmt.Errorf("the payload holds no content of %s", p)
			}
			e.content = data
		}
		out.entries = append(out.entries, e)
	}
	return out, nil
}

// readRPMHeader reads a header structure of an RPM package and returns its
// tags and its size in bytes.
func readRPMHeader(data []byte) (map[int32]rpmValue, int, error) {
	if len(data) < 16 || !bytes.Equal(data[:3], []byte{0x8e, 0xad, 0xe8}) {
		return nil, 0, errors.New("no header magic")
	}
	count, size := int(binary.BigEndian.Uint32(data[8:12])), int(binary.BigEndian.Uint32(data[12:16]))
	start := 16 + count*16
	if count > 1<<16 || size > 64<<20 || start+size > len(data) {
		return nil, 0, errors.New("the header is larger than the file")
	}
	store := data[start : start+size]
	tags := map[int32]rpmValue{}
	for i := range count {
		entry := data[16+i*16 : 32+i*16]
		tag := int32(binary.BigEndian.Uint32(entry[0:4])) //nolint:gosec // A tag is a signed number of 32 bits.
		kind := binary.BigEndian.Uint32(entry[4:8])
		offset, n := int(binary.BigEndian.Uint32(entry[8:12])), int(binary.BigEndian.Uint32(entry[12:16]))
		if offset > len(store) || n > len(store) {
			return nil, 0, fmt.Errorf("the tag %d lies outside the header", tag)
		}
		var v rpmValue
		switch kind {
		case 3, 4: // INT16, INT32
			width := 2 * int(kind-2)
			if offset+n*width > len(store) {
				return nil, 0, fmt.Errorf("the tag %d lies outside the header", tag)
			}
			for j := range n {
				at := store[offset+j*width:]
				if width == 2 {
					v.ints = append(v.ints, int64(binary.BigEndian.Uint16(at)))
				} else {
					v.ints = append(v.ints, int64(int32(binary.BigEndian.Uint32(at)))) //nolint:gosec // A value of 32 bits.
				}
			}
		case 6, 8, 9: // STRING, STRING_ARRAY, I18NSTRING
			rest := store[offset:]
			for range n {
				end := bytes.IndexByte(rest, 0)
				if end < 0 {
					return nil, 0, fmt.Errorf("the tag %d holds a string without an end", tag)
				}
				v.strings = append(v.strings, string(rest[:end]))
				rest = rest[end+1:]
			}
		}
		tags[tag] = v
	}
	return tags, start + size, nil
}

// readCpioGz reads the regular files of a gzip-compressed cpio archive in
// the format "newc" and returns their content by absolute path.
func readCpioGz(content []byte) (map[string][]byte, error) {
	compressed, err := gzip.NewReader(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	defer func() { _ = compressed.Close() }()
	data, err := io.ReadAll(io.LimitReader(compressed, 4*maxPackageEntry))
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for at := 0; ; {
		if at+110 > len(data) {
			return nil, errors.New("the archive ends inside a header")
		}
		header := data[at : at+110]
		if magic := string(header[:6]); magic != "070701" && magic != "070702" {
			return nil, fmt.Errorf("a header has the magic %q, not that of the format newc", magic)
		}
		field := func(i int) (int, error) {
			v, err := strconv.ParseUint(string(header[6+i*8:14+i*8]), 16, 32)
			if err != nil {
				return 0, err
			}
			// An int holds 31 bits on every platform; a larger value is
			// no size or mode that a package of the release can have.
			if v > math.MaxInt32 {
				return 0, fmt.Errorf("the value %d is larger than %d", v, math.MaxInt32)
			}
			return int(v), nil
		}
		mode, err1 := field(1)
		size, err2 := field(6)
		nameSize, err3 := field(11)
		if err := errors.Join(err1, err2, err3); err != nil {
			return nil, fmt.Errorf("a header field: %w", err)
		}
		nameEnd := at + 110 + nameSize
		if nameSize < 1 || nameEnd > len(data) {
			return nil, errors.New("a name lies outside the archive")
		}
		name := string(data[at+110 : nameEnd-1])
		start := nameEnd + (4-nameEnd%4)%4
		if name == "TRAILER!!!" {
			return files, nil
		}
		if start+size > len(data) {
			return nil, fmt.Errorf("%s: the content lies outside the archive", name)
		}
		if mode&0o170000 == 0o100000 {
			files[path.Clean("/"+name)] = data[start : start+size]
		}
		end := start + size
		at = end + (4-end%4)%4
	}
}
