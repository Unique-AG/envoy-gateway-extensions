package sandbox

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestVerdict(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		listed   bool
		failures []string
		findings []string
		skip     string
		outcome  Outcome
		msg      string
	}{
		{"pass", false, nil, nil, "", OutcomePass, ""},
		{"fail", false, []string{"x"}, nil, "", OutcomeFail, "T-05: 1 check(s) failed, first: x"},
		{
			"known finding", true, nil,
			[]string{"API-key route: leak", "later"},
			"", OutcomeSkip,
			"known finding T-05: API-key route: leak",
		},
		{"known finding passes", true, nil, nil, "", OutcomeFail, "T-05 passed: remove T-05 from the known findings"},
		{"finding of an unlisted test", false, nil, []string{"leak"}, "", OutcomeFail, "T-05: 1 check(s) failed, first: leak"},
		{
			"plain failure of a listed test", true,
			[]string{"JWT route: leak"},
			[]string{"API-key route: leak"},
			"", OutcomeFail,
			"T-05: 1 check(s) failed, first: JWT route: leak",
		},
		{"missing input", true, nil, nil, "GATEWAY_METRICS_URL is not set", OutcomeSkip, "GATEWAY_METRICS_URL is not set"},
		{
			"skip after a failure", false,
			[]string{"x"},
			nil, "SUITE_KUBE_CONTEXT is not set", OutcomeFail,
			"T-05: 1 check(s) failed, first: x",
		},
		{
			"skip after a failure of a listed test", true,
			[]string{"x"},
			[]string{"leak"},
			"SUITE_KUBE_CONTEXT is not set", OutcomeFail,
			"T-05: 1 check(s) failed, first: x",
		},
		{
			"skip after an unlisted finding", false, nil,
			[]string{"leak"},
			"SUITE_KUBE_CONTEXT is not set", OutcomeFail,
			"T-05: 1 check(s) failed, first: leak",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			outcome, msg := Verdict("T-05", c.listed, c.failures, c.findings, c.skip)
			if outcome != c.outcome || msg != c.msg {
				t.Fatalf("got %v %q, want %v %q", outcome, msg, c.outcome, c.msg)
			}
		})
	}
}

func TestCheckNeverTurnsAFatalOrPanicIntoAKnownFinding(t *testing.T) {
	t.Parallel()
	cases := map[string]func(r *Recorder){
		"transport error": func(r *Recorder) {
			r.Findingf("API-key route: leak")
			r.Fatalf("GET gateway/echo: connection refused")
		},
		"panic": func(r *Recorder) {
			r.Findingf("API-key route: leak")
			panic("nil echo answer")
		},
		"skip after a recorded failure": func(r *Recorder) {
			r.Errorf("JWT route: leak")
			r.Skipf("SUITE_KUBE_CONTEXT is not set")
		},
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if outcome, msg := Check(t, "T-05", true, body); outcome != OutcomeFail {
				t.Fatalf("got %v %q, want a failure", outcome, msg)
			}
		})
	}
}

func TestFindingfOutsideTheAllowedTestsIsAFailure(t *testing.T) {
	t.Parallel()
	outcome, msg := Check(t, "T-01", true, func(r *Recorder) { r.Findingf("leak") })
	if outcome != OutcomeFail || !strings.Contains(msg, "T-01 may not have a known finding") {
		t.Fatalf("got %v %q", outcome, msg)
	}
}

func TestCheckStopsBodyOnFatalAndSkip(t *testing.T) {
	t.Parallel()
	reached := false
	if outcome, _ := Check(t, "T-25", false, func(r *Recorder) {
		r.Skipf("GATEWAY_METRICS_URL is not set")
		reached = true
	}); outcome != OutcomeSkip || reached {
		t.Fatalf("Skipf: outcome %v, body continued %t", outcome, reached)
	}
	if outcome, _ := Check(t, "T-05", true, func(r *Recorder) {
		r.Fatalf("connection refused")
		reached = true
	}); outcome != OutcomeFail || reached {
		t.Fatalf("Fatalf: outcome %v, body continued %t", outcome, reached)
	}
}

