package idpsetup

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// The kinds the run reads and writes, by their API path segment.
const (
	kindConfigMap = "configmaps"
	kindSecret    = "secrets"
)

// serviceAccountDir holds the token and CA certificate Kubernetes mounts into the pod.
const serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"

// kube reads and patches the data of one ConfigMap or Secret through the Kubernetes API, with the pod's service
// account. The chart creates both objects empty and its Role grants get and patch on exactly those names.
type kube struct {
	base, token string
	client      *http.Client
}

// inCluster builds the client from the environment Kubernetes gives every pod.
func inCluster() (*kube, error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT are unset: the role runs in a pod only")
	}
	token, err := os.ReadFile(serviceAccountDir + "/token")
	if err != nil {
		return nil, fmt.Errorf("read the service account token: %w", err)
	}
	ca, err := os.ReadFile(serviceAccountDir + "/ca.crt")
	if err != nil {
		return nil, fmt.Errorf("read the cluster CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("the cluster CA holds no certificate")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	return &kube{
		base:   "https://" + net.JoinHostPort(host, port),
		token:  strings.TrimSpace(string(token)),
		client: &http.Client{Transport: transport},
	}, nil
}

func (k *kube) do(ctx context.Context, method, path, contentType string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, k.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("request %s: %w", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+k.token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read the answer of %s: %w", path, err)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, bytes.TrimSpace(raw))
	}
	return raw, nil
}

func objectPath(kind, namespace, name string) string {
	return fmt.Sprintf("/api/v1/namespaces/%s/%s/%s", url.PathEscape(namespace), kind, url.PathEscape(name))
}

// data returns the data of the object, Secret values decoded.
func (k *kube) data(ctx context.Context, kind, namespace, name string) (map[string]string, error) {
	raw, err := k.do(ctx, http.MethodGet, objectPath(kind, namespace, name), "", nil)
	if err != nil {
		return nil, err
	}
	var obj struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("decode %s %s/%s: %w", kind, namespace, name, err)
	}
	out := map[string]string{}
	for key, v := range obj.Data {
		if kind == kindSecret {
			b, err := base64.StdEncoding.DecodeString(v)
			if err != nil {
				return nil, fmt.Errorf("decode %s of secret %s/%s: %w", key, namespace, name, err)
			}
			v = string(b)
		}
		out[key] = v
	}
	return out, nil
}

// apply patches the object's data to want unless it holds it already, and reports whether it changed.
func (k *kube) apply(ctx context.Context, kind, namespace, name string, want map[string]string) (bool, error) {
	have, err := k.data(ctx, kind, namespace, name)
	if err != nil {
		return false, err
	}
	if maps.Equal(have, want) {
		return false, nil
	}
	data := map[string]string{}
	for key, v := range want {
		if kind == kindSecret {
			v = base64.StdEncoding.EncodeToString([]byte(v))
		}
		data[key] = v
	}
	body, err := json.Marshal(map[string]any{"data": data})
	if err != nil {
		return false, fmt.Errorf("encode %s %s/%s: %w", kind, namespace, name, err)
	}
	if _, err := k.do(ctx, http.MethodPatch, objectPath(kind, namespace, name), "application/merge-patch+json", body); err != nil {
		return false, err
	}
	return true, nil
}
