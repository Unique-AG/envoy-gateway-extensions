// Command sandbox-access gives a developer access to the running sandbox from the host:
//
//	sandbox-access token: prints a real access token of a machine user of the identity provider module, to use as
//	                      curl -H "Authorization: Bearer $(make -s sandbox/idp-token)"
//	sandbox-access ca:    writes the public certificate of the sandbox CA to a file, for whoever wants to trust it
//
// It reads the generated machine credentials and the CA certificate from the kind cluster with kubectl, only the one
// key it needs from each Secret, and verifies the gateway's certificate against that CA, so it needs neither DNS nor a
// trusted CA on the host. The sandbox is a local kind cluster whose credentials are generated inside it.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"time"
)

// reader returns one field of a Secret or ConfigMap, as kubectl prints it for a jsonpath.
type reader func(ctx context.Context, kind, namespaceName, jsonpath string) (string, error)

// kubectlReader asks the pinned kubectl of the sandbox for one field of one object.
func kubectlReader(kubectl, kubeContext string) reader {
	return func(ctx context.Context, kind, namespaceName, jsonpath string) (string, error) {
		namespace, name, err := splitRef(namespaceName)
		if err != nil {
			return "", err
		}
		//nolint:gosec // G204: the binary is the pinned kubectl of make; the arguments are separate words, not a shell line.
		cmd := exec.CommandContext(ctx, kubectl, "--context", kubeContext, "--namespace", namespace, "get", kind, name, "-o", "jsonpath="+jsonpath)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("kubectl get %s %s: %w: %s (is the sandbox running? make sandbox/up IDP=zitadel)", kind, namespaceName, err, strings.TrimSpace(stderr.String()))
		}
		return string(out), nil
	}
}

func splitRef(ref string) (namespace, name string, err error) {
	namespace, name, ok := strings.Cut(ref, "/")
	if !ok || namespace == "" || name == "" || strings.Contains(name, "/") {
		return "", "", fmt.Errorf("%q must be <namespace>/<name>", ref)
	}
	return namespace, name, nil
}

// secretKey returns the decoded value of one key of a Secret.
func secretKey(ctx context.Context, read reader, ref, key string) (string, error) {
	raw, err := read(ctx, "secret", ref, "{.data."+strings.ReplaceAll(key, ".", `\.`)+"}")
	if err != nil {
		return "", err
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(decoded) == 0 {
		return "", fmt.Errorf("secret %s has no readable key %s", ref, key)
	}
	return string(decoded), nil
}

// caPEM is the public certificate of the sandbox CA.
func caPEM(ctx context.Context, read reader, caRef string) (string, error) {
	return secretKey(ctx, read, caRef, "ca.crt")
}

// tokenRequest is what token needs from the flags.
type tokenRequest struct {
	user, addr, caRef, clientsRef, configMap string
}

type clients struct {
	Clients []struct {
		UserID       string `json:"userId"`
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
	} `json:"clients"`
}

// token signs the machine user in by client credentials at the issuer the identity provider module published, dialling
// addr whatever the issuer's host resolves to.
func token(ctx context.Context, read reader, req tokenRequest) (string, error) {
	issuer, err := read(ctx, "configmap", req.configMap, "{.data.issuer}")
	if err != nil {
		return "", err
	}
	scope, err := read(ctx, "configmap", req.configMap, "{.data.scope}")
	if err != nil {
		return "", err
	}
	if issuer == "" || scope == "" {
		return "", fmt.Errorf("configmap %s publishes no issuer or scope yet: the identity provider setup has not finished", req.configMap)
	}
	raw, err := secretKey(ctx, read, req.clientsRef, "clients.json")
	if err != nil {
		return "", err
	}
	var all clients
	if err := json.Unmarshal([]byte(raw), &all); err != nil {
		return "", fmt.Errorf("secret %s: clients.json: %w", req.clientsRef, err)
	}
	var id, secret string
	var known []string
	for _, c := range all.Clients {
		known = append(known, c.UserID)
		if c.UserID == req.user {
			id, secret = c.ClientID, c.ClientSecret
		}
	}
	if id == "" {
		return "", fmt.Errorf("no machine user %q; the identity provider module provisions: %s", req.user, strings.Join(known, ", "))
	}
	ca, err := caPEM(ctx, read, req.caRef)
	if err != nil {
		return "", err
	}
	return clientCredentials(ctx, issuer, scope, id, secret, ca, req.addr)
}

// clientCredentials posts the grant to the issuer's token endpoint over a connection to addr that trusts only ca.
func clientCredentials(ctx context.Context, issuer, scope, id, secret, ca, addr string) (string, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(ca)) {
		return "", errors.New("the sandbox CA secret holds no certificate")
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, addr)
			},
		},
	}
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {scope}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(issuer, "/")+"/oauth/v2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret))
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("token request to %s through %s: %w", issuer, addr, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read the token answer: %w", err)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &out) != nil || out.AccessToken == "" {
		return "", fmt.Errorf("token endpoint answered %d: %.200s", resp.StatusCode, body)
	}
	return out.AccessToken, nil
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "sandbox-access:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 || (args[0] != "token" && args[0] != "ca") {
		return errors.New("usage: sandbox-access token|ca [flags]")
	}
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	kubectl := fs.String("kubectl", "kubectl", "the kubectl binary")
	kubeContext := fs.String("context", "", "the kube context of the sandbox cluster")
	caRef := fs.String("ca-secret", "", "the Secret of the sandbox CA as namespace/name (SANDBOX_CA_SECRET)")
	user := fs.String("user", "sandbox-user-1", "token: the machine user to sign in")
	addr := fs.String("addr", "", "token: host:port the gateway answers on, dialled whatever the issuer's host resolves to")
	clientsRef := fs.String("clients", "idp/idp-sandbox-clients", "token: the Secret with the machine users' credentials")
	configMap := fs.String("config", "idp/idp-sandbox", "token: the ConfigMap with the issuer and scope")
	out := fs.String("out", "", "ca: the file to write the certificate to")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("flags: %w", err)
	}
	if *kubeContext == "" || *caRef == "" {
		return errors.New("-context and -ca-secret are required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	read := kubectlReader(*kubectl, *kubeContext)
	if cmd == "ca" {
		return writeCA(ctx, read, *caRef, *out, stdout)
	}
	if *addr == "" {
		return errors.New("-addr is required for token")
	}
	tok, err := token(ctx, read, tokenRequest{user: *user, addr: *addr, caRef: *caRef, clientsRef: *clientsRef, configMap: *configMap})
	if err != nil {
		return err
	}
	return printLine(stdout, tok)
}

func printLine(w io.Writer, line string) error {
	if _, err := fmt.Fprintln(w, line); err != nil {
		return fmt.Errorf("write the answer: %w", err)
	}
	return nil
}

func writeCA(ctx context.Context, read reader, caRef, out string, stdout io.Writer) error {
	if out == "" {
		return errors.New("-out is required for ca")
	}
	pem, err := caPEM(ctx, read, caRef)
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, []byte(pem), 0o644); err != nil { //nolint:gosec // G306: a public certificate, to be read by a browser or the system.
		return fmt.Errorf("write %s: %w", out, err)
	}
	return printLine(stdout, out)
}
