package nodelevel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/cluster"
	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// refuseWithin is how fast the gateway must refuse a request it cannot verify.
const refuseWithin = 10 * time.Second

// rotationWithin is how soon after a key rotation tokens of the new key must pass.
const rotationWithin = 30 * time.Second

// T-27: after the identity provider rotates its signing key in place, tokens of the new key pass within 30 s without
// a gateway restart. No pod changes, so no gateway reconfiguration clears a cached key set: the gateway must fetch it
// again for a kid it does not know.
func TestT27SigningKeyRotation(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-27", func(r *sandbox.Recorder) {
		env.RequireMockIdP(r, "T-27")
		oldToken := env.ValidToken(r)
		// Fresh connections spread over the gateway replicas, so every one of them caches the current key set.
		if refused := refusedOf(env, r, oldToken); refused != "" {
			r.Fatalf("before the rotation: %s", refused)
		}
		oldKID := publishedKID(env, r)
		resp := env.MustDo(r, sandbox.Request{Method: http.MethodPost, Host: env.Cfg.Hosts.IdP, Path: sandbox.RotateKeyPath})
		if resp.Status != http.StatusOK {
			r.Fatalf("rotating the signing key: %d %s", resp.Status, sandbox.Snippet(resp.Body))
		}
		if kid := publishedKID(env, r); kid == oldKID {
			r.Fatalf("the key set still leads with kid %s after the rotation", kid)
		}

		token := env.ValidToken(r)
		start := time.Now()
		for {
			refused := refusedOf(env, r, token)
			if refused == "" {
				r.Logf("tokens of the new key pass %s after the rotation", time.Since(start).Round(time.Second))
				break
			}
			if time.Since(start) > rotationWithin {
				r.Errorf("tokens of the new key still refused %s after the rotation: %s", rotationWithin, refused)
				break
			}
			select {
			case <-r.Context().Done():
				r.Fatalf("waiting for the new key: %v", r.Context().Err())
			case <-time.After(2 * time.Second):
			}
		}
		resp = env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t27", Header: sandbox.Bearer(oldToken)})
		r.Logf("token of the replaced key, still published: gateway answered %d", resp.Status)
	})
}

// refusedOf sends token on 16 fresh connections and describes the first answer that is not the backend's with the
// identity, or returns "" when all are.
func refusedOf(env *sandbox.Env, r *sandbox.Recorder, token string) string {
	r.Helper()
	client := env.FreshClient()
	for i := range 16 {
		resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t27", Header: sandbox.Bearer(token), Client: client})
		if echo, ok := resp.Echo(); resp.Status != http.StatusOK || !ok || echo.Header("x-user-id") != sandbox.UserID {
			return fmt.Sprintf("request %d: %d %s, want 200 from the backend with the identity", i+1, resp.Status, sandbox.Snippet(resp.Body))
		}
	}
	return ""
}

// T-28: with the identity provider's key set or the API key validator unreachable, stopped or black-holed, the gateway
// refuses within 10 s. A request held longer is the only outcome that may be a known finding; one that reaches the
// backend never is. The key-set outages need a key the gateway never fetched, which only the mock gets by a restart.
func TestT28FailClosed(t *testing.T) {
	sandbox.Long(t)
	env := sandbox.Get(t)
	env.Run(t, "T-28", func(r *sandbox.Recorder) {
		var idp *dependency
		switch {
		case !env.MockIdP(r, "T-28 key-set outages"):
		case env.Cfg.IdP.Service == "":
			r.Logf("key-set cases not run: GATEWAY_IDP_SERVICE is not set")
		default:
			idp = disruptable(env, r, env.Cfg.IdP.Service, env.Cfg.IdP.HealthPath)
			idp.idp = true
		}
		validator := disruptable(env, r, sandbox.APIKeyValidatorService, sandbox.MockHealthPath)
		// No pods: connections are refused at once.
		outages := []outage{{"stopped", (*dependency).stop, (*dependency).start}}
		if env.Cfg.HasCapability(networkPolicyCapability) {
			// Packets dropped: only the gateway's own timeouts end the wait.
			outages = append(outages, outage{"black-holed", (*dependency).isolate, (*dependency).reconnect})
		} else {
			r.Logf("black-holed cases not run: E2E_CAPABILITIES lacks %s", networkPolicyCapability)
		}
		for _, outage := range outages {
			if idp != nil {
				// A valid token of a key the gateway has never fetched: only the unreachable key set can verify it.
				idp.restart(r)
				token := env.ValidToken(r)
				outage.cut(idp, r)
				expectRefusedInTime(env, r, "key set "+outage.name, sandbox.Request{
					Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t28", Header: sandbox.Bearer(token),
				}, token, http.StatusForbidden)
				outage.end(idp, r)
			}

			// A key never validated before, so no cached answer of the API key validator can decide it.
			key := fmt.Sprintf("sandbox-outage-%d", time.Now().UnixNano())
			outage.cut(validator, r)
			expectRefusedInTime(env, r, "API key validator "+outage.name, sandbox.Request{
				Host: env.Cfg.Hosts.Services, Path: sandbox.VersionedEchoPath + "/t28", Header: sandbox.APIKeyHeader(key),
			}, key, http.StatusUnauthorized)
			outage.end(validator, r)
		}
	})
}

