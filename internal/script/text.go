package script

// The texts of the fixed scripts. They are constants of the build: no
// value is ever placed into a text. A text is written for Bash 4.0, the
// flock of util-linux and the utilities of GNU coreutils 8.24, and uses
// nothing newer. Besides the shell it starts flock, head, wc, chmod, sync,
// mv, rm and mkdir, and no other program. The scripts of the audit log
// also start tail and date. The script that writes a kept log tail
// starts head, wc, chmod, sync, mv and rm, and the script that prints the
// time of the server starts date.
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
// shell itself. The lock session, the scripts of the audit log and the
// scripts that read have lines of their own, which stand at their texts:
// a script that reads writes a line before the content and one after it.

// prelude is the common part of every script. The last line of a script,
// the epilogue, is one compound command that ends the shell, so that the
// shell never reads the values, which follow the text on standard input,
// as commands. A text that arrives cut is either a syntax error or defines
// functions that nothing calls.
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

`

// lockChecks is the common part of the scripts that change a file: the
// check of every file change.
const lockChecks = `# check_lock makes the check of every file change for one lock: number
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
# check for the operation $1. The holder file of the first lock is left in
# the variable first_holder.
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
		if [[ $number == 1 ]]; then
			first_holder=$holder
		fi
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
const writeText = prelude + lockChecks + fileChecks + `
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
const makeDirText = prelude + lockChecks + `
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
const removeText = prelude + lockChecks + fileChecks + `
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

// removeDirText deletes the directory of the state of a project and
// environment with everything in it. A directory that is missing counts
// as deleted. Values: state directory, operation, path, seconds to wait
// for a step lock, number of locks, the files of each lock.
const removeDirText = prelude + lockChecks + fileChecks + `
main() {
	local root operation path target parent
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
	parent=${target%/*}
	if [[ -L $target ]]; then
		finish 'refused file' 82
	fi
	if [[ -e $target && ! -d $target ]]; then
		finish 'refused file' 82
	fi
	# Only the directory of one project and environment is deleted: a path
	# of three components below projects, which holds the holder file of
	# the first lock.
	case "$path" in
	projects/*/*/*) finish 'refused path' 82 ;;
	projects/*/*) ;;
	*) finish 'refused path' 82 ;;
	esac
	if [[ $first_holder != "$path/holder" ]]; then
		finish 'refused path' 82
	fi

	# rm removes a symbolic link in the tree and never follows it (F-1300).
	# The release records go first, so that a deletion that fails part of
	# the way leaves no directory of release records without the
	# directories that are created before it (design, section 3.1). The
	# directory keeps its name until its last entry is gone: a deletion
	# that fails leaves it in place, and the next removal finds it. The
	# shared step lock is held until the script ends, so no session
	# acquires the lock while the holder file is being deleted. The parent
	# is flushed also when the directory was missing: an earlier run may
	# have deleted it and ended before its flush.
	if [[ -e $target ]]; then
		rm -r -f -- "$target/releases" "$target" || finish 'failed remove' 84
	fi
	sync -- "$parent" || finish 'failed flush' 84
	finish 'done' 0
}
` + epilogue

// sessionText is the lock session of docs/design/locking.md, section 3.
// It takes one lock, holds it while heartbeats arrive, and ends on a
// release, without a heartbeat for the lifetime, at the end of its input
// and on an eviction. Besides the shell it starts flock, mkdir, chmod,
// sync, mv and rm, and no other program.
//
// Values: state directory, operation, further lines of the holder file,
// seconds of the lifetime, seconds for which the acquisition is repeated,
// seconds to wait for the step lock at the acquisition, seconds to wait
// for it at the end, 1 where a freeze refuses the lock and 0 where it does
// not, lock file, step lock, holder file, eviction file, the freeze file
// of the lock and the freeze file of the server, each empty where there is
// none, the number of directories to flush, 0 to 16, and each of them.
//
// After the values the session reads lines:
//
//	beat N     a heartbeat with the number N, which the session answers
//	release    the session gives the lock up and ends
//
// The session writes lines that start with the word "starshift". Two
// lines do not end it:
//
//	acquired   the lock is held, and the holder file names the operation
//	alive N    the answer to the heartbeat N
//
// Every other line is the last one and has its exit status. The lines
// held and frozen are followed by SIZE bytes: the holder file, or the
// freeze file that applies, cut after 65536 bytes or at its first NUL
// byte.
//
//	ended REASON             0   the session has ended; where it held the lock, the holder file is empty or gone with its directory
//	step-lock-busy          81   the step lock was not obtained; the lock was not tried
//	refused REASON [FILE]   82   a path is not safe; the lock is not held
//	malformed               83   the values do not have their form; no lock was tried
//	failed STAGE            84   a utility failed at the named stage; the lock is not held
//	held SIZE               86   another session holds the lock
//	frozen NUMBER SIZE      87   the freeze file NUMBER applies: 1 of the lock, 2 of the server
//	stale REASON            88   the session has ended and could not write the holder file empty
//
// REASON of an end is released, input, expired, evicted or protocol.
const sessionText = prelude + `
# check_seconds ends the script unless $1 is a decimal number of at most
# four digits without a leading zero. Zero is accepted where $2 is 0.
check_seconds() {
	case "$1" in
	0)
		if [[ $2 != 0 ]]; then
			finish malformed 83
		fi
		;;
	[1-9] | [1-9][0-9] | [1-9][0-9][0-9] | [1-9][0-9][0-9][0-9]) ;;
	*) finish malformed 83 ;;
	esac
}

