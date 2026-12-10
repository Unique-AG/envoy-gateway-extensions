package idpsetup

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// clientsKey is the key of the Secret: the machine users' credentials as JSON (Clients).
const clientsKey = "clients.json"

// Clients is what the Secret publishes: one entry per machine user, in the order of the config.
type Clients struct {
	Clients []ClientCredentials `json:"clients"`
}

// ClientCredentials signs a machine user in with the client credentials grant; Roles is its role set.
type ClientCredentials struct {
	UserID       string   `json:"userId"`
	ClientID     string   `json:"clientId"`
	ClientSecret string   `json:"clientSecret"`
	Roles        []string `json:"roles"`
}

// timing bounds the waits of a run.
type timing struct {
	ready, verify, interval time.Duration
}

// deps are what a run talks to: Zitadel in-cluster, the Kubernetes API and the sandbox Gateway.
type deps struct {
	zitadel, gateway *http.Client
	kube             *kube
	timing           timing
}

// Run provisions the instance from the config file and publishes the outputs, then checks through the sandbox Gateway
// that discovery names the configured issuer and that the first machine user gets a token from it.
func Run(ctx context.Context, configPath string) error {
	cfg, err := LoadConfig(configPath)
	if err != nil {
		return err
	}
	k, err := inCluster()
	if err != nil {
		return err
	}
	// The suite verifies the sandbox CA's chain; this check is about the issuer and the token, and the CA Secret
	// lives in another namespace.
	//nolint:gosec // G402: in-cluster check of the sandbox Gateway, whose certificate the e2e suite verifies.
	insecure := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}}
	return run(ctx, cfg, deps{
		zitadel: &http.Client{Timeout: 30 * time.Second},
		gateway: &http.Client{Timeout: 30 * time.Second, Transport: insecure},
		kube:    k,
		timing:  timing{ready: 3 * time.Minute, verify: 2 * time.Minute, interval: 3 * time.Second},
	})
}

func run(ctx context.Context, cfg Config, d deps) error {
	pat, err := os.ReadFile(cfg.PATFile)
	if err != nil {
		return fmt.Errorf("read the admin token: %w", err)
	}
	api := &zitadel{base: strings.TrimSuffix(cfg.APIURL, "/"), host: cfg.InstanceHost, token: strings.TrimSpace(string(pat)), client: d.zitadel}
	if err := api.waitReady(ctx, d.timing.ready, d.timing.interval); err != nil {
		return err
	}
	p := &provisioner{cfg: cfg, api: api}
	if err := p.organization(ctx); err != nil {
		return err
	}
	if err := p.project(ctx); err != nil {
		return err
	}
	clients, err := p.machineUsers(ctx, d.kube)
	if err != nil {
		return err
	}
	if err := p.humanUser(ctx); err != nil {
		return err
	}
	clientID, err := p.application(ctx)
	if err != nil {
		return err
	}
	if err := p.publish(ctx, d.kube, clientID, clients); err != nil {
		return err
	}
	log.Printf("idp-setup: provisioned with %d changes", p.changes)
	first := clients.Clients[0]
	return verify(ctx, cfg, d.gateway, d.timing, first.ClientID, first.ClientSecret)
}

// machineUsers provisions every machine user, keeping the client secrets the Secret already publishes.
func (p *provisioner) machineUsers(ctx context.Context, k *kube) (Clients, error) {
	o := p.cfg.Outputs
	current, err := k.data(ctx, kindSecret, o.Namespace, o.Secret)
	if err != nil {
		return Clients{}, err
	}
	known := map[string]string{}
	if raw := current[clientsKey]; raw != "" {
		var have Clients
		if err := json.Unmarshal([]byte(raw), &have); err != nil {
			log.Printf("idp-setup: secret %s holds no readable %s, generating new client secrets: %v", o.Secret, clientsKey, err)
		}
		for _, c := range have.Clients {
			known[c.UserID] = c.ClientSecret
		}
	}
	out := Clients{Clients: make([]ClientCredentials, 0, len(p.cfg.MachineUsers))}
	for _, u := range p.cfg.MachineUsers {
		secret, err := p.machineUser(ctx, u, known[u.ID])
		if err != nil {
			return Clients{}, err
		}
		roles := u.Roles
		if roles == nil {
			roles = []string{}
		}
		out.Clients = append(out.Clients, ClientCredentials{UserID: u.ID, ClientID: u.ID, ClientSecret: secret, Roles: roles})
	}
	return out, nil
}

