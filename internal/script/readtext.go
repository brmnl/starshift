package script

// The texts of the two scripts that read the state directory. They follow
// the rules of the other texts: each is a constant of the build, is
// written for Bash 4.0 and the utilities of GNU coreutils 8.24, and ends
// with one result line and the exit status that belongs to it. Besides
// the shell the script that reads a file starts wc, sha256sum, tail and
// head, and the script that lists a directory starts no program at all.
//
// The two scripts change nothing and create nothing. They make no check
// of a lock: a command that only reads takes none, and a file of the
// state directory is replaced as a whole, so that a reader finds the
// former content or the new one (docs/design/design.md, section 3.2).
// They make the checks of a path that the scripts which change a file
// make, with two differences. A directory on the way that does not exist
// is no refusal: the file or the directory is then missing. And a state
// directory that does not exist is told apart from one that is not what
// it must be: the server was not set up, which no script that changes a
// file needs to tell, because it finds no lock there.
//
// The result lines of the two scripts, besides those of the other
// scripts:
//
//	piece SIZE DIGEST         0   only the script that reads a file: the size and the digest of the file; the piece follows, and the line "starshift end" follows the piece
//	names COUNT SIZE          0   only the script that lists: the number of names and the size of what follows
//	missing                  91   the file or the directory does not exist
//	no-root                  93   the state directory does not exist
//	too-large                92   the file exceeds 16777216 bytes, or the names of the directory exceed 61440 bytes

// readChecks is the common part of the two scripts that read.
const readChecks = `
# enter_state makes the state directory $1 the working directory, as
# enter_root does. A state directory that does not exist, and that is no
# symbolic link either, ends the script with the line no-root.
enter_state() {
	case "$1" in
	/ | */) finish 'refused root' 82 ;;
	/*) ;;
	*) finish 'refused root' 82 ;;
	esac
	if [[ ! -e $1 && ! -L $1 ]]; then
		finish no-root 93
	fi
	enter_root "$1"
}
# check_read_path refuses the path $1 as the scripts that change a file
# refuse it: a path that could leave the state directory, and a path below
# locks.
check_read_path() {
	check_path "$1" 'refused path' 82
	case "$1" in
	locks | locks/*) finish 'refused locks' 82 ;;
	esac
}

# find_way follows the directories on the way to the last component of
# the path $1. A directory that does not exist ends the script with the
# line missing. One that is a symbolic link or no directory is refused,
# and the result line counts the components up to the refused one.
find_way() {
	local rest=$1 prefix=. depth=0
	while [[ $rest == */* ]]; do
		prefix=$prefix/${rest%%/*}
		rest=${rest#*/}
		depth=$((depth + 1))
		if [[ -L $prefix ]]; then
			finish "refused directory $depth" 82
		fi
		if [[ ! -e $prefix ]]; then
			finish missing 91
		fi
		if [[ ! -d $prefix ]]; then
			finish "refused directory $depth" 82
		fi
	done
}
`