# check_state_path ends the script unless $1 is a safe path that does not
# lie below locks.
check_state_path() {
	check_path "$1" malformed 83
	case "$1" in
	locks | locks/*) finish malformed 83 ;;
	esac
}

# make_lock_directory creates the directory $1 of a lock file and every
# missing directory on the way to it. The directory locks itself must
# exist: "server setup" creates it.
make_lock_directory() {
	local rest=$1/ prefix=. parent
	if [[ -L ./locks || ! -d ./locks ]]; then
		finish 'refused setup' 82
	fi
	while [[ -n $rest ]]; do
		parent=$prefix
		prefix=$prefix/${rest%%/*}
		rest=${rest#*/}
		if [[ -L $prefix ]]; then
			finish 'refused directory lock' 82
		fi
		if [[ ! -e $prefix ]]; then
			if mkdir -m 2770 -- "$prefix"; then
				chmod -- 2770 "$prefix" || finish 'failed create' 84
				sync -- "$prefix" "$parent" || finish 'failed flush' 84
			elif [[ ! -d $prefix ]]; then
				finish 'failed create' 84
			fi
		fi
		if [[ -L $prefix || ! -d $prefix ]]; then
			finish 'refused directory lock' 82
		fi
	done
}

# make_lock_file creates the empty lock file $1 unless it exists. The file
# is opened for appending and nothing is written, so a file that another
# session created at the same moment is the same file and is not replaced.
# $2 names the file in a result line.
make_lock_file() {
	local file=./$1
	if [[ -L $file ]]; then
		finish "refused file $2" 82
	fi
	if [[ ! -e $file ]]; then
		umask 0117
		: >>"$file" || finish 'failed create' 84
		umask 0077
		sync -- "${file%/*}" || finish 'failed flush' 84
	fi
	if [[ -L $file || ! -f $file ]]; then
		finish "refused file $2" 82
	fi
}

# deny ends a child of the session with the reason $1 on its standard
# output.
deny() {
	printf '%s' "$1"
	exit 1
}

# write_holder writes $1 to the holder file durably: to a temporary file
# beside it, which is flushed and renamed over it, followed by a flush of
# the directory. With $2 set to 1 a missing directory of the holder file is
# created first. With 0 a missing directory ends the function without a
# write: a removal of the project and environment deleted the directory
# with its holder file, and an empty holder file is not written into a
# directory that no longer exists. The function runs only in a child of
# the session that has closed the descriptor of the lock file and keeps
# the one of the step lock, so that no new holder acquires before the
# write has ended, also when the session is killed. On a failure it
# prints the reason.
write_holder() {
	local target=./$holder rest=$holder prefix=. parent directory temporary
	while [[ $rest == */* ]]; do
		parent=$prefix
		prefix=$prefix/${rest%%/*}
		rest=${rest#*/}
		if [[ -L $prefix ]]; then
			deny 'refused directory holder'
		fi
		if [[ ! -e $prefix && $2 != 1 ]]; then
			return 0
		fi
		if [[ ! -e $prefix ]]; then
			if mkdir -m 2770 -- "$prefix"; then
				chmod -- 2770 "$prefix" || deny 'failed create'
				sync -- "$prefix" "$parent" || deny 'failed flush'
			elif [[ ! -d $prefix ]]; then
				deny 'failed create'
			fi
		fi
		if [[ -L $prefix || ! -d $prefix ]]; then
			deny 'refused directory holder'
		fi
	done
	directory=${target%/*}
	temporary=$directory/.${target##*/}.tmp
	if [[ -L $target ]]; then
		deny 'refused file holder'
	fi
	if [[ -e $target && ! -f $target ]]; then
		deny 'refused file holder'
	fi
	rm -f -- "$temporary" || deny 'failed temporary'
	if ! printf '%s' "$1" >"$temporary"; then
		rm -f -- "$temporary"
		deny 'failed temporary'
	fi
	if ! chmod -- 0660 "$temporary" || ! sync -- "$temporary"; then
		rm -f -- "$temporary"
		deny 'failed temporary'
	fi
	if ! mv -f -T -- "$temporary" "$target"; then
		rm -f -- "$temporary"
		deny 'failed rename'
	fi
	sync -- "$directory" || deny 'failed flush'
}

# read_file reads the file $1 into the variable content: at most 65536
# bytes, up to its first NUL byte. A file that cannot be read gives an
# empty content.
read_file() {
	local file=./$1
	content=''
	if [[ ! -L $file && -f $file && -r $file ]]; then
		IFS= read -r -d '' -n 65536 content <"$file" || :
	fi
}

# abandon gives the lock up after a failure of the acquisition with the
# reason $1. It writes the holder file empty where that works, so that the
# file names no operation that never held the lock, and creates no
# directory for it.
abandon() {
	(
		exec 9<&-
		write_holder '' 0
	) >/dev/null
	exec 9<&- 8<&-
	case "$1" in
	refused\ *) finish "$1" 82 ;;
	failed\ *) finish "$1" 84 ;;
	*) finish 'failed temporary' 84 ;;
	esac
}

