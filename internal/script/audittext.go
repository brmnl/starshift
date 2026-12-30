package script

// The texts of the two scripts of the audit log. They follow the rules of
// the other texts: each is a constant of the build, is written for Bash
// 4.0, the flock of util-linux and the utilities of GNU coreutils 8.24,
// and ends with one result line and the exit status that belongs to it.
// Besides the shell the script that appends starts flock, wc, tail, date,
// mv and sync, and the script that reads starts flock, wc and head.
// Neither starts another program.
//
// The audit log is the one file of the state directory that a script
// changes without the check of every file change. It is appended under
// the audit lock only, which has neither a step lock nor a holder file
// (docs/design/locking.md, sections 1 and 5). The names of the three
// files are part of the texts: no value names a file.
//
// The result lines of the two scripts, besides those of the other
// scripts:
//
//	audit-lock-busy          89   the audit lock was not obtained; nothing was changed
//	audit EARLIER CURRENT     0   only the script that reads: the two sizes, followed by the files

// auditChecks is the common part of the two scripts of the audit log.
const auditChecks = `
# check_wait ends the script unless $1 is a number of seconds from 1 to
# 99, the time to wait for the audit lock.
check_wait() {
	case "$1" in
	[1-9] | [1-9][0-9]) ;;
	*) finish malformed 83 ;;
	esac
}

# check_log_file refuses the file $1 of the audit log unless it is a
# regular file or missing. $2 names the file in the result line.
check_log_file() {
	if [[ -L $1 ]]; then
		finish "refused file $2" 82
	fi
	if [[ -e $1 && ! -f $1 ]]; then
		finish "refused file $2" 82
	fi
}

# size_of sets the variable size to the number of bytes of the file $1.
# The program that counts does not keep the audit lock.
size_of() {
	size=$(wc -c <"$1" 9<&-) || finish 'failed read' 84
	size=${size//[[:space:]]/}
	case "$size" in
	'' | *[!0-9]* | 0?* | ????????????????*) finish 'failed read' 84 ;;
	esac
}
`

// auditAppendText appends one entry to the audit log. Values: state
// directory, seconds to wait for the audit lock, the line.
//
// The line is the entry as one JSON object with the zero time as its
// first member, followed by one line feed. The script writes the time on
// the clock of the server in the place of the zero time, so that an entry
// never carries the time of another machine. The line has at most 4096
// bytes and holds no control character before its line feed.
//
// Under the exclusive audit lock the script makes these steps:
//
//  1. When the audit log is larger than 1048576 bytes, it is renamed over
//     the earlier generation, and the entry starts a new file.
//  2. When the audit log does not end with a line feed, an append was
//     interrupted or the file was changed by hand. The entry is then
//     preceded by a line feed, so that it is a line of its own and what
//     was left is a line that a reader skips.
//  3. The entry is appended with one write of the shell, which holds a
//     line of 4096 bytes in the buffer of its output; the line feed of
//     step 2 is a write of its own before it. Nothing that the file holds
//     is truncated or written again.
//  4. The file and the state directory are flushed with sync and both as
//     operands, as a durable change of another file is.
//
// A script that is killed leaves the audit log as it was, with the entry
// as a whole line, or, where the write itself was cut, with a part of the
// entry that step 2 of the next append turns into a line of its own. The
// kernel frees the audit lock when the script ends.
const auditAppendText = prelude + auditChecks + `
main() {
	local root wait line body status last lead='' stamp
	local lock=./locks/audit.lock log=./audit.jsonl earlier=./audit.jsonl.1
	# The size of a file, which size_of sets.
	size=0
	read_value root
	read_value wait
	read_value line
	exec </dev/null
	check_wait "$wait"
	if [[ ${#line} -gt 4096 ]]; then
		finish malformed 83
	fi
	if [[ ${line:0:31} != '{"time":"0001-01-01T00:00:00Z",' ]]; then
		finish malformed 83
	fi
	body=${line:31}
	case "$body" in
	*'}'$'\n') ;;
	*) finish malformed 83 ;;
	esac
	body=${body%$'\n'}
	case "$body" in
	*[[:cntrl:]]*) finish malformed 83 ;;
	esac

	# The directory of the lock files must exist: "server setup" creates
	# it. The lock file is created when it is first needed and is opened
	# for appending, so that a file which another script created at the
	# same moment is the same file and is not replaced.
	enter_root "$root"
	if [[ -L ./locks || ! -d ./locks ]]; then
		finish 'refused setup' 82
	fi
	if [[ -L $lock ]]; then
		finish 'refused file lock' 82
	fi
	if [[ ! -e $lock ]]; then
		umask 0117
		: >>"$lock" || finish 'failed create' 84
		umask 0077
		sync -- ./locks || finish 'failed flush' 84
	fi
	if [[ -L $lock || ! -f $lock ]]; then
		finish 'refused file lock' 82
	fi

	# flock ends with the status 90 only when another open file holds the
	# lock for the whole wait. Every other failure of flock has another
	# status and never counts as a lock that is held.
	exec 9<"$lock" || finish 'failed open' 84
	flock -x -w "$wait" -E 90 9
	status=$?
	case "$status" in
	0) ;;
	90) finish audit-lock-busy 89 ;;
	*) finish 'failed flock' 84 ;;
	esac

	# Step 1. The program that renames keeps the audit lock until it ends,
	# so that no other append begins while the file changes its name.
	check_log_file "$log" log
	check_log_file "$earlier" earlier
	if [[ -e $log ]]; then
		size_of "$log"
		if [[ $size -gt 1048576 ]]; then
			mv -f -T -- "$log" "$earlier" || finish 'failed rename' 84
			size=0
		fi
	fi

	# Step 2. The letter after the last byte keeps a line feed, which a
	# command substitution would drop at the end.
	if [[ $size -gt 0 ]]; then
		last=$(tail -c 1 <"$log" 9<&- && printf x) || finish 'failed read' 84
		if [[ $last != $'\n'x ]]; then
			lead=$'\n'
		fi
	fi

	# Step 3. A new file gets the mode 0660 whatever the file mode mask of
	# the account is.
	stamp=$(date -u +%Y-%m-%dT%H:%M:%SZ 9<&-) || finish 'failed clock' 84
	case "$stamp" in
	[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]Z) ;;
	*) finish 'failed clock' 84 ;;
	esac
	umask 0117
	if ! printf '%s' "${lead}{\"time\":\"$stamp\",$body"$'\n' >>"$log"; then
		umask 0077
		finish 'failed append' 84
	fi
	umask 0077

	# Step 4.
	sync -- "$log" . 9<&- || finish 'failed flush' 84
	exec 9<&-
	finish 'done' 0
}
` + epilogue

