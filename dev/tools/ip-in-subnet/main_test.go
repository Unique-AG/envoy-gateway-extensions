package main

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setting string
		ip      string
		subnet  string
		wantErr string
	}{
		{name: "inside", setting: "LB_IP", ip: "172.30.255.200", subnet: "172.30.0.0/16"},
		{name: "outside", setting: "LB_IP", ip: "172.31.0.5", subnet: "172.30.0.0/16", wantErr: "outside the subnet 172.30.0.0/16"},
		{name: "not an address", setting: "LB_IP", ip: "172.30.255", subnet: "172.30.0.0/16", wantErr: "not an IP address"},
		{name: "empty address", setting: "LB_IP", ip: "", subnet: "172.30.0.0/16", wantErr: "not an IP address"},
		{name: "not a CIDR", setting: "LB_IP", ip: "172.30.255.200", subnet: "172.30.0.0", wantErr: "not a CIDR"},
		{name: "names the setting", setting: "LB_IP_ALT", ip: "10.0.0.1", subnet: "172.30.0.0/16", wantErr: "set LB_IP_ALT to an unused address"},
		{name: "no setting", ip: "172.30.255.200", subnet: "172.30.0.0/16", wantErr: "-setting is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := check(tt.setting, tt.ip, tt.subnet)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("check(%q, %q) = %v, want nil", tt.ip, tt.subnet, err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("check(%q, %q) = %v, want an error containing %q", tt.ip, tt.subnet, err, tt.wantErr)
			}
		})
	}
}
