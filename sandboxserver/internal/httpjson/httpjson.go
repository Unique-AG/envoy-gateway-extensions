// Package httpjson holds the small helpers every role shares.
package httpjson

import (
	"encoding/json"
	"net/http"
	"strings"
)

// Write sends v as a JSON body with the given status.
func Write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Healthz answers the liveness path every role serves.
func Healthz(w http.ResponseWriter, _ *http.Request) {
	Write(w, http.StatusOK, map[string]string{"status": "ok"})
}

// TrimRoutePrefix removes a leading /public, /scoped or /sandbox-web, which the chart rewrites keep, so one handler
// answers under every route.
func TrimRoutePrefix(path string) string {
	for _, prefix := range []string{"/public", "/scoped", "/sandbox-web"} {
		if path == prefix {
			return "/"
		}
		if strings.HasPrefix(path, prefix+"/") {
			return strings.TrimPrefix(path, prefix)
		}
	}
	return path
}
