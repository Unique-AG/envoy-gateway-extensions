package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// HTTPRoutes and GRPCRoutes are the Gateway API resources of the routes a test creates.
var (
	HTTPRoutes = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}
	GRPCRoutes = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "grpcroutes"}
)

// TestRoute is an HTTPRoute a test creates and deletes: one rule for every path, to Backend on BackendPort or, with no
// Backend, a 301 to https://RedirectHost/. With GRPC it is a GRPCRoute whose one rule sends every call to Backend.
type TestRoute struct {
	Namespace, Name, Host string
	Parent                string // namespace/name of the Gateway
	Annotations           map[string]string
	Backend               string
	BackendPort           int64
	RedirectHost          string
	GRPC                  bool
}

// resource is the Gateway API resource of the route.
func (tr TestRoute) resource() schema.GroupVersionResource {
	if tr.GRPC {
		return GRPCRoutes
	}
	return HTTPRoutes
}

// Object returns the route as the API server takes it.
func (tr TestRoute) Object() (*unstructured.Unstructured, error) {
	parentNamespace, parentName, err := SplitNamespaced(tr.Parent)
	if err != nil {
		return nil, fmt.Errorf("route %s/%s parent: %w", tr.Namespace, tr.Name, err)
	}
	rule := map[string]any{"matches": []any{map[string]any{"path": map[string]any{"type": "PathPrefix", "value": "/"}}}}
	kind := "HTTPRoute"
	switch {
	case tr.GRPC && (tr.Backend == "" || tr.RedirectHost != ""):
		return nil, fmt.Errorf("gRPC route %s/%s needs a backend and no redirect host", tr.Namespace, tr.Name)
	case tr.GRPC:
		kind = "GRPCRoute"
		rule = map[string]any{"backendRefs": []any{map[string]any{"name": tr.Backend, "port": tr.BackendPort}}}
	case tr.Backend != "" && tr.RedirectHost == "":
		rule["backendRefs"] = []any{map[string]any{"name": tr.Backend, "port": tr.BackendPort}}
	case tr.Backend == "" && tr.RedirectHost != "":
		rule["filters"] = []any{map[string]any{"type": "RequestRedirect", "requestRedirect": map[string]any{
			"scheme": "https", "hostname": tr.RedirectHost, "statusCode": int64(301),
		}}}
	default:
		return nil, fmt.Errorf("route %s/%s needs either a backend or a redirect host", tr.Namespace, tr.Name)
	}
	metadata := map[string]any{"namespace": tr.Namespace, "name": tr.Name}
	if len(tr.Annotations) > 0 {
		annotations := map[string]any{}
		for k, v := range tr.Annotations {
			annotations[k] = v
		}
		metadata["annotations"] = annotations
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": HTTPRoutes.Group + "/" + HTTPRoutes.Version,
		"kind":       kind,
		"metadata":   metadata,
		"spec": map[string]any{
			"parentRefs": []any{map[string]any{"group": HTTPRoutes.Group, "kind": "Gateway", "namespace": parentNamespace, "name": parentName}},
			"hostnames":  []any{tr.Host},
			"rules":      []any{rule},
		},
	}}, nil
}

// CreateRoute creates the route, after deleting a leftover of an earlier run under the same name, and deletes it when the
// test ends.
func CreateRoute(r *Recorder, client dynamic.Interface, tr TestRoute) {
	r.Helper()
	obj, err := tr.Object()
	if err != nil {
		r.Fatalf("%v", err)
	}
	routes := client.Resource(tr.resource()).Namespace(tr.Namespace)
	if err := deleteRoute(r.Context(), routes, tr.Name); err != nil {
		r.Fatalf("delete the leftover route %s/%s: %v", tr.Namespace, tr.Name, err)
	}
	if _, err := routes.Create(r.Context(), obj, metav1.CreateOptions{}); err != nil {
		r.Fatalf("create route %s/%s: %v", tr.Namespace, tr.Name, err)
	}
	r.Restore("route "+tr.Namespace+"/"+tr.Name, func() error {
		return deleteRoute(context.Background(), routes, tr.Name)
	})
}

func deleteRoute(ctx context.Context, routes dynamic.ResourceInterface, name string) error {
	err := routes.Delete(ctx, name, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete route %s: %w", name, err)
	}
	return nil
}

// AnnotationPatch is the merge patch that sets the annotation key to value, or removes it when value is nil.
func AnnotationPatch(key string, value *string) ([]byte, error) {
	if key == "" {
		return nil, errors.New("annotation patch: empty key")
	}
	var v any
	if value != nil {
		v = *value
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]any{key: v}}})
	if err != nil {
		return nil, fmt.Errorf("annotation patch: %w", err)
	}
	return patch, nil
}

// AnnotateRoute sets the annotation key of the route to value, or removes it when value is nil.
func AnnotateRoute(r *Recorder, client dynamic.Interface, tr TestRoute, key string, value *string) {
	r.Helper()
	patch, err := AnnotationPatch(key, value)
	if err != nil {
		r.Fatalf("%v", err)
	}
	if _, err := client.Resource(tr.resource()).Namespace(tr.Namespace).Patch(r.Context(), tr.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		r.Fatalf("annotate route %s/%s: %v", tr.Namespace, tr.Name, err)
	}
}
