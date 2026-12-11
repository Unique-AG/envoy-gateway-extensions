package sandbox

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Metrics maps a Prometheus series (name with its label set) to its value.
type Metrics map[string]float64

// ParseMetrics reads the Prometheus text format; comments and malformed
// lines are ignored.
func ParseMetrics(r io.Reader) Metrics {
	out := Metrics{}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		series, rest := line, ""
		if i := strings.LastIndex(line, "}"); i >= 0 {
			series, rest = line[:i+1], line[i+1:]
		} else if i := strings.IndexByte(line, ' '); i >= 0 {
			series, rest = line[:i], line[i:]
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			continue
		}
		out[series] = v
	}
	return out
}

// Rise returns the largest increase from before to m over series whose name
// and labels satisfy match.
func (m Metrics) Rise(before Metrics, match func(series string) bool) float64 {
	best := 0.0
	for series, v := range m {
		if match(series) {
			if d := v - before[series]; d > best {
				best = d
			}
		}
	}
	return best
}

// ParseSeries splits a series into its metric name and labels; a malformed label part yields the labels read so far.
func ParseSeries(series string) (string, map[string]string) {
	name, rest, _ := strings.Cut(series, "{")
	labels := map[string]string{}
	for {
		rest = strings.TrimLeft(rest, ", ")
		key, after, ok := strings.Cut(rest, `="`)
		if !ok || strings.ContainsAny(key, "{}") {
			return name, labels
		}
		var value strings.Builder
		i := 0
		for ; i < len(after) && after[i] != '"'; i++ {
			if after[i] == '\\' && i+1 < len(after) {
				i++
			}
			value.WriteByte(after[i])
		}
		labels[key] = value.String()
		if i >= len(after) {
			return name, labels
		}
		rest = after[i+1:]
	}
}

// MetricsScraper scrapes one gateway replica: it keeps its connection open,
// and a Service keeps a connection on the pod it picked.
type MetricsScraper struct {
	url    string
	client *http.Client
}

// NewMetricsScraper scrapes url over its own keep-alive connection.
func NewMetricsScraper(url string) *MetricsScraper {
	return &MetricsScraper{url: url, client: &http.Client{
		Transport: &http.Transport{MaxConnsPerHost: 1, MaxIdleConnsPerHost: 1, IdleConnTimeout: 10 * time.Minute},
		Timeout:   15 * time.Second,
	}}
}

// Scrape fetches and parses the metrics.
func (s *MetricsScraper) Scrape(ctx context.Context) (Metrics, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("metrics request: %w", err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("metrics scrape: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, fmt.Errorf("%s: status %d", s.url, resp.StatusCode)
	}
	return ParseMetrics(resp.Body), nil
}
