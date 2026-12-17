// Package ticket tests single-use WebSocket tickets and the subscriptions
// they open (T-07 to T-10, T-45), and the ticket store's topologies (T-48, T-49).
package ticket

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// ticketTTL is the ticket lifetime of the plugin config (ticket_ttl, the plugin default).
const ticketTTL = 20 * time.Second

func allowedOrigin(env *sandbox.Env) string { return "https://" + env.Cfg.Hosts.Web }

// mint asks the gateway for a ticket with the given token.
func mint(env *sandbox.Env, r *sandbox.Recorder, token string) sandbox.TicketResponse {
	r.Helper()
	h := http.Header{"Origin": {allowedOrigin(env)}}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	resp := env.MustDo(r, sandbox.Request{Method: http.MethodPost, Host: env.Cfg.Hosts.Services, Path: sandbox.TicketMintPath, Header: h})
	var tr sandbox.TicketResponse
	if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &tr) != nil || tr.Ticket == "" {
		r.Fatalf("minting a ticket: %d %s", resp.Status, sandbox.Snippet(resp.Body))
	}
	return tr
}

func ticketPath(ticket string) string {
	return sandbox.GraphQLPath + "?ticket=" + url.QueryEscape(ticket)
}

// expectRefused checks that a WebSocket upgrade was refused with 401.
func expectRefused(r *sandbox.Recorder, what string, err error) {
	r.Helper()
	var hs *sandbox.HandshakeError
	switch {
	case err == nil:
		r.Errorf("%s: the upgrade succeeded, want 401", what)
	case !errors.As(err, &hs):
		r.Errorf("%s: want a refused upgrade, got %v", what, err)
	case hs.Status != http.StatusUnauthorized:
		r.Errorf("%s: upgrade answered %d, want 401", what, hs.Status)
	default:
		r.Logf("%s: refused with %d", what, hs.Status)
	}
}

// T-07: minting needs a JWT and answers no-store JSON.
func TestT07TicketMint(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-07", func(r *sandbox.Recorder) {
		resp := env.MustDo(r, sandbox.Request{
			Method: http.MethodPost, Host: env.Cfg.Hosts.Services, Path: sandbox.TicketMintPath,
			Header: http.Header{"Origin": {allowedOrigin(env)}},
		})
		sandbox.ExpectRejected(r, "mint without a JWT", resp, "", http.StatusUnauthorized)

		token := env.ValidToken(r)
		resp = env.MustDo(r, sandbox.Request{
			Method: http.MethodPost, Host: env.Cfg.Hosts.Services, Path: sandbox.TicketMintPath,
			Header: http.Header{"Origin": {allowedOrigin(env)}, "Authorization": {"Bearer " + token}},
		})
		if resp.Status != http.StatusOK {
			r.Fatalf("mint with a JWT: want 200, got %d %s", resp.Status, sandbox.Snippet(resp.Body))
		}
		if cc := resp.Header.Get("Cache-Control"); !strings.Contains(strings.ToLower(cc), "no-store") {
			r.Errorf("Cache-Control %q, want no-store", cc)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			r.Errorf("Content-Type %q, want application/json", ct)
		}
		if _, fromBackend := resp.Echo(); fromBackend {
			r.Errorf("the mint request reached the backend; the gateway must answer it")
		}
		var tr sandbox.TicketResponse
		if err := json.Unmarshal(resp.Body, &tr); err != nil || tr.Ticket == "" || tr.ExpiresIn <= 0 {
			r.Errorf("mint body %s: want {ticket, expires_in > 0}", sandbox.Snippet(resp.Body))
		}
		if strings.Contains(string(resp.Body), token) {
			r.Errorf("mint body contains the JWT")
		}
	})
}

