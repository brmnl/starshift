package script

// The text of the script that reads the status of locks. It follows the
// rules of the other texts: it is a constant of the build, is written for
// Bash 4.0 and the flock of util-linux, and ends with one result line and
// the exit status that belongs to it. Besides the shell it starts flock
// and no other program.
//
// The script changes nothing and creates nothing: a lock file that does
// not exist is not created, and its lock is free. Whether a lock is held
// is read from the lock itself, by the test that the check of every file
// change makes (docs/design/locking.md, section 5, steps 1 and 3): under
// the shared step lock, a shared lock on the lock file is tried without
// waiting. The exclusive lock of a lock session refuses it, and a lock
// that nobody holds grants it; the script gives it up at once. A session
// that holds the lock is not touched by the attempt: its lock stays as it
// is, and nothing that it waits for or reads is changed.
//
// The shared step lock keeps the test apart from every acquisition and
// from every orderly end of a session, which hold the step lock
// exclusively. An acquisition therefore never meets the shared lock of
// this script on its lock file, and what the script reads of the holder
// file belongs to the state of the lock that it found: the holder file is
// written under the exclusive step lock only. A step lock that is not
// obtained within the wait ends the script, which then tries no lock.
//
// The result lines of the script, besides those of the other scripts:
//
//	status STATE HOLDER EVICT FREEZE ...   0   for each lock in the order of the values: its state and its three files
//	missing                               91   the state directory does not exist
//	refused file N                        82   the lock file or the step lock of the lock N is no regular file, or a directory on the way to it is none
//	step-lock-busy N                      81   the step lock of the lock N was not obtained; the lock was not tried
//
// STATE is free or held. HOLDER, EVICT and FREEZE state what was found of
// the holder file, the eviction file and the freeze file: "-" for a file
// that does not exist, "x" for one that exists and cannot be read as a
// regular file, and otherwise the number of bytes that follow the line
// for it: the file, cut after 8192 bytes or at its first NUL byte. The
// bytes of all files follow the line in the order of its words.

