package testutil

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func TestScrape(t *testing.T) {
	t.Parallel()
	reg := prometheus.NewRegistry()
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "scraped_total", Help: "Scraped."}, []string{"mode"})
	reg.MustRegister(c)
	c.WithLabelValues("jwt").Add(2)
	families := Scrape(t, promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	f, ok := families["scraped_total"]
	if !ok || len(f.GetMetric()) != 1 {
		t.Fatalf("families = %v, want one series of scraped_total", families)
	}
	m := f.GetMetric()[0]
	if got := m.GetCounter().GetValue(); got != 2 {
		t.Errorf("value = %v, want 2", got)
	}
	if l := m.GetLabel(); len(l) != 1 || l[0].GetName() != "mode" || l[0].GetValue() != "jwt" {
		t.Errorf("labels = %v, want mode=jwt", l)
	}
}
