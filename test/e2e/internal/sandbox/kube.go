package sandbox

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"os"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// CAKey is the only Secret key the suite uses: the public CA certificate.
const CAKey = "ca.crt"

// ErrNoKubeContext marks tests that need cluster access when none is configured.
var ErrNoKubeContext = errors.New("E2E_KUBE_CONTEXT is not set")

// KubeClient builds a client for E2E_KUBE_CONTEXT from the kubeconfig that
// KUBECONFIG names (the sandbox points it into .tools/).
func KubeClient(kubeContext string) (kubernetes.Interface, error) {
	cs, _, err := kubeClientConfig(kubeContext)
	return cs, err
}

// kubeClientConfig is KubeClient with the REST config that streaming calls such as exec need.
func kubeClientConfig(kubeContext string) (kubernetes.Interface, *rest.Config, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	overrides := &clientcmd.ConfigOverrides{CurrentContext: kubeContext}
	restCfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides).ClientConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("kube context %q: %w", kubeContext, err)
	}
	cs, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, nil, fmt.Errorf("client for kube context %q: %w", kubeContext, err)
	}
	return cs, restCfg, nil
}

// LoadCA returns the roots that verify the gateway: GATEWAY_CA_FILE, or the ca.crt key of GATEWAY_CA_SECRET (kind
// sandbox only: the read returns every key, only ca.crt is used), or nil for the system pool.
func LoadCA(ctx context.Context, cfg Config, kube func() (kubernetes.Interface, error)) (*x509.CertPool, error) {
	switch {
	case cfg.CAFile != "":
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("GATEWAY_CA_FILE: %w", err)
		}
		return poolFromPEM(pem, "GATEWAY_CA_FILE "+cfg.CAFile)
	case cfg.CASecret != "":
		ns, name, err := SplitNamespaced(cfg.CASecret)
		if err != nil {
			return nil, fmt.Errorf("GATEWAY_CA_SECRET: %w", err)
		}
		cs, err := kube()
		if err != nil {
			return nil, fmt.Errorf("GATEWAY_CA_SECRET %s: %w", cfg.CASecret, err)
		}
		secret, err := cs.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("GATEWAY_CA_SECRET %s: %w", cfg.CASecret, err)
		}
		pem, ok := secret.Data[CAKey]
		if !ok || len(pem) == 0 {
			return nil, fmt.Errorf("GATEWAY_CA_SECRET %s has no %s key", cfg.CASecret, CAKey)
		}
		return poolFromPEM(pem, "GATEWAY_CA_SECRET "+cfg.CASecret+" key "+CAKey)
	default:
		return nil, nil
	}
}

func poolFromPEM(pem []byte, source string) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s holds no PEM certificate", source)
	}
	return pool, nil
}
