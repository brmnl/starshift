package script

// The texts of the two scripts that read the state directory. They follow
// the rules of the other texts: each is a constant of the build, is
// written for Bash 4.0 and the utilities of GNU coreutils 8.24, and ends
// with one result line and the exit status that belongs to it. Besides
// the shell the script that reads a file starts head, and the script that
// lists a directory starts no program at all.
//
// The two scripts change nothing and create nothing. They make no check
// of a lock: a command that only reads takes none, and a file of the
// state directory is replaced as a whole, so that a reader finds the
// former content or the new one (docs/design/design.md, section 3.2).
// They make the checks of a path that the scripts which change a file
// make, with one difference: a directory on the way that does not exist
// is no refusal. The file or the directory is then missing.
//
// The result lines of the two scripts, besides those of the other
// scripts:
//
//	content                   0   only the script that reads a file: the file follows, and the line "starshift end" follows the file
//	names COUNT SIZE          0   only the script that lists: the number of names and the size of what follows
//	missing                  91   the file or the directory does not exist
//	too-large                92   only the script that lists: the names of the directory exceed 61440 bytes

// readChecks is the common part of the two scripts that read.
const readChecks = `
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

// readText prints one file of the state directory. Values: state
// directory, path.
//
// The file is opened once and printed from that descriptor, so that what
// is printed belongs to one file also when the file is replaced at that
// moment. At most 61441 bytes are printed: a caller that receives more
// than 61440 knows that the file exceeds what is read, and with the two
// lines of the script the output stays below the 65536 bytes that a
// runner keeps of the output of a script.
//
// The result line "content" is followed by the file as it is, and the
// file by the line "starshift end". An output that does not end with that
// line is not the whole file.
const readText = prelude + readChecks + `
main() {
	local root path target
	read_value root
	read_value path
	exec </dev/null
	check_read_path "$path"
	enter_root "$root"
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
	printf 'starshift content\n'
	head -c 61441 <&5 || exit 84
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
	enter_root "$root"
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