// echoResponse is a backend answer that echoes headers.
func echoResponse(t *testing.T, headers http.Header) Response {
	t.Helper()
	body, err := json.Marshal(Echo{Instance: "sandbox-echo-1", Headers: headers, RemoteAddr: "10.0.1.2:41000"})
	if err != nil {
		t.Fatal(err)
	}
	return Response{Status: http.StatusOK, Body: body}
}

// t05 replays T-05's four route checks against canned backend answers.
func t05(t *testing.T, jwt, apiKey, scoped, frontend Response) (Outcome, string) {
	t.Helper()
	return Check(t, "T-05", true, func(r *Recorder) {
		ExpectSpoofedHeadersDropped(r, "JWT route", jwt, false, IdentityHeaders...)
		ExpectSpoofedHeadersDropped(r, "API-key route", apiKey, true, "x-company-name")
		ExpectSpoofedHeadersDropped(r, "scoped route", scoped, true, IdentityHeaders...)
		ExpectSpoofedHeadersDropped(r, "frontend route", frontend, true, IdentityHeaders...)
	})
}

func TestT05KnownFindingCoversOnlyTheNonJWTRoutes(t *testing.T) {
	t.Parallel()
	clean := echoResponse(t, http.Header{"X-User-Id": {UserID}})
	leaked := echoResponse(t, SpoofHeaders(nil, IdentityHeaders...))

	if outcome, msg := t05(t, clean, leaked, leaked, leaked); outcome != OutcomeSkip ||
		msg != `known finding T-05: API-key route: client copy of x-company-name reached the backend ("spoofed-x-company-name")` {
		t.Errorf("documented gap: got %v %q, want the known-finding skip", outcome, msg)
	}
	if outcome, msg := t05(t, leaked, leaked, leaked, leaked); outcome != OutcomeFail || !strings.Contains(msg, "JWT route: client copy of x-user-id") {
		t.Errorf("JWT route regression: got %v %q, want a failure naming the JWT route", outcome, msg)
	}
	badGateway := Response{Status: http.StatusBadGateway, Body: []byte("An invalid response was received from the upstream server")}
	if outcome, msg := t05(t, clean, badGateway, leaked, leaked); outcome != OutcomeFail || !strings.Contains(msg, "API-key route: want 200") {
		t.Errorf("no backend answer: got %v %q, want a failure", outcome, msg)
	}
	if outcome, msg := t05(t, clean, clean, clean, clean); outcome != OutcomeFail || !strings.Contains(msg, "remove T-05") {
		t.Errorf("gap fixed: got %v %q, want the remove-from-list failure", outcome, msg)
	}
}

func TestT24KnownFindingCoversOnlyTheForwardedFor(t *testing.T) {
	t.Parallel()
	const spoofed = "203.0.113.66"
	t24 := func(xff, realIP string) (Outcome, string) {
		return Check(t, "T-24", true, func(r *Recorder) {
			ExpectClientIPNotSpoofed(r, Echo{Headers: http.Header{"X-Forwarded-For": {xff}, "X-Real-Ip": {realIP}}}, spoofed)
		})
	}
	if outcome, msg := t24(spoofed+", 172.30.0.1", "172.30.0.1"); outcome != OutcomeSkip || !strings.Contains(msg, "known finding T-24: the leftmost X-Forwarded-For") {
		t.Errorf("documented gap: got %v %q, want the known-finding skip", outcome, msg)
	}
	if outcome, msg := t24(spoofed+", 172.30.0.1", spoofed); outcome != OutcomeFail || !strings.Contains(msg, "X-Real-IP at the backend is the spoofed") {
		t.Errorf("X-Real-IP regression: got %v %q, want a failure", outcome, msg)
	}
	if outcome, _ := t24("172.30.0.1", "172.30.0.1"); outcome != OutcomeFail {
		t.Errorf("gap fixed: got %v, want the remove-from-list failure", outcome)
	}
}
