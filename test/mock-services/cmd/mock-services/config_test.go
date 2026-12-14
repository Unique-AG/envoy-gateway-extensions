package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/idp"
)

func TestIDPConfig(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		issuer  string
		want    idp.Config
		wantErr string
	}{
		"sibling host": {
			issuer: "https://id.mock.test",
			want:   idp.Config{Issuer: "https://id.mock.test", UnknownIssuer: "https://unknown-issuer.mock.test", ProjectID: "7"},
		},
		"port and path kept": {
			issuer: "http://id.mock.test:8443/realm",
			want:   idp.Config{Issuer: "http://id.mock.test:8443/realm", UnknownIssuer: "http://unknown-issuer.mock.test:8443/realm", ProjectID: "7"},
		},
		"single-label host": {
			issuer: "http://zitadel:8080",
			want:   idp.Config{Issuer: "http://zitadel:8080", UnknownIssuer: "http://unknown-issuer:8080", ProjectID: "7"},
		},
		"missing":                {issuer: "", wantErr: "MOCK_IDP_ISSUER is required"},
		"no scheme":              {issuer: "id.mock.test", wantErr: "MOCK_IDP_ISSUER must be"},
		"other scheme":           {issuer: "ftp://id.mock.test", wantErr: "MOCK_IDP_ISSUER must be"},
		"no host":                {issuer: "https:///path", wantErr: "MOCK_IDP_ISSUER must be"},
		"unparsable":             {issuer: "https://id.mock.test/%zz", wantErr: "MOCK_IDP_ISSUER must be"},
		"trailing slash":         {issuer: "https://id.mock.test/", wantErr: "MOCK_IDP_ISSUER must be"},
		"query":                  {issuer: "https://id.mock.test?a=1", wantErr: "MOCK_IDP_ISSUER must be"},
		"user info":              {issuer: "https://user@id.mock.test", wantErr: "MOCK_IDP_ISSUER must be"},
		"on the unknown sibling": {issuer: "https://unknown-issuer.mock.test", wantErr: "must not be on the host"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := idpConfig(mapEnv(map[string]string{
				"MOCK_ROLE": "idp", "MOCK_IDP_ISSUER": tc.issuer, "MOCK_IDP_PROJECT_ID": "7",
			}))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %+v err %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestBackendConfig(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		vars     map[string]string
		prefixes []string
		limit    int64
		idle     time.Duration
		wantErr  string
	}{
		"defaults": {vars: map[string]string{}, limit: 536870912},
		"set": {
			vars:     map[string]string{"MOCK_UPLOAD_LIMIT": "10", "MOCK_ROUTE_PREFIXES": "/public, /scoped"},
			prefixes: []string{"/public", "/scoped"}, limit: 10,
		},
		"idle timeout":      {vars: map[string]string{"MOCK_IDLE_TIMEOUT": "75s"}, limit: 536870912, idle: 75 * time.Second},
		"idle not duration": {vars: map[string]string{"MOCK_IDLE_TIMEOUT": "75"}, wantErr: "MOCK_IDLE_TIMEOUT"},
		"idle negative":     {vars: map[string]string{"MOCK_IDLE_TIMEOUT": "-1s"}, wantErr: "MOCK_IDLE_TIMEOUT"},
		"negative limit":    {vars: map[string]string{"MOCK_UPLOAD_LIMIT": "-1"}, wantErr: "MOCK_UPLOAD_LIMIT"},
		"prefix no slash":   {vars: map[string]string{"MOCK_ROUTE_PREFIXES": "public"}, wantErr: "MOCK_ROUTE_PREFIXES"},
		"prefix root":       {vars: map[string]string{"MOCK_ROUTE_PREFIXES": "/"}, wantErr: "MOCK_ROUTE_PREFIXES"},
		"prefix trailing /": {vars: map[string]string{"MOCK_ROUTE_PREFIXES": "/public/"}, wantErr: "MOCK_ROUTE_PREFIXES"},
		"empty entry":       {vars: map[string]string{"MOCK_ROUTE_PREFIXES": "/public,,/scoped"}, wantErr: "MOCK_ROUTE_PREFIXES"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.vars["MOCK_INSTANCE"] = "pod-a"
			got, err := backendConfig(mapEnv(tc.vars))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got.Instance != "pod-a" || got.UploadLimit != tc.limit || got.IdleTimeout != tc.idle || !reflect.DeepEqual(got.RoutePrefixes, tc.prefixes) {
				t.Fatalf("got %+v err %v", got, err)
			}
		})
	}
}

func TestGuideConfig(t *testing.T) {
	t.Parallel()
	valid := `{"idp":"mock","gateway":"kong","cni":"cilium","servicesURL":"https://a.test","appURL":"https://b.test","idpURL":"https://c.test","docsURL":"https://d.test"}`
	cases := map[string]struct{ raw, wantErr string }{
		"valid":         {raw: valid},
		"missing":       {wantErr: "MOCK_GUIDE_CONFIG"},
		"not JSON":      {raw: "idp=mock", wantErr: "guide config"},
		"unknown field": {raw: `{"idp":"mock","typo":1}`, wantErr: "guide config"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := guideConfig(mapEnv(map[string]string{"MOCK_GUIDE_CONFIG": tc.raw}))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got.IdP != "mock" || got.AppURL != "https://b.test" {
				t.Fatalf("got %+v err %v", got, err)
			}
		})
	}
}
