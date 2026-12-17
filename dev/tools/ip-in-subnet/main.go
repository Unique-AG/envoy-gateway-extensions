// Command ip-in-subnet fails when an address does not lie inside a subnet, with a message that names the setting the
// address comes from. Usage: go run ./ip-in-subnet -setting <name> -ip <address> -subnet <CIDR>
package main

import (
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
)

// check returns an error that names setting when ip, the value of setting, is not an address inside subnet.
func check(setting, ip, subnet string) error {
	if setting == "" {
		return errors.New("-setting is required: the name of the address in the message")
	}
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil {
		return fmt.Errorf("subnet %q is not a CIDR such as 172.30.0.0/16: %w", subnet, err)
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return fmt.Errorf("%s %q is not an IP address: %w", setting, ip, err)
	}
	if !prefix.Contains(addr) {
		return fmt.Errorf("%s %s lies outside the subnet %s: set %s to an unused address inside it or change the subnet",
			setting, ip, subnet, setting)
	}
	return nil
}

func main() {
	setting := flag.String("setting", "", "the name of the setting the address comes from, for the message (required)")
	ip := flag.String("ip", "", "the address")
	subnet := flag.String("subnet", "", "the subnet the address must lie in, as a CIDR")
	flag.Parse()
	if err := check(*setting, *ip, *subnet); err != nil {
		fmt.Fprintln(os.Stderr, "ip-in-subnet:", err)
		os.Exit(1)
	}
}
