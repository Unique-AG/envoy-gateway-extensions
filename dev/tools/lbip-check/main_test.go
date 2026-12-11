package main

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		ip      string
		subnet  string
		wantErr string
	}{
		{name: "inside", ip: "172.30.255.200", subnet: "172.30.0.0/16"},
		{name: "outside", ip: "172.31.0.5", subnet: "172.30.0.0/16", wantErr: "outside DOCKER_SUBNET 172.30.0.0/16"},
		{name: "not an address", ip: "172.30.255", subnet: "172.30.0.0/16", wantErr: "not an IP address"},
		{name: "empty address", ip: "", subnet: "172.30.0.0/16", wantErr: "not an IP address"},
		{name: "not a CIDR", ip: "172.30.255.200", subnet: "172.30.0.0", wantErr: "not a CIDR"},
		{name: "names the setting", ip: "10.0.0.1", subnet: "172.30.0.0/16", wantErr: "set LB_IP to an unused address"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := check("LB_IP", tt.ip, tt.subnet)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("check(%q, %q) = %v, want nil", tt.ip, tt.subnet, err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("check(%q, %q) = %v, want an error containing %q", tt.ip, tt.subnet, err, tt.wantErr)
			}
		})
	}
}
