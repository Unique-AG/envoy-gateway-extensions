package sandbox

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestLoadConfigReadsTheCoexistencePair(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		values  map[string]string
		want    Coexistence
		wantErr []string
	}{
		{
			name: "both addresses and the command",
			values: map[string]string{
				"GATEWAY_PRIMARY_ADDR":   "127.0.0.1:19444",
				"GATEWAY_SECONDARY_ADDR": "127.0.0.1:19445",
				"GATEWAY_SHIFT_COMMAND":  " /repo/.tools/forwarder-shift -dir /repo/up  -primary 10.0.0.1 ",
			},
			want: Coexistence{
				PrimaryAddr: "127.0.0.1:19444", SecondaryAddr: "127.0.0.1:19445",
				ShiftCommand: []string{"/repo/.tools/forwarder-shift", "-dir", "/repo/up", "-primary", "10.0.0.1"},
			},
		},
		{name: "one gateway", values: map[string]string{}},
		{
			name:    "addresses without a port",
			values:  map[string]string{"GATEWAY_PRIMARY_ADDR": "127.0.0.1", "GATEWAY_SECONDARY_ADDR": "lb"},
			wantErr: []string{"GATEWAY_PRIMARY_ADDR", "GATEWAY_SECONDARY_ADDR"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.values["GATEWAY_DOMAIN"] = "example.test"
			cfg, err := LoadConfig(env(c.values))
			if len(c.wantErr) > 0 {
				if err == nil {
					t.Fatal("want an error")
				}
				for _, want := range c.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error does not name %s: %v", want, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := cfg.Coexistence
			if got.PrimaryAddr != c.want.PrimaryAddr || got.SecondaryAddr != c.want.SecondaryAddr ||
				!slices.Equal(got.ShiftCommand, c.want.ShiftCommand) {
				t.Errorf("coexistence %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestDirectDialsTheGivenAddressWithTheSameTrust(t *testing.T) {
	t.Parallel()
	base := &Env{Cfg: Config{Domain: "example.test", Port: 443}}
	direct := base.Direct("127.0.0.1:19445")
	if direct.Path.Kind != PathAddr || direct.Path.Addr != "127.0.0.1:19445" {
		t.Errorf("dial path %s, want addr 127.0.0.1:19445", direct.Path)
	}
	if direct.Cfg.Domain != base.Cfg.Domain || direct.Roots != base.Roots || direct.Client() == nil {
		t.Errorf("direct environment lost the configuration, the CA or its client")
	}
}

func TestShiftRunsTheCommandWithTheWeights(t *testing.T) {
	t.Parallel()
	echo, err := exec.LookPath("echo")
	if err != nil {
		t.Skipf("needs an echo binary on PATH: %v", err)
	}
	fail, err := exec.LookPath("false")
	if err != nil {
		t.Skipf("needs a false binary on PATH: %v", err)
	}
	cases := []struct {
		name    string
		command []string
		want    string
		wantErr error
	}{
		{name: "weights appended", command: []string{echo, "moved"}, want: "moved 50/50"},
		{name: "no command", wantErr: ErrNoShiftCommand},
		{name: "failing command", command: []string{fail}, wantErr: &exec.ExitError{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := &Env{Cfg: Config{Coexistence: Coexistence{ShiftCommand: c.command}}}
			got, err := e.Shift(context.Background(), 50, 50)
			var exitErr *exec.ExitError
			switch {
			case c.wantErr == nil && err != nil:
				t.Fatalf("shift: %v", err)
			case errors.Is(c.wantErr, ErrNoShiftCommand) && !errors.Is(err, ErrNoShiftCommand):
				t.Fatalf("want ErrNoShiftCommand, got %v", err)
			case c.wantErr != nil && !errors.Is(c.wantErr, ErrNoShiftCommand) && !errors.As(err, &exitErr):
				t.Fatalf("want the command's exit error, got %v", err)
			}
			if got != c.want {
				t.Errorf("report %q, want %q", got, c.want)
			}
			if err != nil && c.command != nil && !strings.Contains(err.Error(), "50/50") {
				t.Errorf("error does not name the weights: %v", err)
			}
		})
	}
}