# attempt makes the six steps of the acquisition once. It returns 0 with
# the lock held on descriptor 9. Otherwise it returns 1 with the outcome
# in the variable outcome and, for a held lock and for a freeze, the file
# to report in the variable content.
attempt() {
	local status number=0 file problem

	# Step 1: the exclusive step lock. While a fixed script of an earlier
	# operation changes a file, it is not obtained.
	exec 8<"$step" || finish 'failed open' 84
	flock -x -w "$step_wait" -E 90 8
	status=$?
	case "$status" in
	0) ;;
	90)
		exec 8<&-
		outcome='step-lock-busy'
		return 1
		;;
	*) finish 'failed flock' 84 ;;
	esac

	# Step 2: the lock file, without waiting.
	exec 9<"$lock" || finish 'failed open' 84
	flock -x -n -E 90 9
	status=$?
	case "$status" in
	0) ;;
	90)
		exec 9<&-
		read_file "$holder"
		exec 8<&-
		outcome=held
		return 1
		;;
	*) finish 'failed flock' 84 ;;
	esac

	# Step 3: the freeze files. A freeze file that exists applies, also
	# when it cannot be read.
	if [[ $heed == 1 ]]; then
		for file in "$freeze_lock" "$freeze_server"; do
			number=$((number + 1))
			if [[ -n $file ]] && [[ -e ./$file || -L ./$file ]]; then
				exec 9<&-
				read_file "$file"
				exec 8<&-
				outcome="frozen $number"
				return 1
			fi
		done
	fi

	# Step 4: the holder file, written by a child that keeps the step lock
	# and not the lock.
	problem=$(
		exec 9<&-
		write_holder "$operation"$'\n'"$info" 1
	)
	status=$?
	if [[ $status -ne 0 || -n $problem ]]; then
		abandon "$problem"
	fi

	# Step 5: the flush of the directories, which makes durable what an
	# earlier holder renamed into place and did not flush.
	number=0
	while [[ $number -lt $count ]]; do
		file=./${directories[$number]}
		number=$((number + 1))
		if [[ ! -L $file && -d $file ]]; then
			sync -- "$file" 9<&- || abandon 'failed flush'
		fi
	done

	# Step 6: the step lock is released.
	exec 8<&-
	return 0
}

# evicted reports whether the eviction file names the operation. A file
# that cannot be read is ignored.
evicted() {
	local file=./$evict text='' pattern
	if [[ -L $file || ! -f $file || ! -r $file ]]; then
		return 1
	fi
	IFS= read -r -d '' -n 4096 text <"$file" || :
	pattern='"operation"[[:space:]]*:[[:space:]]*"'$operation'"'
	[[ $text =~ $pattern ]]
}