// auditReadText prints the two files of the audit log, the earlier
// generation first. Values: state directory, seconds to wait for the
// audit lock.
//
// The script changes nothing and creates no lock file. It holds the audit
// lock in shared mode only while it opens the two files and reads their
// sizes, so that no entry moves from one file to the other between the
// two, and it has released the lock before it prints: a reader that is
// slow never keeps an operation from its entry. What it prints is the
// content at that moment, because an append never changes a byte that a
// file already holds. Of a file that is larger than 2097152 bytes it
// prints that many bytes.
//
// The result line "audit EARLIER CURRENT" is followed by EARLIER bytes of
// the earlier generation and CURRENT bytes of the audit log. A file that
// is missing has the size 0.
const auditReadText = prelude + auditChecks + `
main() {
	local root wait status first=0 second=0
	local lock=./locks/audit.lock log=./audit.jsonl earlier=./audit.jsonl.1
	# The size of a file, which size_of sets.
	size=0
	read_value root
	read_value wait
	exec </dev/null
	check_wait "$wait"
	enter_root "$root"

	# Without the lock file no entry was ever appended under the lock, and
	# the files are read as they are.
	if [[ ! -L ./locks && -d ./locks && ! -L $lock && -f $lock ]]; then
		exec 9<"$lock" || finish 'failed open' 84
		flock -s -w "$wait" -E 90 9
		status=$?
		case "$status" in
		0) ;;
		90) finish audit-lock-busy 89 ;;
		*) finish 'failed flock' 84 ;;
		esac
	fi
	check_log_file "$earlier" earlier
	check_log_file "$log" log
	if [[ -e $earlier ]]; then
		exec 5<"$earlier" || finish 'failed open' 84
		size_of "$earlier"
		first=$size
	fi
	if [[ -e $log ]]; then
		exec 6<"$log" || finish 'failed open' 84
		size_of "$log"
		second=$size
	fi
	exec 9<&-

	if [[ $first -gt 2097152 ]]; then
		first=2097152
	fi
	if [[ $second -gt 2097152 ]]; then
		second=2097152
	fi
	printf 'starshift audit %s %s\n' "$first" "$second"
	if [[ $first -gt 0 ]]; then
		head -c "$first" <&5 || exit 84
	fi
	if [[ $second -gt 0 ]]; then
		head -c "$second" <&6 || exit 84
	fi
	exit 0
}
` + epilogue
