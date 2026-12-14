package main

import (
	"slices"
	"strings"
	"testing"
)

// The violating values are assembled from parts so that this file passes the scan it tests.
func TestIdentifierPatterns(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		line string
		kind string // empty: no finding
	}{
		{"company domain", "host: app." + "unique" + ".ai", "company domain"},
		{"company domain in a URL", "see https://" + "unique" + ".app/path", "company domain"},
		{"company domain upper case", "UNIQUE" + ".CH", "company domain"},
		{"company site name", "site " + "unique" + "-ch is ours", "company domain"},
		{"Atlassian host", "https://acme." + "atlassian" + ".net/browse", "Atlassian host"},
		{"Atlassian apex", "atlassian" + ".net", "Atlassian host"},
		{"issue key", "fix for " + "UN" + "-1234", "issue key"},
		{"issue key at line start", "UN" + "-100 first", "issue key"},
		{"issue key in brackets", "[" + "UN" + "-31301]", "issue key"},
		{"Azure registry", "image: corp." + "azurecr" + ".io/app:1", "private registry host"},
		{"ECR registry", "123456789012.dkr.ecr.eu-west-1." + "amazonaws" + ".com/app", "private registry host"},
		{"Artifact Registry", "europe-docker" + ".pkg.dev/project/repo", "private registry host"},
		{"provider tree", "see providers/" + "azure" + "/network", "GitOps infrastructure path"},
		{"tenant environment tree", "tenants/" + "acme" + "/qa/values.yaml", "GitOps infrastructure path"},

		{"public org", "ghcr.io/unique-ag/helm-charts/web-app", ""},
		{"test domain of the sandbox", "sandbox.unique.test", ""},
		{"example domain", "https://docs.example.com/overview", ""},
		{"word that ends in the key shape", "RUN-1234 and un-1234 and UN-12", ""},
		{"key glued to a word", "xUN-1234", ""},
		{"Atlassian without the host", "the atlassian tool", ""},
		{"public registry", "docker.io/kong/kong", ""},
		{"provider word alone", "providers of the gateway", ""},
		{"tenant placeholder without environment", "tenant-a.sandbox", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got []string
			for _, p := range identifierPatterns {
				if p.re.MatchString(tt.line) {
					got = append(got, p.kind)
				}
			}
			switch {
			case tt.kind == "" && len(got) > 0:
				t.Fatalf("%q matched %v, want no match", tt.line, got)
			case tt.kind != "" && !slices.Contains(got, tt.kind):
				t.Fatalf("%q matched %v, want %q", tt.line, got, tt.kind)
			}
		})
	}
}

func TestCheckIdentifiersReportsKindAndLineNotTheMatch(t *testing.T) {
	t.Parallel()
	secret := "corp." + "atlassian" + ".net"
	files := validRepo()
	files["docs/notes.md"] = "# Notes\n\nfine\nsee " + secret + " for details\n"
	files["bin.dat"] = "\x00" + secret
	found, err := checkIdentifiers(fixture(t, files))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 {
		t.Fatalf("want one finding (the binary file is skipped), got %v", found)
	}
	f := found[0]
	if f.file != "docs/notes.md" || f.line != 4 || f.rule != "R15" || !strings.Contains(f.msg, "Atlassian host") {
		t.Fatalf("unexpected finding %v", f)
	}
	if strings.Contains(f.String(), secret) {
		t.Fatalf("the finding repeats the match: %v", f)
	}
}

func TestCheckIdentifiersPassesTheValidRepository(t *testing.T) {
	t.Parallel()
	found, err := checkIdentifiers(fixture(t, validRepo()))
	if err != nil || len(found) > 0 {
		t.Fatalf("got %v, %v", found, err)
	}
}
