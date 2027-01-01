package script

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// No fixed script changes a firewall rule, the configuration of a
// firewall front end, a kernel setting of the network or the
// configuration of the Docker daemon: every text of the package that a
// shell reads is free of the programs and files that would
// (docs/spec/11-networking.md, NET-033). The check reads the string
// literals of the files of the package that are no tests; the setup
// script that server setup prints is made of them as well.
//
// Spec: NET-033
func TestScripts_ChangeNoFirewallAndNoNetworkSetting(t *testing.T) {
	forbidden := regexp.MustCompile(`(?m)(^|[\s;|&(])(iptables|ip6tables|iptables-restore|ip6tables-restore|nft|ufw|firewall-cmd|ebtables)(\s|$)|sysctl\s+(-w|--write)|\bsysctl\s+[a-z0-9_.]+=|/etc/docker/daemon\.json|/etc/sysctl\.(conf|d)`)
	// The pattern finds what it is meant to find.
	for _, sample := range []string{"iptables -A INPUT -j DROP", "x; nft add rule inet filter", "sysctl -w net.ipv4.ip_forward=1", "sysctl net.ipv6.conf.all.accept_ra=2", "tee /etc/docker/daemon.json", "ufw allow 80"} {
		if !forbidden.MatchString(sample) {
			t.Errorf("pattern: got no match in %q, want one", sample)
		}
	}
	for _, sample := range []string{"sysctl -n net.ipv6.conf.all.forwarding", "ls /etc/docker", "nftables=$(cat file)"} {
		if forbidden.MatchString(sample) {
			t.Errorf("pattern: got a match in %q, want none", sample)
		}
	}
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		content, err := os.ReadFile(name) //nolint:gosec // The file is a source file of the package.
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, content, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			literal, ok := n.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(literal.Value)
			if err != nil {
				return true
			}
			checked++
			// Comment lines of a script state what it does not do.
			for _, line := range strings.Split(text, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "#") {
					continue
				}
				if found := forbidden.FindString(line); found != "" {
					t.Errorf("%s: got %q in a text of a fixed script, want no change of a firewall, of a kernel setting of the network or of the configuration of the Docker daemon", fset.Position(literal.Pos()), strings.TrimSpace(found))
				}
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("texts of the package: got none, want the fixed scripts")
	}
}
