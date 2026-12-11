package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake serves the fields of a cluster by object and jsonpath; a missing one is an error, as with kubectl.
func fake(fields map[string]string) reader {
	return func(_ context.Context, kind, ref, jsonpath string) (string, error) {
		if v, ok := fields[kind+" "+ref+" "+jsonpath]; ok {
			return v, nil
		}
		return "", &notFound{kind + " " + ref + " " + jsonpath}
	}
}

type notFound struct{ what string }

func (e *notFound) Error() string { return "not found: " + e.what }

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// gateway is a TLS server that answers the token endpoint like Zitadel does for client credentials, and the CA PEM of
// its certificate.
func gateway(t *testing.T, check func(r *http.Request)) (issuer, addr, caPEM string) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		check(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"a.b.c","token_type":"Bearer"}`))
	}))
	t.Cleanup(srv.Close)
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	// The issuer's host is one the certificate names but that does not resolve here; the dial goes to the server.
	return "https://example.com:8443", srv.Listener.Addr().String(), string(block)
}

// otherCA is a certificate that did not sign the gateway's (every httptest server shares one certificate).
func otherCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "other"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func cluster(issuer, caPEM string) map[string]string {
	return map[string]string{
		"configmap idp/idp-sandbox {.data.issuer}": issuer,
		"configmap idp/idp-sandbox {.data.scope}":  "openid urn:zitadel:iam:org:projects:roles",
		`secret idp/idp-sandbox-clients {.data.clients\.json}`: b64(`{"clients":[` +
			`{"userId":"sandbox-user-1","clientId":"c1","clientSecret":"s 1/+"},{"userId":"sandbox-user-2","clientId":"c2","clientSecret":"s2"}]}`),
		`secret cert-manager/sandbox-ca {.data.ca\.crt}`: b64(caPEM),
	}
}

func TestTokenSignsTheMachineUserInThroughTheGateway(t *testing.T) {
	t.Parallel()
	var creds, form, path string
	issuer, addr, ca := gateway(t, func(r *http.Request) {
		path = r.URL.Path
		u, p, _ := r.BasicAuth()
		creds = u + ":" + p
		_ = r.ParseForm()
		form = r.PostForm.Encode()
	})
	read := fake(cluster(issuer, ca))
	got, err := token(t.Context(), read, tokenRequest{
		user: "sandbox-user-1", addr: addr, caRef: "cert-manager/sandbox-ca", clientsRef: "idp/idp-sandbox-clients", configMap: "idp/idp-sandbox",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != "a.b.c" || path != "/oauth/v2/token" {
		t.Errorf("token %q at %q", got, path)
	}
	// Zitadel reads the Basic credentials form-encoded: the secret's space, slash and plus must arrive escaped.
	//nolint:gosec // G101: the fake cluster's credentials of this test.
	if creds != "c1:s+1%2F%2B" {
		t.Errorf("basic auth %q", creds)
	}
	if !strings.Contains(form, "grant_type=client_credentials") || !strings.Contains(form, "scope=openid") {
		t.Errorf("form %q", form)
	}
}

func TestTokenFailsClearly(t *testing.T) {
	t.Parallel()
	issuer, addr, ca := gateway(t, func(*http.Request) {})
	base := tokenRequest{user: "sandbox-user-1", addr: addr, caRef: "cert-manager/sandbox-ca", clientsRef: "idp/idp-sandbox-clients", configMap: "idp/idp-sandbox"}
	cases := map[string]struct {
		mutate func(map[string]string, *tokenRequest)
		want   string
	}{
		"unknown user": {func(_ map[string]string, r *tokenRequest) { r.user = "nobody" }, "sandbox-user-1, sandbox-user-2"},
		"setup not finished": {func(c map[string]string, _ *tokenRequest) {
			c["configmap idp/idp-sandbox {.data.issuer}"] = ""
		}, "has not finished"},
		"no cluster": {func(c map[string]string, _ *tokenRequest) {
			delete(c, "configmap idp/idp-sandbox {.data.issuer}")
		}, "not found"},
		"ca does not match": {func(c map[string]string, _ *tokenRequest) {
			c[`secret cert-manager/sandbox-ca {.data.ca\.crt}`] = b64(otherCA(t))
		}, "certificate"},
		"ca is not a certificate": {func(c map[string]string, _ *tokenRequest) {
			c[`secret cert-manager/sandbox-ca {.data.ca\.crt}`] = b64("nope")
		}, "holds no certificate"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fields, req := cluster(issuer, ca), base
			tc.mutate(fields, &req)
			if _, err := token(t.Context(), fake(fields), req); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestTokenReportsARefusedLogin(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	_, err := token(t.Context(), fake(cluster("https://example.com", ca)), tokenRequest{
		user: "sandbox-user-1", addr: srv.Listener.Addr().String(), caRef: "cert-manager/sandbox-ca", clientsRef: "idp/idp-sandbox-clients", configMap: "idp/idp-sandbox",
	})
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "invalid_client") {
		t.Errorf("error %v, want the 401 and its body", err)
	}
}

func TestWriteCAWritesOnlyTheCertificate(t *testing.T) {
	t.Parallel()
	_, _, ca := gateway(t, func(*http.Request) {})
	read := fake(map[string]string{`secret cert-manager/sandbox-ca {.data.ca\.crt}`: b64(ca)})
	out := filepath.Join(t.TempDir(), "ca.crt")
	var stdout bytes.Buffer
	if err := writeCA(t.Context(), read, "cert-manager/sandbox-ca", out, &stdout); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out) //nolint:gosec // G304: a path of this test's temp directory.
	if err != nil || string(got) != ca || strings.TrimSpace(stdout.String()) != out {
		t.Errorf("file %q err %v stdout %q", got, err, stdout.String())
	}
	if err := writeCA(t.Context(), read, "cert-manager/sandbox-ca", "", &stdout); err == nil {
		t.Error("an empty -out was accepted")
	}
}

func TestRunChecksItsArguments(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		args []string
		want string
	}{
		"no command":      {nil, "usage"},
		"unknown command": {[]string{"sign"}, "usage"},
		"no context":      {[]string{"token", "-addr", "x"}, "-context and -ca-secret"},
		"token no addr":   {[]string{"token", "-context", "c", "-ca-secret", "a/b"}, "-addr is required"},
		"bad flag":        {[]string{"token", "-nope"}, "flag provided"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := run(tc.args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestSplitRef(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "x", "/x", "x/", "a/b/c"} {
		if _, _, err := splitRef(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if ns, name, err := splitRef("idp/idp-sandbox"); err != nil || ns != "idp" || name != "idp-sandbox" {
		t.Errorf("got %q %q %v", ns, name, err)
	}
}
