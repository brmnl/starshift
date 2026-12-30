package script

// The texts of the fixed scripts. They are constants of the build: no
// value is ever placed into a text. A text is written for Bash 4.0, the
// flock of util-linux and the utilities of GNU coreutils 8.24, and uses
// nothing newer. Besides the shell it starts flock, head, wc, chmod, sync,
// mv, rm and mkdir, and no other program.
//
// A script ends with exactly one result line on standard output, which
// starts with the word "starshift", and with the exit status that belongs
// to the line:
//
//	done                      0   the change is made and flushed
//	lock-lost N REASON       80   the lock N is lost; nothing was changed
//	step-lock-busy N         81   the step lock N was not obtained; nothing was changed
//	refused REASON [DEPTH]   82   a path is not safe; nothing was changed
//	malformed                83   the values do not have their form; nothing was changed
//	failed STAGE             84   a utility failed at the named stage
//	incomplete               85   the content ended early; nothing was changed
//
// Any other status, and a status without its line, is a failure of the
// shell itself.

// prelude is the common part of every script. The last line of a script
// is one compound command that ends the shell, so that the shell never
// reads the values, which follow the text on standard input, as commands.
// A text that arrives cut is either a syntax error or defines functions
// that nothing calls.
const prelude = `set -f -u
umask 0077
LC_ALL=C
export LC_ALL

# finish prints the result line $1 and ends the script with the status $2.
finish() {
	printf 'starshift %s\n' "$1"
	exit "$2"
}

# read_value reads the next value from standard input into the variable
# named $1. A value ends with one NUL byte and holds every other byte.
read_value() {
	IFS= read -r -d '' "$1" || finish malformed 83
}

# check_path ends the script with the line $2 and the status $3 unless $1
# is a relative path without an empty component and without a component
# that starts with a dot. Such a path stays below the state directory, and
# it never names a temporary file, whose name starts with a dot.
check_path() {
	case "/$1/" in
	*//* | */.*) finish "$2" "$3" ;;
	esac
}

# check_operation accepts 32 lower-case hexadecimal characters only, so
# that an empty holder file never equals the operation.
check_operation() {
	if [[ ${#1} -ne 32 ]]; then
		finish malformed 83
	fi
	case "$1" in
	*[!0-9a-f]*) finish malformed 83 ;;
	esac
}

# enter_root makes the state directory $1 the working directory. It must
# be an absolute path to a directory that is no symbolic link.
enter_root() {
	case "$1" in
	/ | */) finish 'refused root' 82 ;;
	/*) ;;
	*) finish 'refused root' 82 ;;
	esac
	if [[ -L $1 || ! -d $1 ]]; then
		finish 'refused root' 82
	fi
	cd -- "$1" || finish 'refused root' 82
}

# check_lock makes the check of every file change for one lock: number
# $1, operation $2, lock file $3, step lock $4, holder file $5, seconds
# to wait for the step lock $6. The shared step lock stays on descriptor 8
# for the first lock and on 9 for the second until the script and the
# utilities it started have ended.
check_lock() {
	local number=$1 operation=$2 lock=./$3 step=./$4 holder=./$5 first='' status
	if [[ -L $lock || ! -f $lock || -L $step || ! -f $step ]]; then
		finish "lock-lost $number missing" 80
	fi
	# flock ends with the status 90 only when another open file holds the
	# lock or the wait ran out. Every other failure of flock has another
	# status and never counts as a held lock.
	case "$number" in
	1)
		exec 8<"$step" || finish 'failed open' 84
		flock -s -w "$6" -E 90 8
		status=$?
		;;
	*)
		exec 9<"$step" || finish 'failed open' 84
		flock -s -w "$6" -E 90 9
		status=$?
		;;
	esac
	case "$status" in
	0) ;;
	90) finish "step-lock-busy $number" 81 ;;
	*) finish 'failed flock' 84 ;;
	esac
	if [[ ! -L $holder && -f $holder ]]; then
		IFS= read -r first <"$holder" || :
	fi
	if [[ $first != "$operation" ]]; then
		finish "lock-lost $number holder" 80
	fi
	# The session of the operation holds the lock file exclusively, so a
	# shared lock must be refused. If it is granted, nobody holds the lock;
	# closing the descriptor releases it at once.
	exec 7<"$lock" || finish 'failed open' 84
	flock -s -n -E 90 7
	status=$?
	exec 7<&-
	case "$status" in
	90) ;;
	0) finish "lock-lost $number free" 80 ;;
	*) finish 'failed flock' 84 ;;
	esac
}

# check_locks reads the seconds to wait for a step lock, 1 to 99, the
# number of locks, 1 or 2, and the three files of each, and makes the
# check for the operation $1.
check_locks() {
	local wait count number=0 lock step holder
	read_value wait
	case "$wait" in
	[1-9] | [1-9][0-9]) ;;
	*) finish malformed 83 ;;
	esac
	read_value count
	case "$count" in
	1 | 2) ;;
	*) finish malformed 83 ;;
	esac
	while [[ $number -lt $count ]]; do
		number=$((number + 1))
		read_value lock
		read_value step
		read_value holder
		check_path "$lock" malformed 83
		check_path "$step" malformed 83
		check_path "$holder" malformed 83
		check_lock "$number" "$1" "$lock" "$step" "$holder" "$wait"
	done
}

# check_target refuses the path $1 below locks, where nothing is ever
# deleted, renamed or replaced.
check_target() {
	check_path "$1" 'refused path' 82
	case "$1" in
	locks | locks/*) finish 'refused locks' 82 ;;
	esac
}
`

