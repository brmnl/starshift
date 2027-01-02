package script

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// maxAddresses is the largest number of addresses of one server that the
// script of the addresses reports.
const maxAddresses = 1024

// addressesText prints the addresses that are assigned to the interfaces
// of the server, as the kernel lists them for the network namespace of the
// account: the IPv4 addresses as the local entries of /proc/net/fib_trie,
// and the IPv6 addresses from /proc/net/if_inet6 (F-2950). It takes no
// value, reads no file of the state directory, changes nothing, takes no
// lock and starts no program besides the shell: it reads the two files
// with the builtin read. A server without IPv6 has no second file.
//
// The result lines, besides those of the other scripts:
//
//	addresses ADDRESS...    0   each ADDRESS is an IPv4 address in its usual form, or the 32
//	                            hexadecimal digits of an IPv6 address; at most 1024 in all. An
//	                            IPv4 address can stand there twice
//	failed addresses       84   /proc/net/fib_trie cannot be read
const addressesText = prelude + `
main() {
	local mark value scope kind rest count found
	exec </dev/null
	[[ -r /proc/net/fib_trie ]] || finish 'failed addresses' 84
	count=0
	found=
	value=
	# An entry is the line "|-- ADDRESS", followed by one line for each
	# route of it: its length, its scope and its type.
	while read -r mark scope kind rest; do
		if [[ $mark == '|--' ]]; then
			value=$scope
		elif [[ $mark == /32 && $scope == host && $kind == LOCAL ]] && ((count < 1024)); then
			found+=" $value"
			count=$((count + 1))
		fi
	done </proc/net/fib_trie
	if [[ -r /proc/net/if_inet6 ]]; then
		while read -r value rest; do
			if ((count < 1024)); then
				found+=" $value"
				count=$((count + 1))
			fi
		done </proc/net/if_inet6
	fi
	finish "addresses$found" 0
}
` + epilogue

// StageAddresses means that the server did not state the addresses of its
// interfaces. Nothing was changed.
const StageAddresses = "addresses"

// ServerAddresses returns the script that prints the addresses of the
// interfaces of a server.
func ServerAddresses() Script { return Script{name: "server-addresses", text: addressesText} }

// ReadAddresses returns the addresses that are assigned to the interfaces
// of the server of the runner, each once and in ascending order, those of
// the loopback interface and of the networks of Docker Engine among them
// (docs/spec/07-tls-and-request-handling.md, TLS-006). Nothing on the
// server changes.
//
// A *FailedError means that the script failed, with the stage
// StageAddresses when the server did not state its addresses, or that its
// answer was not understood. Every other error means that the script did
// not run to its end.
func ReadAddresses(ctx context.Context, runner Runner) ([]netip.Addr, error) {
	s := ServerAddresses()
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, nil)
	if err != nil {
		return nil, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	switch {
	case !ok || len(rest) != 0:
		return nil, failed
	case out.Status == statusDone && len(words) >= 1 && len(words) <= maxAddresses+1 && words[0] == "addresses":
		addresses := make([]netip.Addr, 0, len(words)-1)
		for _, word := range words[1:] {
			address, ok := interfaceAddress(word)
			if !ok {
				return nil, failed
			}
			addresses = append(addresses, address)
		}
		slices.SortFunc(addresses, netip.Addr.Compare)
		return slices.Compact(addresses), nil
	case out.Status == statusFailed && len(words) == 2 && words[0] == "failed" && words[1] == StageAddresses:
		failed.Stage = StageAddresses
	}
	return nil, failed
}

// interfaceAddress reads an address as the script prints it: an IPv4
// address in its usual form, or an IPv6 address as 32 hexadecimal digits
// in the order of the network (F-2950).
func interfaceAddress(word string) (netip.Addr, bool) {
	if strings.Contains(word, ".") {
		address, err := netip.ParseAddr(word)
		return address, err == nil && address.Is4()
	}
	raw, err := hex.DecodeString(word)
	if err != nil || len(raw) != 16 {
		return netip.Addr{}, false
	}
	return netip.AddrFromSlice(raw)
}
