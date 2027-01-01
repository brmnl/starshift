package script

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strconv"
)

// maxListeners is the largest number of listeners on one port that the
// script of the listeners reports. A port with more is reported with
// that many, which is enough for every decision on it.
const maxListeners = 16

// listenersText prints the local addresses of the TCP sockets of the
// server that listen on a port, as the kernel lists them in
// /proc/net/tcp and /proc/net/tcp6 for the network namespace of the
// account (F-1110). Value: the port, a decimal number from 1024 to 65535.
// It reads no file of the state directory, changes nothing, takes no lock
// and starts no program besides the shell: it reads the two files with
// the builtin read.
//
// The result lines, besides those of the other scripts:
//
//	listeners N ADDRESS...   0   N sockets listen on the port, at most 16; each ADDRESS is
//	                             the hexadecimal local address of the kernel list, 8 digits
//	                             for IPv4 and 32 for IPv6
//	failed listeners        84   /proc/net/tcp cannot be read
const listenersText = prelude + `
main() {
	local port wanted file slot address remote state rest count found
	read_value port
	exec </dev/null
	case "$port" in
	'' | *[!0-9]* | 0?* | ??????*) finish malformed 83 ;;
	esac
	if ((port < 1024 || port > 65535)); then
		finish malformed 83
	fi
	printf -v wanted '%04X' "$port"
	[[ -r /proc/net/tcp ]] || finish 'failed listeners' 84
	count=0
	found=
	for file in /proc/net/tcp /proc/net/tcp6; do
		[[ -r $file ]] || continue
		while read -r slot address remote state rest; do
			# The state 0A is LISTEN.
			if [[ $state == 0A && ${address##*:} == "$wanted" ]] && ((count < 16)); then
				found+=" ${address%:*}"
				count=$((count + 1))
			fi
		done <"$file"
	done
	finish "listeners $count$found" 0
}
` + epilogue

// StageListeners means that the list of the sockets of the server could
// not be read. Nothing was changed.
const StageListeners = "listeners"

// ServerListeners returns the script that prints the local addresses of
// the sockets of a server that listen on a port.
func ServerListeners() Script { return Script{name: "server-listeners", text: listenersText} }

// ReadListeners returns the local addresses of the TCP sockets of the
// server of the runner that listen on port, at most 16 of them
// (docs/spec/03-build-and-images.md, IMG-034, IMG-036). Nothing on the
// server changes.
//
// A *FailedError means that the script failed, with the stage
// StageListeners when the server did not state its sockets, or that its
// answer was not understood. Every other error means that the script did
// not run to its end.
func ReadListeners(ctx context.Context, runner Runner, port int) ([]netip.Addr, error) {
	s := ServerListeners()
	if port < 1024 || port > 65535 {
		return nil, &ValueError{Name: "port"}
	}
	values, err := frame(strconv.Itoa(port))
	if err != nil {
		return nil, &ValueError{Name: "port"}
	}
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, values)
	if err != nil {
		return nil, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	switch {
	case !ok || len(rest) != 0:
		return nil, failed
	case out.Status == statusDone && len(words) >= 2 && words[0] == "listeners":
		count, plain := numberOf(words[1])
		if !plain || count > maxListeners || count != len(words)-2 {
			return nil, failed
		}
		addresses := make([]netip.Addr, 0, count)
		for _, word := range words[2:] {
			address, ok := kernelAddress(word)
			if !ok {
				return nil, failed
			}
			addresses = append(addresses, address)
		}
		return addresses, nil
	case out.Status == statusMalformed && len(words) == 1 && words[0] == "malformed":
		failed.Stage = StageValues
	case out.Status == statusFailed && len(words) == 2 && words[0] == "failed" && words[1] == StageListeners:
		failed.Stage = StageListeners
	}
	return nil, failed
}

// kernelAddress reads an address of the kernel lists of sockets: the
// hexadecimal form of the address as the kernel holds it in memory, in
// words of 32 bits in the byte order of the machine, which is little
// endian on the platforms of docs/spec/17-distribution-and-compatibility.md
// (F-1110). 127.0.0.1 is 0100007F.
func kernelAddress(word string) (netip.Addr, bool) {
	if len(word) != 8 && len(word) != 32 {
		return netip.Addr{}, false
	}
	raw, err := hex.DecodeString(word)
	if err != nil {
		return netip.Addr{}, false
	}
	for i := 0; i < len(raw); i += 4 {
		raw[i], raw[i+1], raw[i+2], raw[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
	}
	address, ok := netip.AddrFromSlice(raw)
	return address, ok
}