// fileChecks is the common part of the scripts that change one file.
const fileChecks = `
# check_directories refuses the path $1 unless every directory on the way
# to its last component is a directory and no symbolic link. The result
# line counts the components up to the refused one.
check_directories() {
	local rest=$1 prefix=. depth=0
	while [[ $rest == */* ]]; do
		prefix=$prefix/${rest%%/*}
		rest=${rest#*/}
		depth=$((depth + 1))
		if [[ -L $prefix || ! -d $prefix ]]; then
			finish "refused directory $depth" 82
		fi
	done
}

# check_file refuses the target $1 unless it is a regular file or missing.
check_file() {
	if [[ -L $1 ]]; then
		finish 'refused file' 82
	fi
	if [[ -e $1 && ! -f $1 ]]; then
		finish 'refused file' 82
	fi
}
`

// epilogue is the last line of every script.
const epilogue = `{ main; exit 70; }
`

// writeText writes a new file or replaces a file. Values: state
// directory, operation, path, size of the content in bytes, seconds to
// wait for a step lock, number of locks, the files of each lock; then the
// content, as exactly that many bytes.
const writeText = prelude + fileChecks + `
main() {
	local root operation path size target directory temporary mode written
	read_value root
	read_value operation
	read_value path
	read_value size
	check_operation "$operation"
	check_target "$path"
	# The size is a decimal number without a leading zero and with at most
	# ten digits.
	case "$size" in
	'' | *[!0-9]* | 0?* | ???????????*) finish malformed 83 ;;
	esac
	case "$path" in
	ingress | ingress/*) mode=0664 ;;
	*) mode=0660 ;;
	esac
	enter_root "$root"
	check_locks "$operation"
	check_directories "$path"
	target=./$path
	directory=${target%/*}
	temporary=$directory/.${target##*/}.tmp
	check_file "$target"

	# The content is written to a temporary file in the same directory and
	# flushed, the file is renamed over the target, and the directory is
	# flushed.
	rm -f -- "$temporary" || finish 'failed temporary' 84
	if ! head -c "$size" >"$temporary"; then
		rm -f -- "$temporary"
		finish 'failed temporary' 84
	fi
	exec </dev/null
	written=$(wc -c <"$temporary") || written=-1
	if [[ $written -ne $size ]]; then
		rm -f -- "$temporary"
		finish incomplete 85
	fi
	if ! chmod -- "$mode" "$temporary" || ! sync -- "$temporary"; then
		rm -f -- "$temporary"
		finish 'failed temporary' 84
	fi
	if ! mv -f -T -- "$temporary" "$target"; then
		rm -f -- "$temporary"
		finish 'failed rename' 84
	fi
	sync -- "$directory" || finish 'failed flush' 84
	finish 'done' 0
}
` + epilogue

// makeDirText creates a directory and every missing directory on the way
// to it. Values: state directory, operation, path, seconds to wait for a
// step lock, number of locks, the files of each lock.
const makeDirText = prelude + `
main() {
	local root operation path mode rest prefix=. parent depth=0
	read_value root
	read_value operation
	read_value path
	check_operation "$operation"
	check_target "$path"
	case "$path" in
	ingress | ingress/*) mode=2775 ;;
	*) mode=2770 ;;
	esac
	enter_root "$root"
	check_locks "$operation"
	exec </dev/null

	# A directory is flushed together with its parent, whether it was
	# created now or by a run that ended before its flush, so that the
	# entry is durable before anything refers to it.
	rest=$path/
	while [[ -n $rest ]]; do
		parent=$prefix
		prefix=$prefix/${rest%%/*}
		rest=${rest#*/}
		depth=$((depth + 1))
		if [[ -L $prefix ]]; then
			finish "refused directory $depth" 82
		fi
		if [[ ! -e $prefix ]]; then
			# Not every mkdir sets the set-group-ID bit from its mode, so
			# the mode of a directory that this script created is set once
			# more. A directory that exists keeps its mode.
			if mkdir -m "$mode" -- "$prefix"; then
				chmod -- "$mode" "$prefix" || finish 'failed create' 84
			elif [[ ! -d $prefix ]]; then
				finish 'failed create' 84
			fi
		fi
		if [[ -L $prefix || ! -d $prefix ]]; then
			finish "refused directory $depth" 82
		fi
		sync -- "$prefix" "$parent" || finish 'failed flush' 84
	done
	finish 'done' 0
}
` + epilogue

// removeText deletes a file. A file that is missing counts as deleted.
// Values: state directory, operation, path, seconds to wait for a step
// lock, number of locks, the files of each lock.
const removeText = prelude + fileChecks + `
main() {
	local root operation path target directory
	read_value root
	read_value operation
	read_value path
	check_operation "$operation"
	check_target "$path"
	enter_root "$root"
	check_locks "$operation"
	exec </dev/null
	check_directories "$path"
	target=./$path
	directory=${target%/*}
	check_file "$target"

	# The temporary file of an interrupted write of the same file goes
	# with it. The directory is flushed also when the file was missing: an
	# earlier run may have deleted it and ended before its flush.
	rm -f -- "$target" "$directory/.${target##*/}.tmp" || finish 'failed remove' 84
	sync -- "$directory" || finish 'failed flush' 84
	finish 'done' 0
}
` + epilogue
