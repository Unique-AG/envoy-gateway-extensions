// Package metrics holds the service's Prometheus metrics. No label ever carries a credential, user or company: every
// label value comes from a fixed set.
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Outcomes of a Check.
const (
	OutcomeAllowed        = "allowed"
	OutcomeDenied         = "denied"
	OutcomeUnavailable    = "unavailable"
	OutcomeTicketMinted   = "ticket_minted"
	OutcomeTicketRedeemed = "ticket_redeemed"
)

// Dependencies whose errors are counted.
const (
	DependencyKeySet        = "key_set"
	DependencyAppRepository = "app_repository"
	DependencyTicketStore   = "ticket_store"
)

// Metrics records decisions, their latency and dependency errors in a registry of its own.
type Metrics struct {
	registry   *prometheus.Registry
	decisions  *prometheus.CounterVec
	denials    *prometheus.CounterVec
	duration   *prometheus.HistogramVec
	dependency *prometheus.CounterVec
}

// New registers the metrics and the Go and process collectors.
func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		decisions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ext_authz_decisions_total",
			Help: "Check decisions by auth mode and outcome.",
		}, []string{"mode", "outcome"}),
		denials: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ext_authz_denials_total",
			Help: "Refused requests by auth mode and reason.",
		}, []string{"mode", "reason"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "ext_authz_check_duration_seconds",
			Help:    "Time to answer a Check, by auth mode.",
			Buckets: []float64{0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
		}, []string{"mode"}),
		dependency: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ext_authz_dependency_errors_total",
			Help: "Failed calls to a dependency.",
		}, []string{"dependency"}),
	}
	m.registry.MustRegister(m.decisions, m.denials, m.duration, m.dependency,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Decision counts one Check; reason is empty unless the request was refused.
func (m *Metrics) Decision(mode, outcome, reason string, took time.Duration) {
	m.decisions.WithLabelValues(mode, outcome).Inc()
	if reason != "" {
		m.denials.WithLabelValues(mode, reason).Inc()
	}
	m.duration.WithLabelValues(mode).Observe(took.Seconds())
}

// DependencyError counts one failed call.
func (m *Metrics) DependencyError(dependency string) {
	m.dependency.WithLabelValues(dependency).Inc()
}

// Handler serves the registry in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Gatherer exposes the registry to tests.
func (m *Metrics) Gatherer() prometheus.Gatherer { return m.registry }
