package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

// ErrNoShiftCommand is the failure of Shift when the environment cannot move traffic between the gateways.
var ErrNoShiftCommand = errors.New("GATEWAY_SHIFT_COMMAND is not set: make test/e2e sets it for a combined gateway " +
	"module with FORWARDER=on, where the forwarder spreads new connections over the two gateways")

// Direct returns an environment with this one's configuration and CA that dials addr for every host: one gateway of
// two that serve the same routes. Tokens come from the shared environment, which reaches the identity provider.
func (e *Env) Direct(addr string) *Env {
	path := DialPath{Kind: PathAddr, Addr: addr, Reason: "one gateway of a coexisting pair"}
	return &Env{Cfg: e.Cfg, Path: path, Roots: e.Roots, client: NewHTTPClient(path, e.Roots, true)}
}

// Shift moves the new connections of the default dial path, primary percent to the primary gateway and secondary to
// the secondary, by running GATEWAY_SHIFT_COMMAND with <primary>/<secondary>; open connections stay where they are.
// It returns what the command reported.
func (e *Env) Shift(ctx context.Context, primary, secondary int) (string, error) {
	command := e.Cfg.Coexistence.ShiftCommand
	if len(command) == 0 {
		return "", ErrNoShiftCommand
	}
	args := append(slices.Clone(command[1:]), fmt.Sprintf("%d/%d", primary, secondary))
	//nolint:gosec // G204: the command comes from the suite's own environment, set by make test/e2e.
	out, err := exec.CommandContext(ctx, command[0], args...).CombinedOutput()
	report := strings.TrimSpace(string(out))
	if err != nil {
		return report, fmt.Errorf("shift to %d/%d: %w: %s", primary, secondary, err, report)
	}
	return report, nil
}
