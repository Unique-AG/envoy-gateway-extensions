package main

import (
	"strings"
	"testing"
)

const ruleDoc = `apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: a
spec:
  groups:
    - name: refusals
      rules:
        - alert: Many
          expr: sum(x) > 1
`

const deploymentDoc = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: a
spec:
  replicas: 1
`

func TestRuleGroups(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		stream string
		want   string
		err    string
	}{
		{
			name:   "keeps the groups of a rule and skips other kinds",
			stream: "---\n" + deploymentDoc + "---\n" + ruleDoc,
			want:   "groups:\n  - name: refusals\n    rules:\n      - alert: Many\n        expr: sum(x) > 1\n",
		},
		{
			name:   "joins the groups of two rules in order",
			stream: ruleDoc + "---\n" + strings.ReplaceAll(ruleDoc, "refusals", "second"),
			want: "groups:\n  - name: refusals\n    rules:\n      - alert: Many\n        expr: sum(x) > 1\n" +
				"  - name: second\n    rules:\n      - alert: Many\n        expr: sum(x) > 1\n",
		},
		{name: "no rule", stream: deploymentDoc, err: "no PrometheusRule"},
		{name: "empty stream", stream: "", err: "no PrometheusRule"},
		{name: "not YAML", stream: "kind: [", err: "parse the manifests"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ruleGroups(strings.NewReader(tc.stream))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want one containing %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}
