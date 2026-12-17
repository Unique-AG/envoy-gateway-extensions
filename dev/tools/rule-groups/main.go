// Command rule-groups turns rendered manifests into a Prometheus rule file: it collects the spec.groups of every
// PrometheusRule in the YAML stream on stdin and writes them as one groups list, the file promtool checks and tests.
// It fails when the stream holds no rule group, so a chart that stops rendering its rules does not pass unnoticed.
// Usage: rule-groups < manifests > rules.yaml
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v3"
)

type manifest struct {
	Kind string `yaml:"kind"`
	Spec struct {
		Groups []yaml.Node `yaml:"groups"`
	} `yaml:"spec"`
}

type ruleFile struct {
	Groups []yaml.Node `yaml:"groups"`
}

// ruleGroups returns the rule file of every PrometheusRule group in stream, in the order they appear.
func ruleGroups(stream io.Reader) ([]byte, error) {
	var out ruleFile
	dec := yaml.NewDecoder(stream)
	for {
		var m manifest
		err := dec.Decode(&m)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse the manifests: %w", err)
		}
		if m.Kind == "PrometheusRule" {
			out.Groups = append(out.Groups, m.Spec.Groups...)
		}
	}
	if len(out.Groups) == 0 {
		return nil, errors.New("no PrometheusRule with a rule group in the manifests")
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(out); err != nil {
		return nil, fmt.Errorf("write the rule file: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("write the rule file: %w", err)
	}
	return buf.Bytes(), nil
}

func main() {
	out, err := ruleGroups(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rule-groups:", err)
		os.Exit(1)
	}
	if _, err := os.Stdout.Write(out); err != nil {
		fmt.Fprintln(os.Stderr, "rule-groups: write:", err)
		os.Exit(1)
	}
}