// readText prints one piece of one file of the state directory, with the
// size and the SHA-256 digest of the whole file. Values: state directory,
// path, offset of the piece in bytes, greatest length of the piece in
// bytes.
//
// The offset and the length are numbers, which the script checks before
// it uses them: an offset of at most eight digits and a length from 1 to
// 61440. With the two lines of the script the output of one run therefore
// stays below the 65536 bytes that a runner keeps of the output of a
// script, whatever the size of the file is. A caller reads a file that is
// larger than one piece with one run for each piece.
//
// The file is opened once, on descriptor 5, which is never read. The
// size, the digest and the piece are each read through /dev/fd/5, which
// opens the file of that descriptor once more and from its start
// (docs/design/assumptions.md, F-913). All three therefore belong to one
// file, also when the file is replaced at that moment. wc takes the file
// as its operand, so that it answers from the size of the file and reads
// nothing of it (F-914). A file of more than 16777216 bytes is not read:
// no digest is computed and nothing of it is printed.
//
// The result line "piece SIZE DIGEST" is followed by the piece: the bytes
// of the file from the offset on, at most as many as the length states,
// and none when the offset is not below the size. The piece is followed
// by the line "starshift end". An output that does not end with that line
// does not hold the whole piece.
const readText = prelude + readChecks + `
main() {
	local root path offset length target size digest
	read_value root
	read_value path
	read_value offset
	read_value length
	exec </dev/null
	# The offset is a decimal number without a leading zero and with at
	# most eight digits. The length is one from 1 to 61440.
	case "$offset" in
	'' | *[!0-9]* | 0?* | ?????????*) finish malformed 83 ;;
	esac
	case "$length" in
	'' | *[!0-9]* | 0* | ??????*) finish malformed 83 ;;
	esac
	if [[ $length -gt 61440 ]]; then
		finish malformed 83
	fi
	check_read_path "$path"
	enter_state "$root"
	find_way "$path"
	target=./$path
	if [[ -L $target ]]; then
		finish 'refused file' 82
	fi
	if [[ ! -e $target ]]; then
		finish missing 91
	fi
	if [[ ! -f $target ]]; then
		finish 'refused file' 82
	fi
	exec 5<"$target" || finish 'failed open' 84
	# wc prints the size and the name of its operand.
	size=$(wc -c -- /dev/fd/5) || finish 'failed read' 84
	size=${size#"${size%%[![:space:]]*}"}
	size=${size%%[[:space:]]*}
	case "$size" in
	'' | *[!0-9]* | 0?* | ????????????????*) finish 'failed read' 84 ;;
	esac
	if [[ $size -gt 16777216 ]]; then
		finish too-large 92
	fi
	digest=$(sha256sum </dev/fd/5) || finish 'failed read' 84
	digest=${digest%%[[:space:]]*}
	if [[ ${#digest} -ne 64 ]]; then
		finish 'failed read' 84
	fi
	case "$digest" in
	*[!0-9a-f]*) finish 'failed read' 84 ;;
	esac
	printf 'starshift piece %s %s\n' "$size" "$digest"
	if [[ $offset -lt $size ]]; then
		# tail ends by itself or by the signal of a closed pipe when head
		# has taken the piece, so only the status of head counts.
		tail -c "+$((offset + 1))" </dev/fd/5 | head -c "$length" || exit 84
	fi
	printf 'starshift end\n'
	exit 0
}
` + epilogue

// listText prints the names of the entries of one directory of the state
// directory. Values: state directory, path.
//
// The shell itself matches the names, in the order of their bytes. A name
// that starts with a dot is left out: it is the temporary file of a write
// that was interrupted. The names are not examined further: a caller
// knows the form of the names that it looks for. Names that take more
// than 61440 bytes together, each with the NUL byte that follows it, are
// not printed.
//
// The result line "names COUNT SIZE" is followed by SIZE bytes: the
// COUNT names, each followed by one NUL byte.
const listText = prelude + readChecks + `
main() {
	local root path directory entry name count=0 total=0 number=0
	names=()
	read_value root
	read_value path
	exec </dev/null
	check_read_path "$path"
	enter_state "$root"
	find_way "$path/."
	directory=./$path
	if [[ ! -r $directory || ! -x $directory ]]; then
		finish 'failed open' 84
	fi

	# Pathname expansion is switched on for the one word that matches the
	# entries, in which the path stands in quotes. No variable of the
	# environment changes what the pattern matches.
	unset GLOBIGNORE
	shopt -u dotglob failglob nocaseglob
	shopt -s nullglob
	set +f
	for entry in "$directory"/*; do
		set -f
		names[count]=${entry##*/}
		count=$((count + 1))
	done
	set -f

	while [[ $number -lt $count ]]; do
		name=${names[$number]}
		total=$((total + ${#name} + 1))
		number=$((number + 1))
	done
	if [[ $total -gt 61440 ]]; then
		finish too-large 92
	fi
	printf 'starshift names %s %s\n' "$count" "$total"
	number=0
	while [[ $number -lt $count ]]; do
		printf '%s\0' "${names[$number]}" || exit 84
		number=$((number + 1))
	done
	exit 0
}
` + epilogue
