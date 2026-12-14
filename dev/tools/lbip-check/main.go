// Command lbip-check fails when the announced gateway address (LB_IP) does not lie inside the sandbox Docker network
// (DOCKER_SUBNET): the address is never reachable then, and the failure would only show late, at the forwarder or the
// readiness check. Usage: go run ./lbip-check -ip <LB_IP> -subnet <DOCKER_SUBNET>
package main

import (
	"flag"
	"fmt"
	"net/netip"
	"os"
)

// check returns an error that names the settings to change when ip is not an address inside subnet.
func check(ip, subnet string) error {
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil {
		return fmt.Errorf("DOCKER_SUBNET %q is not a CIDR such as 172.30.0.0/16: %w", subnet, err)
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return fmt.Errorf("LB_IP %q is not an IP address: %w", ip, err)
	}
	if !prefix.Contains(addr) {
		return fmt.Errorf("LB_IP %s lies outside DOCKER_SUBNET %s: set LB_IP to an unused address inside the subnet "+
			"(and outside the node addresses) or change DOCKER_SUBNET", ip, subnet)
	}
	return nil
}

func main() {
	ip := flag.String("ip", "", "the announced gateway address (LB_IP)")
	subnet := flag.String("subnet", "", "the sandbox Docker network (DOCKER_SUBNET)")
	flag.Parse()
	if err := check(*ip, *subnet); err != nil {
		fmt.Fprintln(os.Stderr, "lbip-check:", err)
		os.Exit(1)
	}
}
