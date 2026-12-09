package sandbox

import (
	"context"
	"crypto/x509"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

func caSecret(data map[string][]byte) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cert-manager", Name: "sandbox-ca"},
		Data:       data,
	}
}

func TestLoadCAUsesOnlyCACrt(t *testing.T) {
	t.Parallel()
	caPEM, _ := testCA(t, "gateway.sandbox.test")
	cs := fake.NewClientset(caSecret(map[string][]byte{
		"ca.crt":  caPEM,
		"tls.crt": []byte("not a certificate"),
		"tls.key": []byte("must never be parsed"),
	}))
	cfg := Config{CASecret: "cert-manager/sandbox-ca"}
	pool, err := LoadCA(context.Background(), cfg, func() (kubernetes.Interface, error) { return cs, nil })
	if err != nil {
		t.Fatal(err)
	}
	if pool == nil || !mustPool(t, caPEM).Equal(pool) {
		t.Fatal("pool does not hold exactly the ca.crt certificate")
	}
	for _, action := range cs.Actions() {
		if action.GetVerb() != "get" || action.GetResource().Resource != "secrets" {
			t.Errorf("unexpected API call %s %s", action.GetVerb(), action.GetResource().Resource)
		}
	}
}

func TestLoadCAMissingKeyIsAClearError(t *testing.T) {
	t.Parallel()
	cs := fake.NewClientset(caSecret(map[string][]byte{"tls.crt": []byte("x"), "tls.key": []byte("y")}))
	cfg := Config{CASecret: "cert-manager/sandbox-ca"}
	_, err := LoadCA(context.Background(), cfg, func() (kubernetes.Interface, error) { return cs, nil })
	if err == nil || !strings.Contains(err.Error(), "GATEWAY_CA_SECRET cert-manager/sandbox-ca has no ca.crt key") {
		t.Fatalf("got %v", err)
	}
}

func TestLoadCAMissingSecretNamesIt(t *testing.T) {
	t.Parallel()
	cfg := Config{CASecret: "cert-manager/sandbox-ca"}
	_, err := LoadCA(context.Background(), cfg, func() (kubernetes.Interface, error) { return fake.NewClientset(), nil })
	if err == nil || !strings.Contains(err.Error(), "cert-manager/sandbox-ca") {
		t.Fatalf("got %v", err)
	}
}

func TestLoadCAWithoutSourceUsesSystemPool(t *testing.T) {
	t.Parallel()
	pool, err := LoadCA(context.Background(), Config{}, func() (kubernetes.Interface, error) {
		t.Fatal("no kube access expected")
		return nil, nil
	})
	if err != nil || pool != nil {
		t.Fatalf("pool %v err %v", pool, err)
	}
}

func mustPool(t *testing.T, pemBytes []byte) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		t.Fatal("bad test PEM")
	}
	return pool
}