// T-08: a ticket opens exactly one upgrade from an allowed Origin within its
// lifetime, and the backend never sees it.
func TestT08TicketRedeem(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-08", func(r *sandbox.Recorder) {
		host := env.Cfg.Hosts.Services
		origin := http.Header{"Origin": {allowedOrigin(env)}}
		token := env.ValidToken(r)

		tk := mint(env, r, token).Ticket
		sub, err := env.Subscribe(r.Context(), host, ticketPath(tk), origin, 1)
		if err != nil {
			r.Fatalf("first upgrade with a fresh ticket: %v", err)
		}
		sub.Close()
		echo := sub.Ack.Echo()
		if got := echo.Header("x-user-id"); got != sandbox.UserID {
			r.Errorf("ticket upgrade: x-user-id %q, want %q", got, sandbox.UserID)
		}
		if got := echo.Header("x-company-id"); got != sandbox.CompanyID {
			r.Errorf("ticket upgrade: x-company-id %q, want %q", got, sandbox.CompanyID)
		}
		if q, _ := url.ParseQuery(echo.RawQuery); q.Has("ticket") || strings.Contains(echo.RawQuery, tk) {
			r.Errorf("the backend saw the ticket in the upgrade query %q", echo.RawQuery)
		}

		_, err = env.Subscribe(r.Context(), host, ticketPath(tk), origin, 1)
		expectRefused(r, "replayed ticket", err)

		_, err = env.Subscribe(r.Context(), host, ticketPath(mint(env, r, token).Ticket),
			http.Header{"Origin": {"https://evil.example"}}, 1)
		expectRefused(r, "disallowed Origin", err)

		_, err = env.Subscribe(r.Context(), host, ticketPath(mint(env, r, token).Ticket), nil, 1)
		expectRefused(r, "missing Origin", err)

		_, err = env.Subscribe(r.Context(), host, ticketPath("not-a-ticket"), origin, 1)
		expectRefused(r, "unknown ticket", err)

		old := mint(env, r, token).Ticket
		time.Sleep(ticketTTL + time.Second)
		_, err = env.Subscribe(r.Context(), host, ticketPath(old), origin, 1)
		expectRefused(r, "ticket older than its lifetime", err)
	})
}

// T-09: subscription events carry the identity of the user who minted the ticket.
func TestT09GraphQLSubscription(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-09", func(r *sandbox.Recorder) {
		const events = 3
		tr := sandbox.DefaultTokenRequest()
		tr.Sub = sandbox.OtherUserID
		tr.Roles = []string{"viewer"}
		tk := mint(env, r, env.Token(r, tr)).Ticket
		sub, err := env.Subscribe(r.Context(), env.Cfg.Hosts.Services, ticketPath(tk), http.Header{"Origin": {allowedOrigin(env)}}, events)
		if err != nil {
			r.Fatalf("subscription upgrade: %v", err)
		}
		defer sub.Close()
		for i := 1; i <= events; i++ {
			ev, err := sub.Next(10 * time.Second)
			if err != nil {
				r.Fatalf("event %d of %d: %v", i, events, err)
			}
			me := ev.Data.Me
			if me.UserID != sandbox.OtherUserID || me.CompanyID != sandbox.CompanyID {
				r.Errorf("event %d: identity %+v, want user %s company %s", i, me, sandbox.OtherUserID, sandbox.CompanyID)
			}
			if len(me.Roles) != 1 || me.Roles[0] != "viewer" {
				r.Errorf("event %d: roles %v, want [viewer]", i, me.Roles)
			}
		}
		if _, err := sub.Next(10 * time.Second); !errors.Is(err, sandbox.ErrStreamCompleted) {
			r.Errorf("after %d events: want the server's complete message, got %v", events, err)
		}
	})
}

