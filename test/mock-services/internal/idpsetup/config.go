// Package idpsetup provisions the identities of the sandbox in a real Zitadel instance and publishes what the clients
// need, as a one-shot run (the idp-setup role). Every object has a fixed ID or name: a run finds or creates it, so a
// second run against the same instance changes nothing.
package idpsetup

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
)

// Config is the JSON file the role reads (MOCK_SETUP_CONFIG); the sandbox chart renders it from the module values.
type Config struct {
	// APIURL is Zitadel's in-cluster address (http, called as gRPC without TLS); InstanceHost the host Zitadel picks the
	// instance by, sent as the authority of every call.
	APIURL       string `json:"apiURL"`
	InstanceHost string `json:"instanceHost"`
	// Issuer is the issuer the gateway accepts; GatewayURL the identity provider host through the sandbox Gateway,
	// inside the cluster, where the run checks that issuer.
	Issuer     string `json:"issuer"`
	GatewayURL string `json:"gatewayURL"`
	// PATFile holds the token of the instance's first machine user.
	PATFile      string        `json:"patFile"`
	Organization Organization  `json:"organization"`
	Project      Project       `json:"project"`
	MachineUsers []MachineUser `json:"machineUsers"`
	HumanUser    HumanUser     `json:"humanUser"`
	Client       Client        `json:"client"`
	Outputs      Outputs       `json:"outputs"`
}

// Organization is the company every identity belongs to; Domain becomes its primary domain.
type Organization struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Domain string `json:"domain"`
}

// Project holds the roles the gateway reads from the token.
type Project struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Roles []string `json:"roles"`
}

// MachineUser signs in with client credentials; its ID is its client ID, Roles its one role set in the project.
type MachineUser struct {
	ID    string   `json:"id"`
	Roles []string `json:"roles"`
}

// HumanUser signs in at the login page with Password and owns the organization (Console access).
type HumanUser struct {
	ID         string   `json:"id"`
	GivenName  string   `json:"givenName"`
	FamilyName string   `json:"familyName"`
	Email      string   `json:"email"`
	Password   string   `json:"password"`
	Roles      []string `json:"roles"`
}

// Client is the browser application: Authorization Code with PKCE, no secret.
type Client struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	RedirectURIs []string `json:"redirectURIs"`
}

// Outputs names the ConfigMap (issuer, project, client ID, scope) and the Secret (machine credentials) the run writes.
type Outputs struct {
	Namespace string `json:"namespace"`
	ConfigMap string `json:"configMap"`
	Secret    string `json:"secret"`
}

// LoadConfig reads and checks the config file.
func LoadConfig(path string) (Config, error) {
	//nolint:gosec // G304: the path is the role's own config file, set by the chart.
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

func (c Config) validate() error {
	for name, v := range map[string]string{
		"apiURL": c.APIURL, "issuer": c.Issuer, "gatewayURL": c.GatewayURL,
	} {
		if u, err := url.Parse(v); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("%s must be an http(s) URL, got %q", name, v)
		}
	}
	if u, _ := url.Parse(c.APIURL); u.Scheme != "http" {
		return fmt.Errorf("apiURL must be an http URL, the in-cluster address is called without TLS, got %q", c.APIURL)
	}
	required := map[string]string{
		"instanceHost": c.InstanceHost, "patFile": c.PATFile, "organization.id": c.Organization.ID,
		"organization.name": c.Organization.Name, "organization.domain": c.Organization.Domain,
		"project.id": c.Project.ID, "project.name": c.Project.Name, "humanUser.id": c.HumanUser.ID,
		"humanUser.email": c.HumanUser.Email, "humanUser.password": c.HumanUser.Password, "client.id": c.Client.ID,
		"client.name": c.Client.Name, "outputs.namespace": c.Outputs.Namespace, "outputs.configMap": c.Outputs.ConfigMap,
		"outputs.secret": c.Outputs.Secret,
	}
	for name, v := range required {
		if v == "" {
			return fmt.Errorf("%s is required", name)
		}
	}
	if len(c.MachineUsers) == 0 {
		return errors.New("machineUsers must name at least one user: the run checks a token of the first")
	}
	if len(c.Client.RedirectURIs) == 0 {
		return errors.New("client.redirectURIs must not be empty")
	}
	seen := map[string]bool{c.HumanUser.ID: true}
	for _, u := range c.MachineUsers {
		if u.ID == "" || seen[u.ID] {
			return fmt.Errorf("machineUsers: user ID %q is empty or repeats", u.ID)
		}
		seen[u.ID] = true
		if err := c.knownRoles(u.Roles); err != nil {
			return fmt.Errorf("machineUsers %s: %w", u.ID, err)
		}
	}
	if err := c.knownRoles(c.HumanUser.Roles); err != nil {
		return fmt.Errorf("humanUser: %w", err)
	}
	return nil
}

func (c Config) knownRoles(roles []string) error {
	for _, r := range roles {
		if !slices.Contains(c.Project.Roles, r) {
			return fmt.Errorf("role %q is not one of project.roles", r)
		}
	}
	return nil
}

// Scope is what a client asks for to get a token the gateway accepts: the project as audience, the project roles and
// the organization claims.
func (c Config) Scope() string {
	return "openid urn:zitadel:iam:org:project:id:" + c.Project.ID +
		":aud urn:zitadel:iam:org:projects:roles urn:zitadel:iam:user:resourceowner"
}
