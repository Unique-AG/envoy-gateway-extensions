package main

import (
	"bytes"
	"regexp"
)

// identifierPatterns are the shapes of identifiers that must not appear in this public repository. A pattern
// describes a shape and never spells out a real name, host or ID, so customer and environment names (which have no
// shape) are not listed. The neutral values of the sandbox (the nip.io hosts, example domains, the public ghcr.io
// charts) match none of them. There is no allowlist: no file needs one, and a file that does gets an entry here
// with its reason.
var identifierPatterns = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"company domain", regexp.MustCompile(`(?i)(^|[^a-z0-9-])unique(\.(ai|app|ch)|-ch)([^a-z0-9-]|$)`)},
	{"Atlassian host", regexp.MustCompile(`(?i)(^|[^a-z0-9])([a-z0-9-]+\.)?atlassian\.net([^a-z0-9]|$)`)},
	// Uppercase only and not glued to a word, so a hash or a word such as RUN-123 does not match.
	{"issue key", regexp.MustCompile(`(^|[^A-Za-z0-9-])UN-\d{3,}`)},
	{"private registry host", regexp.MustCompile(
		`(?i)[a-z0-9]+\.azurecr\.io|\.dkr\.ecr\.[a-z0-9-]+\.amazonaws\.com|[a-z0-9-]+-docker\.pkg\.dev`)},
	{"GitOps infrastructure path", regexp.MustCompile(
		`providers/(azure|aws|gcp)/|tenants/[a-z0-9-]+/(prod|qa|uat|stable|dev)/`)},
}

// checkIdentifiers is R15: no file holds a company domain, an Atlassian host, an issue key, a private registry host
// or a GitOps infrastructure path. A finding names the kind and the line, never the match, because CI logs of a
// public repository are public as well.
func checkIdentifiers(r *repo) ([]finding, error) {
	var found []finding
	for _, name := range r.files {
		data, err := r.read(name)
		if err != nil {
			return nil, err
		}
		if bytes.IndexByte(data, 0) >= 0 {
			continue // binary
		}
		for i, line := range bytes.Split(data, []byte("\n")) {
			for _, p := range identifierPatterns {
				if p.re.Match(line) {
					found = append(found, finding{name, i + 1, "R15", p.kind + ": this repository is public, use a neutral name"})
				}
			}
		}
	}
	return found, nil
}
