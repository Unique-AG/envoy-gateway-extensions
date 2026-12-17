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
	"google.golang.org/protobuf/types/known/structpb"
)

// Headers the service vouches for: every client copy is removed, and the decision sets its own values.
var (
	vouchedHeaders = []string{"x-user-id", "x-company-id", "x-company-name", "x-company-domain", "x-user-roles"}
	// x-service-id is set only by trusted internal callers behind the gateway, never by a client.
	alwaysRemoved = []string{"x-service-id"}
)

// Decision is the outcome of a Check: either the request goes on with header and query changes, or the service
// answers it with status and body.
type Decision struct {
	allow  bool
	set    map[string]string // upstream request headers to set, replacing every client value
	remove []string          // upstream request headers to remove
	path   string            // request target to send on, the :path header; empty: as received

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

// Unauthorized refuses a request whose credential is missing or was refused.
func Unauthorized(reason string) Decision {
	return Decision{status: http.StatusUnauthorized, body: bodyUnauthorized, outcome: outcomeDenied, reason: reason}
}

// UnauthorizedOutage refuses a request whose credential a dependency could not decide with the same 401 as a refused
// credential, as the API-key plugin of Kong does; it is counted as unavailable.
func UnauthorizedOutage(reason string) Decision {
	return Decision{status: http.StatusUnauthorized, body: bodyUnauthorized, outcome: outcomeUnavailable, reason: reason}
}

// Forbidden refuses a request whose credential a dependency could not decide with 403, as Kong's JWT plugin answers a
// key-set outage.
func Forbidden(reason string) Decision {
	return Decision{status: http.StatusForbidden, body: bodyForbidden, outcome: outcomeUnavailable, reason: reason}
}

// Deny refuses with 403 a request its route does not let through, whatever its credential, or a token of an
// unexpected algorithm: the same 403 as a key-set outage, but counted as a denial.
func Deny(reason string) Decision {
	return Decision{status: http.StatusForbidden, body: bodyForbidden, outcome: outcomeDenied, reason: reason}
}

// Unavailable refuses a request a dependency it needs could not serve.
func Unavailable(reason string) Decision {
	return Decision{status: http.StatusServiceUnavailable, body: bodyUnavailable, outcome: outcomeUnavailable, reason: reason}
}

// Answer replies directly with a JSON document, as the ticket mint does.
func Answer(doc any, outcome string) Decision {
	body, err := json.Marshal(doc)
	if err != nil {
		return Unavailable(reasonInternal)
	}
	return Decision{status: http.StatusOK, body: body, outcome: outcome}
}

// AllowWith lets the request through with set as its identity: every other vouched header is removed.
func AllowWith(set map[string]string, outcome string) Decision {
	d := Decision{allow: true, set: set, outcome: outcome}
	for _, h := range slices.Concat(vouchedHeaders, alwaysRemoved) {
		if _, ok := set[h]; !ok {
			d.remove = append(d.remove, h)
		}
	}
	return d
}

// SetPath returns d with the request target replaced by target, path and query, which Envoy applies as the :path header.
// The service decides what the target is, where Envoy's removal of a query parameter by name misses a name sent in
// its percent-encoded spelling, which the backend decodes to the same name.
func (d Decision) SetPath(target string) Decision {
	d.path = target
	return d
}

// toCheckResponse turns d into Envoy's answer. A set header is never also in the remove list, so the result does not
// depend on the order in which Envoy applies the two.
func (d Decision) toCheckResponse() *authv3.CheckResponse {
	if d.allow {
		ok := &authv3.OkHttpResponse{HeadersToRemove: d.remove}
		for _, name := range sortedKeys(d.set) {
			ok.Headers = append(ok.Headers, &corev3.HeaderValueOption{
				Header:       &corev3.HeaderValue{Key: name, Value: d.set[name]},
				AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
			})
		}
		if d.path != "" {
			ok.Headers = append(ok.Headers, &corev3.HeaderValueOption{
				Header:       &corev3.HeaderValue{Key: ":path", Value: d.path},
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
		Status:          &status.Status{Code: int32(grpcCode(d.status))},
		DynamicMetadata: reasonMetadata(d.reason),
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

// reasonMetadata carries a refusal's reason to the proxy's access log, which reads it as
// %DYNAMIC_METADATA(envoy.filters.http.ext_authz:reason)%; an answer without a reason carries none.
func reasonMetadata(reason string) *structpb.Struct {
	if reason == "" {
		return nil
	}
	return &structpb.Struct{Fields: map[string]*structpb.Value{"reason": structpb.NewStringValue(reason)}}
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