// publish writes the ConfigMap (what a browser client and the suite need besides credentials) and the Secret.
func (p *provisioner) publish(ctx context.Context, k *kube, clientID string, clients Clients) error {
	o := p.cfg.Outputs
	changed, err := k.apply(ctx, kindConfigMap, o.Namespace, o.ConfigMap, map[string]string{
		"issuer": p.cfg.Issuer, "projectId": p.cfg.Project.ID, "clientId": clientID, "scope": p.cfg.Scope(),
	})
	if err != nil {
		return err
	}
	p.report("configmap "+o.ConfigMap, changed)
	raw, err := json.Marshal(clients)
	if err != nil {
		return fmt.Errorf("encode the clients: %w", err)
	}
	changed, err = k.apply(ctx, kindSecret, o.Namespace, o.Secret, map[string]string{clientsKey: string(raw)})
	if err != nil {
		return err
	}
	p.report("secret "+o.Secret, changed)
	return nil
}

// verify retries until the gateway serves discovery with the configured issuer and a client credentials token whose
// iss is that issuer: Kong may still be syncing the route the Zitadel release just added.
func verify(ctx context.Context, cfg Config, client *http.Client, t timing, clientID, secret string) error {
	deadline := time.Now().Add(t.verify)
	for {
		err := checkIssuer(ctx, cfg, client, clientID, secret)
		if err == nil {
			log.Printf("idp-setup: the gateway serves issuer %s and a token of %s", cfg.Issuer, clientID)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("check through the gateway: %w", err)
		}
		log.Printf("idp-setup: check through the gateway: %v; retrying", err)
		select {
		case <-ctx.Done():
			return fmt.Errorf("check through the gateway: %w", ctx.Err())
		case <-time.After(t.interval):
		}
	}
}

func checkIssuer(ctx context.Context, cfg Config, client *http.Client, clientID, secret string) error {
	base := strings.TrimSuffix(cfg.GatewayURL, "/")
	var discovery struct {
		Issuer string `json:"issuer"`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/.well-known/openid-configuration", http.NoBody)
	if err != nil {
		return fmt.Errorf("discovery request: %w", err)
	}
	if err := fetchJSON(client, req, &discovery); err != nil {
		return fmt.Errorf("discovery: %w", err)
	}
	if discovery.Issuer != cfg.Issuer {
		return fmt.Errorf("discovery names issuer %q, want %q", discovery.Issuer, cfg.Issuer)
	}
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {cfg.Scope()}}
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/oauth/v2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(clientID), url.QueryEscape(secret))
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if err := fetchJSON(client, req, &token); err != nil {
		return fmt.Errorf("token of %s: %w", clientID, err)
	}
	claims, err := payload(token.AccessToken)
	if err != nil {
		return fmt.Errorf("token of %s: %w", clientID, err)
	}
	if claims.Issuer != cfg.Issuer || claims.Subject != clientID {
		return fmt.Errorf("token of %s has iss %q and sub %q, want %q and %q", clientID, claims.Issuer, claims.Subject, cfg.Issuer, clientID)
	}
	return nil
}

func fetchJSON(client *http.Client, req *http.Request, out any) error {
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read the answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: %d %.200s", req.Method, req.URL, resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode the answer: %w", err)
	}
	return nil
}

type claims struct {
	Issuer  string `json:"iss"`
	Subject string `json:"sub"`
}

// payload decodes the claims of a JWT without checking its signature: the gateway does that; here only the issuer
// matters.
func payload(token string) (claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims{}, errors.New("the access token is not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims{}, fmt.Errorf("decode the token payload: %w", err)
	}
	var c claims
	if err := json.Unmarshal(raw, &c); err != nil {
		return claims{}, fmt.Errorf("parse the token payload: %w", err)
	}
	return c, nil
}
