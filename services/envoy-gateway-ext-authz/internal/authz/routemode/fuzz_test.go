package routemode

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
)

// FuzzRoute routes arbitrary route metadata, written as the JSON of the envoy-gateway filter metadata: never a panic,
// a mode label of the fixed set, and a mode other than JWT or a refusal only when the single route's annotation names
// exactly that mode and its namespace is granted it.
func FuzzRoute(f *testing.F) {
	f.Add(`{"resources":[{"kind":"HTTPRoute","namespace":"apps","name":"r","annotations":{"unique-auth":"public"}}]}`)
	f.Add(`{"resources":[{"kind":"HTTPRoute","namespace":"idp","name":"r","annotations":{"unique-auth":"api-key"}}]}`)
	f.Add(`{"resources":[{"kind":"GRPCRoute","namespace":"apps","name":"r","sectionName":"s"}],"policies":[{"kind":"BackendTrafficPolicy"}]}`)
	f.Add(`{"resources":[{"kind":"HTTPRoute","namespace":"apps","name":"r","annotations":{"unique-auth":["public"]}}]}`)
	f.Add(`{"resources":[{},{}]}`)
	f.Add(`{"resources":"x"}`)
	f.Add(`{}`)
	r, err := New(Options{
		JWT:    Mode{Decider: refuse("jwt"), Timeout: time.Second},
		APIKey: Mode{Decider: refuse("api-key"), Timeout: time.Second},
		Grants: map[string][]string{"apps": {APIKey, Public, Blocked}},
	})
	if err != nil {
		f.Fatal(err)
	}
	labels := []string{authz.ModeJWT, authz.ModeAPIKey, authz.ModePublic, authz.ModeBlocked, authz.ModeInvalid}
	f.Fuzz(func(t *testing.T, doc string) {
		var eg map[string]any
		if json.Unmarshal([]byte(doc), &eg) != nil {
			return
		}
		s, err := structpb.NewStruct(eg)
		if err != nil {
			return
		}
		got := r.route(&corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{MetadataNamespace: s}})
		if !slices.Contains(labels, got.Mode) || got.Decider == nil || got.Timeout <= 0 {
			t.Fatalf("route %+v of %s", got, doc)
		}
		if got.Mode == authz.ModeJWT || got.Mode == authz.ModeInvalid {
			return
		}
		// Any other mode, chosen or refused, needs exactly one route that names it.
		res, ok := eg["resources"].([]any)
		if !ok || len(res) != 1 {
			t.Fatalf("mode %s from %s without exactly one route", got.Mode, doc)
		}
		route, _ := res[0].(map[string]any)
		annotations, _ := route["annotations"].(map[string]any)
		want := map[string]string{authz.ModeAPIKey: APIKey, authz.ModePublic: Public, authz.ModeBlocked: Blocked}[got.Mode]
		if annotations[AnnotationKey] != want {
			t.Fatalf("mode %s from %s, whose annotation is %v", got.Mode, doc, annotations[AnnotationKey])
		}
		if _, refused := got.Decider.(refuse); !refused && route["namespace"] != "apps" {
			t.Fatalf("mode %s allowed in namespace %v, which is not granted it: %s", got.Mode, route["namespace"], doc)
		}
	})
}