// outage cuts a dependency off and ends the cut.
type outage struct {
	name     string
	cut, end func(d *dependency, r *sandbox.Recorder)
}

// networkPolicyCapability says the CNI enforces network policies, which the black-holed cases rely on.
const networkPolicyCapability = "cilium-network-policy"

// expectRefusedInTime sends req with the refuseWithin deadline and requires a generic refusal with status at the
// gateway: 403 for an unreachable key set, 401 for an unreachable API key validator.
func expectRefusedInTime(env *sandbox.Env, r *sandbox.Recorder, what string, req sandbox.Request, credential string, status int) {
	r.Helper()
	req.Timeout, req.Client = refuseWithin, env.FreshClient()
	start := time.Now()
	resp, err := env.Do(r.Context(), req)
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		r.Findingf("%s: no answer within %s, the gateway holds the request instead of refusing it", what, refuseWithin)
	case err != nil:
		r.Errorf("%s: %v", what, err)
	default:
		r.Logf("%s: answered after %s", what, time.Since(start).Round(time.Millisecond))
		sandbox.ExpectRejected(r, what, resp, credential, status)
	}
}

// dependency is a Deployment behind a service the gateway calls, which a test may stop and restart.
type dependency struct {
	env       *sandbox.Env
	namespace string
	name      string
	replicas  int32
	url       string // health endpoint of its Service, from inside the cluster
	idp       bool   // the IdP mock service, probed with a token it mints
}

// disruptable finds the Deployment behind service (name or namespace/name) and, since the test will stop or restart it,
// refuses any cluster but the kind sandbox. Whatever the test leaves, the cleanup scales it back and waits until the
// gateway reaches it. healthPath answers 200 on the Service's port.
func disruptable(env *sandbox.Env, r *sandbox.Recorder, service, healthPath string) *dependency {
	r.Helper()
	cs := env.Kube(r)
	if err := cluster.VerifySandbox(r.Context(), cs, env.Cfg.KubeContext); err != nil {
		r.Fatalf("%v", err)
	}
	svc, pods, err := cluster.ServicePods(r.Context(), cs, service)
	if err != nil || len(pods) == 0 {
		r.Fatalf("pods of %s: %v (found %d Ready)", service, err, len(pods))
	}
	ref, err := cluster.OwningDeployment(r.Context(), cs, pods[0])
	if err != nil || ref == "" {
		r.Fatalf("Deployment of %s: %v", pods[0].Name, err)
	}
	ns, name, _ := strings.Cut(ref, "/")
	replicas, err := deploymentReplicas(r.Context(), cs, ns, name)
	if err != nil {
		r.Fatalf("reading %s: %v", ref, err)
	}
	url := fmt.Sprintf("http://%s.%s.svc.cluster.local:%d%s", svc.Name, svc.Namespace, svc.Spec.Ports[0].Port, healthPath)
	d := &dependency{env: env, namespace: ns, name: name, replicas: replicas, url: url}
	onCleanup(r, "restoring "+ref, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), restoreTimeout+2*time.Minute)
		defer cancel()
		if err := cluster.AllowIngress(ctx, cs, ns, name); err != nil {
			return err
		}
		return d.scale(ctx, replicas)
	})
	return d
}

// stop scales the Deployment to zero and waits until none of its pods is left.
func (d *dependency) stop(r *sandbox.Recorder) {
	r.Helper()
	if _, err := cluster.ScaleDeployment(r.Context(), d.env.Kube(r), d.namespace, d.name, 0, restoreTimeout); err != nil {
		r.Fatalf("%v", err)
	}
}

// start scales the Deployment back and waits until the gateway reaches it.
func (d *dependency) start(r *sandbox.Recorder) {
	r.Helper()
	if err := d.scale(r.Context(), d.replicas); err != nil {
		r.Fatalf("%v", err)
	}
}

