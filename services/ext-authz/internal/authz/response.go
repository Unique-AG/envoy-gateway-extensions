package authz

import (
	"encoding/json"
	"net/http"
	"slices"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/status"
)

// Headers the service vouches for: every client copy is removed, and the decision sets its own values.
var (
	vouchedHeaders = []string{"x-user-id", "x-company-id", "x-company-name", "x-company-domain", "x-user-roles"}
	// x-service-id is set only by trusted internal callers behind the gateway, never by a client.
	alwaysRemoved = []string{"x-service-id"}
)

// decision is the outcome of a Check: either the request goes on with header and query changes, or the service
// answers it with status and body.
type decision struct {
	allow       bool
	set         map[string]string // upstream request headers to set, replacing every client value
	remove      []string          // upstream request headers to remove
	removeQuery []string          // query parameters to remove

	status typev3.StatusCode // answered requests
	body   []byte

	outcome string // metrics
	reason  string // metrics, refused requests only
}

// Generic bodies: no reason and no part of the credential, so a refusal tells a client nothing to probe with.
var (
	bodyUnauthorized = []byte(`{"message":"Unauthorized"}`)
	bodyForbidden    = []byte(`{"message":"Forbidden"}`)
	bodyUnavailable  = []byte(`{"message":"Service Unavailable"}`)
)

func unauthorized(reason string) decision {
	return decision{status: http.StatusUnauthorized, body: bodyUnauthorized, outcome: outcomeDenied, reason: reason}
}

// forbidden refuses a request whose credential a dependency could not decide; 403 keeps it apart from a credential
// that was refused (401).
func forbidden(reason string) decision {
	return decision{status: http.StatusForbidden, body: bodyForbidden, outcome: outcomeUnavailable, reason: reason}
}

func unavailable(reason string) decision {
	return decision{status: http.StatusServiceUnavailable, body: bodyUnavailable, outcome: outcomeUnavailable, reason: reason}
}

// answer replies directly with a JSON document, as the ticket mint does.
func answer(doc any, outcome string) decision {
	body, err := json.Marshal(doc)
	if err != nil {
		return unavailable(reasonInternal)
	}
	return decision{status: http.StatusOK, body: body, outcome: outcome}
}

// allowWith lets the request through with set as its identity: every other vouched header is removed.
func allowWith(set map[string]string, outcome string) decision {
	d := decision{allow: true, set: set, outcome: outcome}
	for _, h := range slices.Concat(vouchedHeaders, alwaysRemoved) {
		if _, ok := set[h]; !ok {
			d.remove = append(d.remove, h)
		}
	}
	return d
}

// toCheckResponse turns d into Envoy's answer. A set header is never also in the remove list, so the result does not
// depend on the order in which Envoy applies the two.
func (d decision) toCheckResponse() *authv3.CheckResponse {
	if d.allow {
		ok := &authv3.OkHttpResponse{HeadersToRemove: d.remove, QueryParametersToRemove: d.removeQuery}
		for _, name := range sortedKeys(d.set) {
			ok.Headers = append(ok.Headers, &corev3.HeaderValueOption{
				Header:       &corev3.HeaderValue{Key: name, Value: d.set[name]},
				AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
			})
		}
		return &authv3.CheckResponse{
			Status:       &status.Status{Code: int32(code.Code_OK)},
			HttpResponse: &authv3.CheckResponse_OkResponse{OkResponse: ok},
		}
	}
	return &authv3.CheckResponse{
		// Envoy answers the client itself for every status other than OK, with the HTTP status below.
		Status: &status.Status{Code: int32(grpcCode(d.status))},
		HttpResponse: &authv3.CheckResponse_DeniedResponse{DeniedResponse: &authv3.DeniedHttpResponse{
			Status: &typev3.HttpStatus{Code: d.status},
			Headers: []*corev3.HeaderValueOption{
				answerHeader("content-type", "application/json"),
				answerHeader("cache-control", "no-store"),
			},
			Body: string(d.body),
		}},
	}
}

func answerHeader(name, value string) *corev3.HeaderValueOption {
	return &corev3.HeaderValueOption{
		Header:       &corev3.HeaderValue{Key: name, Value: value},
		AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
	}
}

func grpcCode(httpStatus typev3.StatusCode) code.Code {
	switch httpStatus {
	case http.StatusUnauthorized:
		return code.Code_UNAUTHENTICATED
	case http.StatusServiceUnavailable:
		return code.Code_UNAVAILABLE
	default:
		return code.Code_PERMISSION_DENIED
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
