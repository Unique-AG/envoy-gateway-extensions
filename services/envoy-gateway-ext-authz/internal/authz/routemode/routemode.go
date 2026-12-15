// Package routemode picks the auth mode of a request from the route it matched: the annotation its team sets on the
// HTTPRoute, which Envoy Gateway passes to the service as route metadata, checked against the modes that route's
// namespace is granted. A route without the annotation is decided in the JWT mode; anything unexpected is refused.
package routemode

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
)

const (
	// MetadataNamespace is the filter metadata namespace Envoy Gateway writes the matched route's identity into.
	MetadataNamespace = "envoy-gateway"
	// AnnotationKey is the route annotation as the service receives it. Envoy Gateway forwards only annotations whose
	// key starts with gateway.envoyproxy.io/, without that prefix, so the HTTPRoute carries
	// gateway.envoyproxy.io/unique-auth.
	AnnotationKey = "unique-auth"
)

// The values of the annotation. Every other value, a different case or an empty one included, is refused.
const (
	JWT     = "jwt"
	APIKey  = "api-key"
	Public  = "public"
	Blocked = "blocked"
)

// Grantable lists the modes a namespace must be granted before its routes may choose them; JWT needs no grant.
func Grantable() []string { return []string{APIKey, Public, Blocked} }

// Refusal reasons of the routing itself, counted under the mode label they are decided in.
const (
	ReasonInvalidMode     = "invalid_route_mode"
	ReasonInvalidMetadata = "invalid_route_metadata"
	ReasonNotGranted      = "mode_not_granted"
	ReasonBlocked         = "route_blocked"
)

// Mode is the decider of one credential-checking mode and the time a whole Check in it may take.
type Mode struct {
	Decider authz.Decider
	Timeout time.Duration
}

// Options configure a Router.
type Options struct {
	JWT, APIKey Mode
	// Grants maps a route namespace to the modes of Grantable its routes may choose.
	Grants map[string][]string
}

// Router routes each request to the mode its route's annotation names.
type Router struct {
	modes  map[string]authz.Route // by annotation value
	grants map[string][]string
	// timeout bounds the Checks that call no dependency: public, blocked and the refusals of the routing.
	timeout time.Duration
}

// New returns the Router of o; it fails on a grant of a mode outside Grantable.
func New(o Options) (*Router, error) {
	for ns, modes := range o.Grants {
		for _, m := range modes {
			if !slices.Contains(Grantable(), m) {
				return nil, fmt.Errorf("namespace %s is granted %q: grant only %s, %s is always allowed",
					ns, m, strings.Join(Grantable(), ", "), JWT)
			}
		}
	}
	return &Router{
		modes: map[string]authz.Route{
			JWT:     {Mode: authz.ModeJWT, Decider: o.JWT.Decider, Timeout: o.JWT.Timeout},
			APIKey:  {Mode: authz.ModeAPIKey, Decider: o.APIKey.Decider, Timeout: o.APIKey.Timeout},
			Public:  {Mode: authz.ModePublic, Decider: allow{}, Timeout: o.JWT.Timeout},
			Blocked: {Mode: authz.ModeBlocked, Decider: refuse(ReasonBlocked), Timeout: o.JWT.Timeout},
		},
		grants:  o.Grants,
		timeout: o.JWT.Timeout,
	}, nil
}

// Route picks the mode of r: JWT without route metadata or without the annotation, the annotated mode when the
// route's namespace is granted it, and a refusal for anything else.
func (rt *Router) Route(r authz.Request) authz.Route { return rt.route(r.RouteMetadata()) }

func (rt *Router) route(md *corev3.Metadata) authz.Route {
	t, ok := parse(md)
	if !ok {
		return rt.refuse(authz.ModeInvalid, ReasonInvalidMetadata, target{})
	}
	if !t.annotated {
		return rt.named(JWT, t)
	}
	route, known := rt.modes[t.mode]
	switch {
	case !known:
		return rt.refuse(authz.ModeInvalid, ReasonInvalidMode, t)
	case t.mode != JWT && !slices.Contains(rt.grants[t.namespace], t.mode):
		return rt.refuse(route.Mode, ReasonNotGranted, t)
	}
	return rt.named(t.mode, t)
}

func (rt *Router) named(mode string, t target) authz.Route {
	route := rt.modes[mode]
	route.Namespace, route.Name = t.namespace, t.routeName
	return route
}

func (rt *Router) refuse(mode, reason string, t target) authz.Route {
	return authz.Route{Mode: mode, Decider: refuse(reason), Timeout: rt.timeout, Namespace: t.namespace, Name: t.routeName}
}

// allow lets a public route's request through with no identity: every client copy of the identity headers is removed.
type allow struct{}

func (allow) Decide(_ context.Context, _ authz.Request) authz.Decision {
	return authz.AllowWith(nil, metrics.OutcomeAllowed)
}

// refuse answers every request with a fixed 403.
type refuse string

func (r refuse) Decide(_ context.Context, _ authz.Request) authz.Decision {
	return authz.Deny(string(r))
}

// target is what the matched route says about its mode.
type target struct {
	namespace, routeName string
	mode                 string
	annotated            bool
}

// routeKinds are the route kinds whose matched rule carries the metadata.
var routeKinds = []string{"HTTPRoute", "GRPCRoute"}

// parse reads Envoy Gateway's metadata of the matched route: {"resources": [{"kind", "namespace", "name",
// "annotations": {...}}]}. No metadata at all is a route without an annotation; any other shape, more than one route
// included, is not ok.
func parse(md *corev3.Metadata) (target, bool) {
	eg, found := md.GetFilterMetadata()[MetadataNamespace]
	if !found {
		return target{}, true
	}
	list, ok := eg.GetFields()["resources"].GetKind().(*structpb.Value_ListValue)
	if !ok || len(list.ListValue.GetValues()) != 1 {
		return target{}, false
	}
	res, ok := list.ListValue.GetValues()[0].GetKind().(*structpb.Value_StructValue)
	if !ok {
		return target{}, false
	}
	fields := res.StructValue.GetFields()
	kind, okKind := str(fields["kind"])
	namespace, okNamespace := str(fields["namespace"])
	name, okName := str(fields["name"])
	if !okKind || !okNamespace || !okName || namespace == "" || name == "" || !slices.Contains(routeKinds, kind) {
		return target{}, false
	}
	t := target{namespace: namespace, routeName: name}
	annotations, found := fields["annotations"]
	if !found {
		return t, true
	}
	a, ok := annotations.GetKind().(*structpb.Value_StructValue)
	if !ok {
		return target{}, false
	}
	value, found := a.StructValue.GetFields()[AnnotationKey]
	if !found {
		return t, true
	}
	// A value of another type than a string is a mode no route can name, refused like a misspelt one.
	t.mode, _ = str(value)
	t.annotated = true
	return t, true
}

// str returns v's string and whether v is one.
func str(v *structpb.Value) (string, bool) {
	s, ok := v.GetKind().(*structpb.Value_StringValue)
	if !ok {
		return "", false
	}
	return s.StringValue, true
}