// T-10: an idle WebSocket stays open beyond 15 minutes; only its early close may be a known finding.
// What happens after the token expired is logged, not asserted.
func TestT10WebSocketLifetime(t *testing.T) {
	sandbox.Long(t)
	env := sandbox.Get(t)
	env.Run(t, "T-10", func(r *sandbox.Recorder) {
		const idle = 15*time.Minute + 30*time.Second
		tr := sandbox.DefaultTokenRequest()
		mockIdP := env.Cfg.HasCapability(sandbox.CapabilityMockIdP)
		if mockIdP {
			tr.Exp = time.Now().Add(2 * time.Minute).Unix()
		}
		token := env.Token(r, tr)
		exp, err := sandbox.TokenExpiry(token)
		if err != nil {
			r.Fatalf("token: %v", err)
		}
		conn, err := env.DialWS(r.Context(), env.Cfg.Hosts.Services, sandbox.WSEchoPath, sandbox.Bearer(token))
		if err != nil {
			r.Fatalf("opening the WebSocket: %v", err)
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		if _, _, err := conn.Read(r.Context()); err != nil {
			r.Fatalf("reading the upgrade report: %v", err)
		}
		r.Logf("token expires at %s; staying idle for %s", exp.Format(time.TimeOnly), idle)
		if !mockIdP {
			r.Logf("the token lifetime is the identity provider's: an expiry during the idle phase is not applicable")
		}
		start := time.Now()
		closed := make(chan error, 1)
		go func() {
			_, _, err := conn.Read(r.Context())
			closed <- err
		}()
		select {
		case err := <-closed:
			expiry := "token still valid"
			if time.Now().After(exp) {
				expiry = fmt.Sprintf("token expired %s before", time.Since(exp).Round(time.Second))
			}
			r.Findingf("the idle WebSocket closed after %s (%s): %v", time.Since(start).Round(time.Second), expiry, err)
			return
		case <-time.After(idle):
		}
		const msg = "still-open"
		if err := conn.Write(r.Context(), websocket.MessageText, []byte(msg)); err != nil {
			r.Fatalf("writing after %s idle: %v", idle, err)
		}
		select {
		case err := <-closed:
			if err != nil {
				r.Fatalf("reading the echo after %s idle: %v", idle, err)
			}
		case <-time.After(10 * time.Second):
			r.Fatalf("no echo within 10 s after %s idle", idle)
		}
		if time.Now().After(exp) {
			r.Logf("after token expiry the open socket kept working: no re-authentication of established sockets")
		}
	})
}

// T-45: a Socket.IO client starts with a polling request that carries the ticket and no Upgrade header, and upgrades to
// a WebSocket afterwards. The outcome of each step is logged per gateway. The one outcome that may be a known finding:
// the polling request passes with the ticket still in the URL, or without the minting user's identity, or the same
// ticket then opens the upgrade as well (a ticket is for one WebSocket upgrade, once).
func TestT45SocketIOPollingStart(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-45", func(r *sandbox.Recorder) {
		host := env.Cfg.Hosts.Services
		origin := http.Header{"Origin": {allowedOrigin(env)}}
		tk := mint(env, r, env.ValidToken(r)).Ticket
		const polling = "&EIO=4&transport=polling"

		resp := env.MustDo(r, sandbox.Request{Host: host, Path: ticketPath(tk) + polling, Header: origin.Clone()})
		echo, reached := resp.Echo()
		var pollingOutcome string
		switch {
		case reached:
			pollingOutcome = fmt.Sprintf("reached the backend (%d) as user %q, ticket in the backend's query: %t",
				resp.Status, echo.Header("x-user-id"), strings.Contains(echo.RawQuery, tk))
		case resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden:
			pollingOutcome = fmt.Sprintf("refused with %d at the gateway", resp.Status)
		default:
			r.Errorf("polling start: status %d %s, want a refusal at the gateway or an answer of the backend", resp.Status, sandbox.Snippet(resp.Body))
			return
		}

		sub, err := env.Subscribe(r.Context(), host, ticketPath(tk)+"&EIO=4&transport=websocket", origin, 1)
		var upgrade string
		var hs *sandbox.HandshakeError
		switch {
		case err == nil:
			sub.Close()
			upgrade = "opened"
		case errors.As(err, &hs):
			upgrade = fmt.Sprintf("refused with %d", hs.Status)
		default:
			r.Errorf("upgrade after the polling start: %v", err)
			return
		}
		r.Logf("polling start without Upgrade: %s; the upgrade with the same ticket: %s", pollingOutcome, upgrade)

		if reached {
			if strings.Contains(echo.RawQuery, tk) {
				r.Findingf("the polling start reached the backend with the ticket in the query %q", echo.RawQuery)
			}
			if echo.Header("x-user-id") != sandbox.UserID {
				r.Findingf("the polling start reached the backend as user %q, want the ticket's user %s", echo.Header("x-user-id"), sandbox.UserID)
			}
			if upgrade == "opened" {
				r.Findingf("the ticket passed the polling start and opened the upgrade as well: it worked twice")
			}
		}
	})
}
