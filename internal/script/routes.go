package script

import (
	"context"
	"fmt"
	"strings"
)

// maxRoutes is the largest number of interfaces with an IPv6 default
// route from a router advertisement that the script of the routes
// reports.
const maxRoutes = 16

// routesText prints what decides whether IPv6 forwarding endangers the
// IPv6 default route of the server (docs/spec/11-networking.md, NET-036):
// the interfaces whose IPv6 default route the kernel installed from a
// router advertisement, with the settings accept_ra and forwarding of
// each, whether the server has an IPv4 default route, and the address
// family over which the connection of the session reached the server. It
// takes no value, reads no file of the state directory, changes nothing,
// takes no lock and starts no program besides the shell: it reads the
// files of the kernel with the builtin read.
//
// The kernel marks a route that it installed from a router advertisement
// with the flag 0x00040000, and a route that is in use with 0x1. A route
// that a program of the server set has the first flag not, also when the
// program took it from an advertisement (F-2953). The OpenSSH server states
// the connection in the variable SSH_CONNECTION, whose third word is the
// address of the server.
//
// The result lines, besides those of the other scripts:
//
//	routes IPV4 FAMILY [INTERFACE ACCEPT_RA FORWARDING]...   0
//	                       IPV4 is yes or no: whether there is an IPv4 default route.
//	                       FAMILY is ipv4, ipv6 or unknown: that of the connection.
//	                       Three words follow for each interface, at most 16 of them;
//	                       a value that cannot be read is a dash, and so is a name with
//	                       a character other than letters, digits and . _ @ -
//	failed routes         84   the kernel has IPv6, and /proc/net/ipv6_route cannot be read
const routesText = prelude + `
# setting prints the number that the file $1 of the kernel holds, or a dash.
setting() {
	local value=''
	if [[ -r $1 ]]; then
		read -r value <"$1"
	fi
	case "$value" in
	'' | *[!0-9]* | ?????*) value='-' ;;
	esac
	printf '%s' "$value"
}

main() {
	local destination length source bits gateway metric used count flags device rest
	local address ipv4=no family=unknown found='' seen=' ' number=0
	exec </dev/null
	# A kernel without IPv6 has no such file.
	if [[ -e /proc/sys/net/ipv6 && ! -r /proc/net/ipv6_route ]]; then
		finish 'failed routes' 84
	fi
	if [[ -r /proc/net/ipv6_route ]]; then
		while read -r destination length source bits gateway metric used count flags device rest; do
			case "$flags" in
			'' | *[!0-9a-f]* | ?????????*) continue ;;
			esac
			if [[ $length != 00 ]] || (((16#$flags & 0x40001) != 0x40001)); then
				continue
			fi
			if [[ $seen == *" $device "* ]] || ((number >= 16)); then
				continue
			fi
			seen+="$device "
			number=$((number + 1))
			rest=$(setting "/proc/sys/net/ipv6/conf/$device/accept_ra")
			rest+=" $(setting "/proc/sys/net/ipv6/conf/$device/forwarding")"
			case "$device" in
			'' | *[!A-Za-z0-9._@-]*) device='-' ;;
			esac
			found+=" $device $rest"
		done </proc/net/ipv6_route
	fi
	if [[ -r /proc/net/route ]]; then
		while read -r device destination gateway flags used count metric length rest; do
			case "$flags" in
			'' | *[!0-9A-F]* | ?????????*) continue ;;
			esac
			# 0x1 is a route in use, and 0x200 one that rejects.
			if [[ $destination == 00000000 && $length == 00000000 ]] && (((16#$flags & 0x201) == 0x1)); then
				ipv4=yes
			fi
		done </proc/net/route
	fi
	address=${SSH_CONNECTION:-}
	address=${address#* }
	address=${address#* }
	address=${address%% *}
	case "$address" in
	*.*) family=ipv4 ;;
	*:*) family=ipv6 ;;
	esac
	finish "routes $ipv4 $family$found" 0
}
` + epilogue

// StageRoutes means that the server did not state its routes. Nothing was
// changed.
const StageRoutes = "routes"

// ServerRoutes returns the script that prints the IPv6 default routes of
// a server that come from router advertisements.
func ServerRoutes() Script { return Script{name: "server-routes", text: routesText} }

// The address families of the connection to a server.
const (
	FamilyIPv4    = "ipv4"
	FamilyIPv6    = "ipv6"
	FamilyUnknown = "unknown"
)

// Routes is what a server states about its default routes.
type Routes struct {
	// IPv4 states that the server has an IPv4 default route.
	IPv4 bool
	// Family is the address family over which the connection of the
	// session reached the server: FamilyIPv4, FamilyIPv6, or
	// FamilyUnknown where the server does not state it.
	Family string
	// Advertised holds the interfaces with an IPv6 default route that the
	// kernel installed from a router advertisement.
	Advertised []AdvertisedRoute
}

// AdvertisedRoute is an interface with an IPv6 default route from a
// router advertisement.
type AdvertisedRoute struct {
	// Interface is the name of the interface, or a dash for a name that
	// is not stated.
	Interface string
	// AcceptRA and Forwarding are the values of the settings accept_ra
	// and forwarding of the interface, each a dash where it could not be
	// read.
	AcceptRA   string
	Forwarding string
}

// ReadRoutes returns what the server of the runner states about its
// default routes (docs/spec/11-networking.md, NET-036). Nothing on the
// server changes.
//
// A *FailedError means that the script failed, with the stage StageRoutes
// when the server did not state its routes, or that its answer was not
// understood. Every other error means that the script did not run to its
// end.
func ReadRoutes(ctx context.Context, runner Runner) (Routes, error) {
	s := ServerRoutes()
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, nil)
	if err != nil {
		return Routes{}, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	failed := &FailedError{Script: s.name, Stage: StageShell, Status: out.Status, Stderr: string(out.Stderr)}
	words, rest, ok := resultLine(out.Stdout)
	switch {
	case !ok || len(rest) != 0:
	case out.Status == statusDone && len(words) >= 3 && len(words) <= 3+3*maxRoutes && len(words)%3 == 0 && words[0] == "routes":
		routes := Routes{IPv4: words[1] == "yes", Family: words[2]}
		if words[1] != "yes" && words[1] != "no" ||
			words[2] != FamilyIPv4 && words[2] != FamilyIPv6 && words[2] != FamilyUnknown {
			return Routes{}, failed
		}
		for at := 3; at < len(words); at += 3 {
			if !settingWord(words[at+1]) || !settingWord(words[at+2]) {
				return Routes{}, failed
			}
			routes.Advertised = append(routes.Advertised, AdvertisedRoute{Interface: words[at], AcceptRA: words[at+1], Forwarding: words[at+2]})
		}
		return routes, nil
	case out.Status == statusFailed && len(words) == 2 && words[0] == "failed" && words[1] == StageRoutes:
		failed.Stage = StageRoutes
	}
	return Routes{}, failed
}

// settingWord reports whether a word is the value of a setting of the
// kernel as the script of the routes prints it.
func settingWord(word string) bool {
	return word == "-" || word != "" && len(word) <= 4 && strings.Trim(word, "0123456789") == ""
}