// statusText reads the status of one lock or of two. Values: state
// directory, seconds to wait for a step lock, number of locks, and for
// each lock its lock file, step lock, holder file, eviction file and
// freeze file.
const statusText = prelude + `
# look_way follows the directories on the way to the last component of
# the path $1 and leaves in the variable way what it found: "there" when
# each is a directory and no symbolic link, "missing" when one does not
# exist, and "unsafe" otherwise.
look_way() {
	local rest=$1 prefix=.
	way=there
	while [[ $rest == */* ]]; do
		prefix=$prefix/${rest%%/*}
		rest=${rest#*/}
		if [[ -L $prefix ]]; then
			way=unsafe
			return
		fi
		if [[ ! -e $prefix ]]; then
			way=missing
			return
		fi
		if [[ ! -d $prefix ]]; then
			way=unsafe
			return
		fi
	done
}

# look_lock_file looks at the lock file or step lock $1 of the lock $2 and
# leaves in the variable found whether it exists: "there" or "missing". A
# file that is no regular file, and one behind a directory that is none,
# ends the script.
look_lock_file() {
	local file=./$1
	look_way "$1"
	case "$way" in
	missing)
		found=missing
		return
		;;
	unsafe) finish "refused file $2" 82 ;;
	esac
	if [[ -L $file ]]; then
		finish "refused file $2" 82
	fi
	if [[ ! -e $file ]]; then
		found=missing
		return
	fi
	if [[ ! -f $file ]]; then
		finish "refused file $2" 82
	fi
	found=there
}

# note_file reads the file $1. It adds to the variable line what the
# result line states for the file, and to the list contents what follows
# the line for it: at most 8192 bytes of the file, up to its first NUL
# byte.
note_file() {
	local file=./$1 content=''
	look_way "$1"
	if [[ $way == missing ]] || [[ $way == there && ! -e $file && ! -L $file ]]; then
		line="$line -"
		return
	fi
	if [[ $way == unsafe || -L $file || ! -f $file || ! -r $file ]]; then
		line="$line x"
		return
	fi
	if ! exec 6<"$file"; then
		# The file was removed or replaced at this moment.
		if [[ ! -e $file && ! -L $file ]]; then
			line="$line -"
		else
			line="$line x"
		fi
		return
	fi
	IFS= read -r -d '' -n 8192 content <&6 || :
	exec 6<&-
	line="$line ${#content}"
	contents[kept]=$content
	kept=$((kept + 1))
}

# note_lock reads the status of the lock $1: lock file $2, step lock $3,
# holder file $4, eviction file $5, freeze file $6, seconds to wait for
# the step lock $7. The shared step lock stays on descriptor 8 until the
# files of the lock are read.
note_lock() {
	local number=$1 lock=./$2 step=./$3 state=free status
	# Without its step lock no session has ever tried the lock: it is free,
	# and the lock file is not touched.
	look_lock_file "$3" "$number"
	if [[ $found == there ]]; then
		exec 8<"$step" || finish 'failed open' 84
		# flock ends with the status 90 only when another open file holds
		# the lock or the wait ran out. Every other failure of flock has
		# another status and never counts as a held lock.
		flock -s -w "$7" -E 90 8
		status=$?
		case "$status" in
		0) ;;
		90) finish "step-lock-busy $number" 81 ;;
		*) finish 'failed flock' 84 ;;
		esac
		look_lock_file "$2" "$number"
		if [[ $found == there ]]; then
			# The session of a holder holds the lock file exclusively, so
			# a shared lock is refused. If it is granted, nobody holds the
			# lock; closing the descriptor releases it at once.
			exec 7<"$lock" || finish 'failed open' 84
			flock -s -n -E 90 7
			status=$?
			exec 7<&-
			case "$status" in
			0) ;;
			90) state=held ;;
			*) finish 'failed flock' 84 ;;
			esac
		fi
	fi
	line="$line $state"
	note_file "$4"
	note_file "$5"
	note_file "$6"
	exec 8<&-
}

main() {
	local root wait count number=0 path
	# What the functions add to: the words of the result line and the
	# bytes that follow it.
	line='' kept=0
	contents=()
	read_value root
	read_value wait
	read_value count
	case "$wait" in
	[1-9] | [1-9][0-9]) ;;
	*) finish malformed 83 ;;
	esac
	case "$count" in
	1 | 2) ;;
	*) finish malformed 83 ;;
	esac
	while [[ $number -lt $count ]]; do
		read_value 'locks[number]'
		read_value 'steps[number]'
		read_value 'holders[number]'
		read_value 'evictions[number]'
		read_value 'freezes[number]'
		# The lock file and the step lock lie in one directory below locks,
		# and the other files do not lie there.
		check_path "${locks[$number]}" malformed 83
		check_path "${steps[$number]}" malformed 83
		case "${locks[$number]}" in
		locks/*) ;;
		*) finish malformed 83 ;;
		esac
		if [[ ${locks[$number]} == "${steps[$number]}" || ${locks[$number]%/*} != "${steps[$number]%/*}" ]]; then
			finish malformed 83
		fi
		for path in "${holders[$number]}" "${evictions[$number]}" "${freezes[$number]}"; do
			check_path "$path" malformed 83
			case "$path" in
			locks | locks/*) finish malformed 83 ;;
			esac
		done
		number=$((number + 1))
	done
	exec </dev/null

	# A state directory that does not exist is told apart from one that is
	# not what it must be.
	case "$root" in
	/ | */) finish 'refused root' 82 ;;
	/*) ;;
	*) finish 'refused root' 82 ;;
	esac
	if [[ ! -e $root && ! -L $root ]]; then
		finish missing 91
	fi
	enter_root "$root"

	number=0
	while [[ $number -lt $count ]]; do
		note_lock "$((number + 1))" "${locks[$number]}" "${steps[$number]}" "${holders[$number]}" \
			"${evictions[$number]}" "${freezes[$number]}" "$wait"
		number=$((number + 1))
	done
	printf 'starshift status%s\n' "$line"
	number=0
	while [[ $number -lt $kept ]]; do
		printf '%s' "${contents[$number]}" || exit 84
		number=$((number + 1))
	done
	exit 0
}
` + epilogue