# end_session ends a session that holds the lock, for the reason $1. Under
# the exclusive step lock it writes the holder file empty, or nothing where
# a removal of the project and environment deleted the directory of the
# holder file; without the step lock it writes nothing, and the holder
# file is stale. The lock file
# is closed before the step lock, so that the next session finds the lock
# free.
end_session() {
	local status state=stale
	if exec 8<"$step"; then
		flock -x -w "$end_wait" -E 90 8 9<&-
		status=$?
		if [[ $status -eq 0 ]] && (
			exec 9<&-
			write_holder '' 0
		) >/dev/null; then
			state=clean
		fi
	fi
	exec 9<&- 8<&-
	if [[ $state == clean ]]; then
		finish "ended $1" 0
	fi
	finish "stale $1" 88
}

main() {
	local root lifetime repeat number=0 status line reason
	# The values of the session, which every function reads.
	operation='' info='' step_wait='' end_wait='' heed='' count=''
	lock='' step='' holder='' evict='' freeze_lock='' freeze_server=''
	# A line that cannot be written must not end the session by a signal:
	# the session then ends as at the end of its input.
	trap '' PIPE
	read_value root
	read_value operation
	read_value info
	read_value lifetime
	read_value repeat
	read_value step_wait
	read_value end_wait
	read_value heed
	read_value lock
	read_value step
	read_value holder
	read_value evict
	read_value freeze_lock
	read_value freeze_server
	read_value count
	check_operation "$operation"
	# The further lines of the holder file are complete lines of at most
	# 4096 bytes in all.
	case "$info" in
	'' | *$'\n') ;;
	*) finish malformed 83 ;;
	esac
	if [[ ${#info} -gt 4096 ]]; then
		finish malformed 83
	fi
	check_seconds "$lifetime" 1
	check_seconds "$repeat" 0
	check_seconds "$step_wait" 1
	check_seconds "$end_wait" 1
	case "$heed" in
	0 | 1) ;;
	*) finish malformed 83 ;;
	esac
	# The lock file and the step lock lie in one directory below locks.
	check_path "$lock" malformed 83
	check_path "$step" malformed 83
	case "$lock" in
	locks/*) ;;
	*) finish malformed 83 ;;
	esac
	if [[ $lock == "$step" || ${lock%/*} != "${step%/*}" ]]; then
		finish malformed 83
	fi
	check_state_path "$holder"
	check_state_path "$evict"
	if [[ -n $freeze_lock ]]; then
		check_state_path "$freeze_lock"
	fi
	if [[ -n $freeze_server ]]; then
		check_state_path "$freeze_server"
	fi
	case "$count" in
	[0-9] | 1[0-6]) ;;
	*) finish malformed 83 ;;
	esac
	while [[ $number -lt $count ]]; do
		read_value line
		check_state_path "$line"
		directories[number]=$line
		number=$((number + 1))
	done

	enter_root "$root"
	make_lock_directory "${lock%/*}"
	make_lock_file "$lock" lock
	make_lock_file "$step" step

	# The acquisition is repeated every second while the lock is held and
	# the time for it has not passed. SECONDS counts the whole seconds of
	# the clock, so the time is kept to within one second. A line or the
	# end of the input ends the session, which holds nothing.
	outcome=''
	content=''
	SECONDS=0
	while ! attempt; do
		case "$outcome" in
		held)
			if [[ $SECONDS -ge $repeat ]]; then
				printf 'starshift held %s\n%s' "${#content}" "$content"
				exit 86
			fi
			line=''
			IFS= read -r -t 1 line
			status=$?
			if [[ $status -le 128 ]]; then
				if [[ $status -eq 0 && $line == release ]]; then
					finish 'ended released' 0
				fi
				finish 'ended input' 0
			fi
			;;
		frozen\ *)
			printf 'starshift %s %s\n%s' "$outcome" "${#content}" "$content"
			exit 87
			;;
		*) finish step-lock-busy 81 ;;
		esac
	done
	printf 'starshift acquired\n' || end_session input

	# The session answers every heartbeat. A read that ends after the
	# lifetime has a status above 128; the end of the input has the
	# status 1.
	while :; do
		line=''
		IFS= read -r -t "$lifetime" line
		status=$?
		if [[ $status -gt 128 ]]; then
			reason=expired
			break
		fi
		if [[ $status -ne 0 ]]; then
			reason=input
			break
		fi
		case "$line" in
		release)
			reason=released
			break
			;;
		beat\ *)
			number=${line#beat }
			case "$number" in
			'' | *[!0-9]* | ???????????????????*)
				reason=protocol
				break
				;;
			esac
			if evicted; then
				reason=evicted
				break
			fi
			if ! printf 'starshift alive %s\n' "$number"; then
				reason=input
				break
			fi
			;;
		*)
			reason=protocol
			break
			;;
		esac
	done
	end_session "$reason"
}
` + epilogue
