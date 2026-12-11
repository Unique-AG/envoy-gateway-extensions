// Package coexistence tests two gateways that serve the same routes side by side, and the shift of new connections
// from one to the other and back (T-39, T-40). It runs on its own: T-40 moves the traffic of every other test.
package coexistence

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// pair returns the two gateways, each dialled on its own address, or skips without the capability.
func pair(r *sandbox.Recorder, env *sandbox.Env) (primary, secondary *sandbox.Env) {
	r.Helper()
	if !env.Cfg.HasCapability(sandbox.CapabilityCoexistence) {
		r.Skipf("needs E2E_CAPABILITIES %s: two gateways that serve the same routes", sandbox.CapabilityCoexistence)
	}
	c := env.Cfg.Coexistence
	if c.PrimaryAddr == "" || c.SecondaryAddr == "" {
		r.Fatalf("E2E_CAPABILITIES %s needs GATEWAY_PRIMARY_ADDR and GATEWAY_SECONDARY_ADDR, got %q and %q",
			sandbox.CapabilityCoexistence, c.PrimaryAddr, c.SecondaryAddr)
	}
	return env.Direct(c.PrimaryAddr), env.Direct(c.SecondaryAddr)
}

func origin(env *sandbox.Env) http.Header {
	return http.Header{"Origin": {"https://" + env.Cfg.Hosts.Web}}
}

func ticketPath(ticket string) string {
	return sandbox.GraphQLPath + "?ticket=" + url.QueryEscape(ticket)
}

// mint asks gw for a WebSocket ticket with token.
func mint(r *sandbox.Recorder, gw *sandbox.Env, token string) string {
	r.Helper()
	h := origin(gw)
	h.Set("Authorization", "Bearer "+token)
	resp := gw.MustDo(r, sandbox.Request{Method: http.MethodPost, Host: gw.Cfg.Hosts.Services, Path: sandbox.TicketMintPath, Header: h})
	var tr sandbox.TicketResponse
	if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &tr) != nil || tr.Ticket == "" {
		r.Fatalf("minting a ticket on %s: %d %s", gw.Path, resp.Status, sandbox.Snippet(resp.Body))
	}
	return tr.Ticket
}

// identity is what the backend received of the identity headers, by header.
func identity(e sandbox.Echo) map[string][]string {
	out := map[string][]string{}
	for _, name := range sandbox.IdentityHeaders {
		out[name] = e.Values(name)
	}
	return out
}

// T-39: both gateways hand the backend the same identity for the same credential, and a ticket minted on either
// gateway opens a WebSocket on the other, so a client that moves between them mid-flow keeps working.
//
//nolint:paralleltest // The black-box suite shares the gateways and runs serially.
func TestT39SameIdentityOnBothGateways(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-39", func(r *sandbox.Recorder) {
		primary, secondary := pair(r, env)
		host := env.Cfg.Hosts.Services
		token := env.ValidToken(r)
		// set is a header the gateway sets from the credential; on the API-key route x-user-id is an input.
		routes := []struct {
			name   string
			path   string
			header http.Header
			set    string
		}{
			{"JWT route", sandbox.EchoPath, sandbox.Bearer(token), "x-user-id"},
			{"API-key route", sandbox.VersionedEchoPath, sandbox.APIKeyHeader(sandbox.APIKeyValid), "x-user-roles"},
		}
		for _, route := range routes {
			req := sandbox.Request{Host: host, Path: route.path, Header: route.header}
			want := identity(primary.MustEcho(r, req))
			got := identity(secondary.MustEcho(r, req))
			if len(want[route.set]) == 0 {
				r.Errorf("%s: the primary sent the backend no %s", route.name, route.set)
			}
			for _, name := range sandbox.IdentityHeaders {
				if !slices.Equal(want[name], got[name]) {
					r.Errorf("%s: %s is %q on the primary and %q on the secondary", route.name, name, want[name], got[name])
				}
			}
			r.Logf("%s: identity headers %v on both gateways", route.name, want)
		}

		for _, c := range []struct {
			name             string
			minter, redeemer *sandbox.Env
		}{
			{"minted on the primary, redeemed on the secondary", primary, secondary},
			{"minted on the secondary, redeemed on the primary", secondary, primary},
		} {
			sub, err := c.redeemer.Subscribe(r.Context(), host, ticketPath(mint(r, c.minter, token)), origin(env), 1)
			if err != nil {
				r.Errorf("ticket %s: %v", c.name, err)
				continue
			}
			ev, err := sub.Next(15 * time.Second)
			sub.Close()
			if got := sub.Ack.Echo().Header("x-user-id"); got != sandbox.UserID {
				r.Errorf("ticket %s: upgrade x-user-id %q, want %q", c.name, got, sandbox.UserID)
			}
			if err != nil || ev.Data.Me.UserID != sandbox.UserID {
				r.Errorf("ticket %s: subscription event %+v (%v), want user %s", c.name, ev.Data.Me, err, sandbox.UserID)
			}
		}
	})
}
