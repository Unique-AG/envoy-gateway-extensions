// Command lbip-check fails when an announced gateway address (LB_IP, LB_IP_ALT) does not lie inside the sandbox Docker
// network (DOCKER_SUBNET): the address is never reachable then, and the failure would only show late, at the forwarder
// or the readiness check. Usage: go run ./lbip-check [-setting <name>] -ip <address> -subnet <DOCKER_SUBNET>
package main

import (
	"flag"
	"fmt"
	"net/netip"
	"os"
)

// check returns an error that names the settings to change when ip, the value of setting, is not an address inside
// subnet.
func check(setting, ip, subnet string) error {
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil {
		return fmt.Errorf("DOCKER_SUBNET %q is not a CIDR such as 172.30.0.0/16: %w", subnet, err)
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return fmt.Errorf("%s %q is not an IP address: %w", setting, ip, err)
	}
	if !prefix.Contains(addr) {
		return fmt.Errorf("%s %s lies outside DOCKER_SUBNET %s: set %s to an unused address inside the subnet "+
			"(and outside the node addresses) or change DOCKER_SUBNET", setting, ip, subnet, setting)
	}
	return nil
}

func main() {
	setting := flag.String("setting", "LB_IP", "the setting the address comes from, for the message")
	ip := flag.String("ip", "", "the announced gateway address")
	subnet := flag.String("subnet", "", "the sandbox Docker network (DOCKER_SUBNET)")
	flag.Parse()
	if err := check(*setting, *ip, *subnet); err != nil {
		fmt.Fprintln(os.Stderr, "lbip-check:", err)
		os.Exit(1)
	}
}