// isolate drops every packet to the Deployment's pods and waits until a pod in the cluster no longer reaches them.
func (d *dependency) isolate(r *sandbox.Recorder) {
	r.Helper()
	cs := d.env.Kube(r)
	if err := cluster.DenyIngress(r.Context(), cs, d.namespace, d.name); err != nil {
		r.Fatalf("%v", err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		ok, out, err := cluster.RunProbe(r.Context(), cs, cluster.ProbePod{Namespace: d.namespace, URL: d.url, Timeout: 3 * time.Second})
		switch {
		case err != nil:
			r.Fatalf("probe pod for %s: %v", d.url, err)
		case !ok:
			return
		case time.Now().After(deadline):
			r.Fatalf("%s still answers 2 minutes after its ingress was denied: %s", d.url, sandbox.Snippet([]byte(out)))
		}
	}
}

// reconnect lifts isolate and waits until the gateway reaches the pods again.
func (d *dependency) reconnect(r *sandbox.Recorder) {
	r.Helper()
	if err := cluster.AllowIngress(r.Context(), d.env.Kube(r), d.namespace, d.name); err != nil {
		r.Fatalf("%v", err)
	}
	if err := d.reachable(r.Context(), true); err != nil {
		r.Fatalf("%v", err)
	}
}

// restart rolls the Deployment and waits until the gateway reaches the new pods.
func (d *dependency) restart(r *sandbox.Recorder) {
	r.Helper()
	cs := d.env.Kube(r)
	if err := cluster.RestartDeployment(r.Context(), cs, d.namespace, d.name); err != nil {
		r.Fatalf("%v", err)
	}
	if err := cluster.WaitRollout(r.Context(), cs, d.namespace, d.name, restoreTimeout); err != nil {
		r.Fatalf("%v", err)
	}
	// Only the mint: a token sent through the gateway here would let it fetch the new key before the test does.
	if err := d.reachable(r.Context(), false); err != nil {
		r.Fatalf("%v", err)
	}
}

func (d *dependency) scale(ctx context.Context, replicas int32) error {
	cs, err := sandbox.KubeClient(d.env.Cfg.KubeContext)
	if err != nil {
		return fmt.Errorf("kube client: %w", err)
	}
	if _, err := cluster.ScaleDeployment(ctx, cs, d.namespace, d.name, replicas, restoreTimeout); err != nil {
		return err
	}
	return d.reachable(ctx, true)
}

// reachable waits until the gateway serves a request that needs the dependency again: it updates its targets a few
// seconds after the pods are Ready, and a call it holds on a black-holed dependency may outlast the outage.
func (d *dependency) reachable(ctx context.Context, throughAuth bool) error {
	deadline := time.Now().Add(3 * time.Minute)
	for {
		status, err := d.probe(ctx, throughAuth)
		if err == nil && status == http.StatusOK {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("%s/%s not usable through the gateway 3 minutes after it came back: %w", d.namespace, d.name, err)
			}
			return fmt.Errorf("%s/%s not usable through the gateway 3 minutes after it came back: status %d", d.namespace, d.name, status)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s/%s through the gateway: %w", d.namespace, d.name, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

// probe sends one request through the gateway that needs the dependency: a token of the IdP mock service on a JWT
// route (only the mint unless throughAuth), or a valid key on an API-key route.
func (d *dependency) probe(ctx context.Context, throughAuth bool) (int, error) {
	env, client := d.env, d.env.FreshClient()
	header := sandbox.APIKeyHeader(sandbox.APIKeyValid)
	path := sandbox.VersionedEchoPath + "/ready"
	if d.idp {
		body, _ := json.Marshal(sandbox.DefaultTokenRequest())
		resp, err := env.Do(ctx, sandbox.Request{
			Method: http.MethodPost, Host: env.Cfg.Hosts.IdP, Path: sandbox.TokenPath, Client: client, Timeout: 5 * time.Second,
			Header: http.Header{"Content-Type": {"application/json"}}, Body: bytes.NewReader(body),
		})
		var tok sandbox.TokenResponse
		if err != nil || resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &tok) != nil || !throughAuth {
			return resp.Status, err
		}
		header, path = sandbox.Bearer(tok.Token), sandbox.EchoPath+"/ready"
	}
	resp, err := env.Do(ctx, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: path, Header: header, Client: client, Timeout: 15 * time.Second})
	return resp.Status, err
}

// publishedKID reads the kid of the identity provider's key set through its public host.
func publishedKID(env *sandbox.Env, r *sandbox.Recorder) string {
	r.Helper()
	resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.IdP, Path: sandbox.IdPKeysPath})
	var doc struct {
		Keys []struct {
			Kid string `json:"kid"`
		} `json:"keys"`
	}
	if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &doc) != nil || len(doc.Keys) == 0 {
		r.Fatalf("key set: %d %s", resp.Status, sandbox.Snippet(resp.Body))
	}
	return doc.Keys[0].Kid
}
