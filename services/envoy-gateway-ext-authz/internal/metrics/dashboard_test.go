package metrics

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
)

// The dashboard of the umbrella chart, relative to the module root's package directory.
const dashboardFile = "../../../../charts/envoy-gateway-extensions/dashboards/envoy-gateway-ext-authz.json"

var (
	// Names the dashboard may query: the service's own and the proxy's.
	metricName = regexp.MustCompile(`\b(?:ext_authz|envoy)_[a-zA-Z0-9_]+`)
	byClause   = regexp.MustCompile(`\bby\s*\(([^)]*)\)`)
)

type dashboardNode struct {
	Title   string          `json:"title"`
	Targets []dashboardExpr `json:"targets"`
	Panels  []dashboardNode `json:"panels"`
}

type dashboardExpr struct {
	Expr string `json:"expr"`
}

func (n dashboardNode) exprs() []string {
	var out []string
	for _, t := range n.Targets {
		out = append(out, n.Title+": "+t.Expr)
	}
	for _, p := range n.Panels {
		out = append(out, p.exprs()...)
	}
	return out
}

// exported lists every series name and label name the registry serves once each metric holds a sample; a histogram
// serves _bucket, _sum and _count.
func exported(t *testing.T) (names, labels map[string]bool) {
	t.Helper()
	m := New()
	m.Decision("jwt", OutcomeDenied, "missing_credential", time.Millisecond)
	m.DependencyError(DependencyKeySet)
	names, labels = map[string]bool{}, map[string]bool{"le": true}
	for _, f := range testutil.Scrape(t, m.Handler()) {
		names[f.GetName()] = true
		if f.GetType() == dto.MetricType_HISTOGRAM {
			for _, suffix := range []string{"_bucket", "_sum", "_count"} {
				names[f.GetName()+suffix] = true
			}
		}
		for _, metric := range f.GetMetric() {
			for _, l := range metric.GetLabel() {
				labels[l.GetName()] = true
			}
		}
	}
	return names, labels
}

// TestDashboardQueriesExportedMetrics keeps the dashboard of the chart in step with what the service exports: a
// renamed metric or label would leave a panel empty without any error.
func TestDashboardQueriesExportedMetrics(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(dashboardFile)
	if err != nil {
		t.Fatalf("read dashboard: %v", err)
	}
	var dash dashboardNode
	if err := json.Unmarshal(raw, &dash); err != nil {
		t.Fatalf("parse dashboard: %v", err)
	}
	names, labels := exported(t)

	exprs := dash.exprs()
	if len(exprs) == 0 {
		t.Fatal("the dashboard has no query")
	}
	service := 0
	for _, expr := range exprs {
		found := metricName.FindAllString(expr, -1)
		if len(found) == 0 {
			t.Errorf("query names no ext_authz_ or envoy_ metric: %s", expr)
		}
		hasService := false
		for _, name := range found {
			if !strings.HasPrefix(name, "ext_authz_") {
				continue
			}
			hasService = true
			if !names[name] {
				t.Errorf("unknown metric %q, the service does not export it (exported: %v) in %s", name, sortedKeys(names), expr)
			}
		}
		if !hasService {
			continue
		}
		service++
		for _, clause := range byClause.FindAllStringSubmatch(expr, -1) {
			for _, label := range strings.Split(clause[1], ",") {
				if label = strings.TrimSpace(label); label != "" && !labels[label] {
					t.Errorf("unknown label %q, no service metric carries it (labels: %v) in %s", label, sortedKeys(labels), expr)
				}
			}
		}
	}
	if service == 0 {
		t.Fatal("the dashboard queries no service metric")
	}
	for name := range names {
		if strings.HasPrefix(name, "ext_authz_") && !strings.Contains(strings.Join(exprs, "\n"), name) && !isHistogramPart(name) {
			t.Errorf("the dashboard does not show %q", name)
		}
	}
}

func isHistogramPart(name string) bool {
	return strings.HasSuffix(name, "_sum") || strings.HasSuffix(name, "_count")
}

func sortedKeys(m map[string]bool) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return fmt.Sprint(keys)
}
